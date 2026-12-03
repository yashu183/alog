package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallKeepsOtherSettings(t *testing.T) {
	p := filepath.Join(t.TempDir(), "Claude", "claude_desktop_config.json")

	// No file yet.
	if err := Install(p, "/bin/alog"); err != nil {
		t.Fatal(err)
	}
	// Existing settings and servers survive, and a backup is kept.
	orig := `{"globalShortcut":"Cmd+Space","mcpServers":{"fs":{"command":"npx","args":["fs"]}}}`
	_ = os.WriteFile(p, []byte(orig), 0o600)
	if err := Install(p, "/usr/local/bin/alog"); err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	data, _ := os.ReadFile(p)
	_ = json.Unmarshal(data, &cfg)
	servers := cfg["mcpServers"].(map[string]any)
	if cfg["globalShortcut"] != "Cmd+Space" || servers["fs"] == nil {
		t.Fatalf("other settings lost: %s", data)
	}
	alog := servers["alog"].(map[string]any)
	if alog["command"] != "/usr/local/bin/alog" || alog["args"].([]any)[0] != "mcp" {
		t.Fatalf("entry = %v", alog)
	}
	if b, _ := os.ReadFile(p + ".alog-backup"); string(b) != orig {
		t.Fatalf("backup = %s", b)
	}

	if ok, err := Uninstall(p); !ok || err != nil {
		t.Fatalf("uninstall: %v %v", ok, err)
	}
	data, _ = os.ReadFile(p)
	if strings.Contains(string(data), `"alog"`) || !strings.Contains(string(data), `"fs"`) {
		t.Fatalf("after uninstall: %s", data)
	}
	if ok, _ := Uninstall(p); ok {
		t.Fatal("second uninstall found alog")
	}
}

func TestInvalidConfigLeftAlone(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.json")
	_ = os.WriteFile(p, []byte("{not json"), 0o600)
	if err := Install(p, "/bin/alog"); err == nil {
		t.Fatal("installed over invalid JSON")
	}
	if b, _ := os.ReadFile(p); string(b) != "{not json" {
		t.Fatal("invalid config was changed")
	}
}
