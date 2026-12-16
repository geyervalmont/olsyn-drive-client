package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/geyervalmont/olsyn-drive-client/internal/agent"
	"github.com/geyervalmont/olsyn-drive-client/internal/settings"
)

// Publish only discovery metadata. OPAL authenticates its own user and Drive
// still enforces per-file capture policy on every save.
func (m *mounter) PublishMount(account agent.Account, path string) {
	if runtime.GOOS != "windows" {
		return
	}
	root := os.Getenv("LOCALAPPDATA")
	if root == "" {
		return
	}
	file := filepath.Join(root, "Olsyn", "OPAL", "drive-connection.json")
	if err := publishConnection(file, account, path); err != nil {
		m.log.Warn("OPAL mount discovery unavailable", "err", err)
	}
}

func publishConnection(file string, a agent.Account, path string) error {
	if path == "" || a.ReadOnly || strings.TrimSpace(a.Email) == "" || a.Server == "" {
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.Marshal(map[string]any{"server": a.Server, "account_email": a.Email, "mount_path": path, "map_capture": true})
	if err != nil {
		return err
	}
	return settings.WriteFileAtomic(file, data, 0600)
}
