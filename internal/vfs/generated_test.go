package vfs_test

import (
	"bytes"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/geyervalmont/olsyn-drive-client/internal/index"
	"github.com/geyervalmont/olsyn-drive-client/internal/vfs"
)

// Generated files (previews, converted textures) have no versions on the
// drive, and one not built yet is listed with an estimated size. They read
// like any file: the first open builds it and gives its real size.
func TestGeneratedFilesRead(t *testing.T) {
	e := newEnv(t)
	mat := e.fd.AddFolder(e.fd.RootID(), "Oak")
	gen := e.fd.AddGeneratedFolder(mat, "revit-2048")
	built := payload(300_000, 3)
	e.fd.AddGeneratedFile(gen, "base_color.jpg", built, true, 0, 0)
	later := payload(5000, 4)
	e.fd.AddGeneratedFile(gen, "bump.png", later, false, 1234, 2) // estimate 1,234; busy twice, then built
	changing := e.fd.AddGeneratedFile(gen, "gloss.png", payload(7000, 5), true, 0, 0)
	e.start()
	defer e.stop()
	ctx := ctxT(t)

	if got, err := e.readFile("/Oak/revit-2048/base_color.jpg"); err != nil || !bytes.Equal(got, built) {
		t.Fatalf("built generated file: %d bytes, err %v", len(got), err)
	}
	// read again: from the cache, same bytes
	if got, err := e.readFile("/Oak/revit-2048/base_color.jpg"); err != nil || !bytes.Equal(got, built) {
		t.Fatalf("built generated file, second read: %d bytes, err %v", len(got), err)
	}

	if st, err := e.fs.Stat(ctx, "/Oak/revit-2048/bump.png"); err != nil || st.Size != 1234 {
		t.Fatalf("unbuilt file before it is opened: %+v, %v", st, err)
	}
	h, err := e.fs.Open(ctx, "/Oak/revit-2048/bump.png", vfs.OpenFlags{Access: vfs.AccessRead, Share: vfs.ShareAll})
	if err != nil {
		t.Fatalf("open unbuilt generated file: %v", err)
	}
	if st := h.Info(); st.Size != int64(len(later)) {
		t.Fatalf("size once opened = %+v; want %d", st, len(later))
	}
	_ = h.Close()
	if got, err := e.readFile("/Oak/revit-2048/bump.png"); err != nil || !bytes.Equal(got, later) {
		t.Fatalf("generated file built on open: %d bytes, err %v", len(got), err)
	}

	// an index written by a build that knew nothing of generated files (it
	// kept them with no content identity) is listed again after an update
	e.stop()
	if err := func() error {
		idx, err := index.Open(filepath.Join(e.dir, "index.db"))
		if err != nil {
			return err
		}
		defer idx.Close()
		return idx.Update(func(tx *index.Tx) error {
			if err := tx.All(func(en *index.Entry) error {
				if en.Generated {
					en.Generated, en.VersionID = false, ""
					return tx.Put(en)
				}
				return nil
			}); err != nil {
				return err
			}
			return tx.SetMeta("index_format", "")
		})
	}(); err != nil {
		t.Fatal(err)
	}
	e.start()
	if got, err := e.readFile("/Oak/revit-2048/base_color.jpg"); err != nil || !bytes.Equal(got, built) {
		t.Fatalf("after an update from an older index: %d bytes, err %v", len(got), err)
	}

	// generated files are read-only
	if _, err := e.fs.Open(ctx, "/Oak/revit-2048/bump.png", vfs.OpenFlags{Access: vfs.AccessWrite, Share: vfs.ShareAll}); vfs.KindOf(err) != vfs.KindAccessDenied {
		t.Fatalf("write open of a generated file: %v", err)
	}

	// the drive rebuilt a file (its source changed) since it was listed:
	// never a mix of old size and new bytes; a later read has the new bytes
	if _, err := e.fs.Stat(ctx, "/Oak/revit-2048/gloss.png"); err != nil {
		t.Fatal(err)
	}
	rebuilt := payload(9100, 6)
	e.fd.RebuildGenerated(changing, rebuilt)
	deadline := time.Now().Add(20 * time.Second)
	for {
		got, err := e.readFile("/Oak/revit-2048/gloss.png")
		if err == nil && bytes.Equal(got, rebuilt) {
			break
		}
		if err == nil {
			t.Fatalf("read %d bytes that are neither version", len(got))
		}
		if time.Now().After(deadline) {
			t.Fatalf("rebuilt generated file never read: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// A renderer can keep a texture open across a rebuild. A second open must
// see the new listing, while the original reader retains its cached bytes.
func TestGeneratedRebuildWhileOpen(t *testing.T) {
	e := newEnv(t)
	dir := e.fd.AddGeneratedFolder(e.fd.RootID(), "revit-2048")
	old, next := payload(4096, 1), payload(6144, 2)
	id := e.fd.AddGeneratedFile(dir, "color.jpg", old, true, 0, 0)
	e.start()
	defer e.stop()
	ctx := ctxT(t)
	const path = "/revit-2048/color.jpg"
	h, err := e.fs.Open(ctx, path, vfs.OpenFlags{Access: vfs.AccessRead, Share: vfs.ShareAll})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	checkOld := func() {
		t.Helper()
		got := make([]byte, len(old))
		if _, err := h.ReadAt(ctx, got, 0); err != nil || !bytes.Equal(got, old) || h.Info().Size != int64(len(old)) {
			t.Fatalf("original open lost its snapshot: %v", err)
		}
	}
	checkOld()
	e.fd.RebuildGenerated(id, next)
	if err := e.idx.Update(func(tx *index.Tx) error { return tx.SetListed(dir, false) }); err != nil {
		t.Fatal(err)
	}
	if st, err := e.fs.Stat(ctx, path); err != nil || st.Size != int64(len(next)) {
		t.Fatalf("stale size %d: %v", st.Size, err)
	}
	if got, err := e.readFile(path); err != nil || !bytes.Equal(got, next) {
		t.Fatalf("reopened %d bytes: %v", len(got), err)
	}
	checkOld()
}

// Transform rules can add sibling folders to an already indexed material
// without any change event for the material itself.
func TestColdCaptureFolder(t *testing.T) {
	e := newEnv(t)
	gen := e.fd.AddGeneratedFolder(e.fd.RootID(), "maps")
	e.fd.SetWriteBack(gen, "capture")
	e.fd.AddGeneratedFile(gen, "base_color.png", []byte("map"), true, 0, 0)
	var calls atomic.Int32
	e.fd.SetIntercept(func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/v1/nodes/"+gen+"/children" || calls.Add(1) != 1 {
			return false
		}
		// The retry must fit even if the first request takes most of
		// the default two-second listing budget.
		time.Sleep(1950 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[]}`))
		return true
	})
	e.start()
	defer e.stop()
	if got := e.names("/maps"); got != "base_color.png" || calls.Load() != 2 {
		t.Fatalf("first open returned %q after %d listings", got, calls.Load())
	}
}

func TestGeneratedSiblingDiscoveryAfterUpgrade(t *testing.T) {
	e := newEnv(t)
	mat := e.fd.AddFolder(e.fd.RootID(), "Oak")
	e.fd.AddGeneratedFolder(mat, "preview")
	e.start()
	ctx := ctxT(t)
	if _, err := e.fs.Stat(ctx, "/Oak/preview"); err != nil {
		t.Fatal(err)
	}
	e.stop()
	idx, err := index.Open(filepath.Join(e.dir, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := idx.Update(func(tx *index.Tx) error {
		p, err := tx.Get(mat)
		if err != nil {
			return err
		}
		if !p.HasGenerated {
			t.Fatal("missing output parent marker")
		}
		p.HasGenerated = false
		if err := tx.Put(p); err != nil {
			return err
		}
		return tx.SetMeta("index_format", "3")
	}); err != nil {
		t.Fatal(err)
	}
	if err := idx.Close(); err != nil {
		t.Fatal(err)
	}
	gen := e.fd.AddGeneratedFolder(mat, "maps")
	e.fd.SetWriteBack(gen, "capture")
	e.start()
	defer e.stop()
	parent, err := e.idx.Get(mat)
	if err != nil || !parent.HasGenerated {
		t.Fatalf("output parent migration: %+v %v", parent, err)
	}
	if _, err := e.fs.Stat(ctx, "/Oak/maps"); err != nil {
		t.Fatal(err)
	}
	before := e.fd.Count("children")
	for range 3 {
		st, err := e.fs.Stat(ctx, "/Oak/maps")
		if err != nil || !st.IsDir || st.ReadOnly {
			t.Fatalf("new maps folder: %+v %v", st, err)
		}
	}
	if got := e.fd.Count("children") - before; got != 0 {
		t.Fatalf("repeated lookups made %d extra listings", got)
	}
}
