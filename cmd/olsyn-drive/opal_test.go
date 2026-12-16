package main

import (
	"encoding/json"
	"github.com/geyervalmont/olsyn-drive-client/internal/agent"
	"os"
	"path/filepath"
	"testing"
)

func TestPublishConnection(t *testing.T) {
	p := filepath.Join(t.TempDir(), "OPAL", "drive-connection.json")
	for _, ro := range []bool{true, false} {
		a := agent.Account{Server: "https://drive.example.org", Email: "opal@example.org", UserID: "private"}
		if err := publishConnection(p, a, "W:\\"); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(p)
		var m map[string]any
		if err != nil || json.Unmarshal(b, &m) != nil || len(m) != 4 || m["map_capture"] != true || m["mount_path"] != "W:\\" || m["server"] != a.Server || m["account_email"] != a.Email {
			t.Fatalf("connection: %s %v", b, err)
		}
		a.ReadOnly = ro
		path := ""
		if ro {
			path = "W:\\"
		}
		if err := publishConnection(p, a, path); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatal("stale mount hint")
		}
	}
}
