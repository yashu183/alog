package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// loaded is what Load gives for a file that sets nothing.
func loaded() Config {
	c := Default()
	c.Mode = ModeAuto
	return c
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	c, err := Load(dir)
	if err != nil || !reflect.DeepEqual(c, loaded()) {
		t.Fatalf("missing file: %+v %v", c, err)
	}
	if err := WriteDefault(dir); err != nil {
		t.Fatal(err)
	}
	if c, err := Load(dir); err != nil || !reflect.DeepEqual(c, loaded()) {
		t.Errorf("written default: %+v %v", c, err)
	}

	write := func(s string) {
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"extract":{"model":"qwen3:14b","think":false}}`)
	c, err = Load(dir)
	if err != nil || c.Extract.Model != "qwen3:14b" || c.Extract.Think || c.Extract.Provider != ProviderAuto || c.Extract.URL == "" {
		t.Errorf("partial file should keep other defaults: %+v %v", c, err)
	}
	if err := WriteDefault(dir); err != nil {
		t.Fatal(err)
	}
	if c, _ := Load(dir); c.Extract.Model != "qwen3:14b" {
		t.Error("WriteDefault overwrote an existing file")
	}

	write(`{"extract":{"provider":"gpt"}}`)
	if _, err := Load(dir); err == nil {
		t.Error("unknown provider accepted")
	}
	write(`{nope`)
	if _, err := Load(dir); err == nil {
		t.Error("invalid JSON accepted")
	}
}

// The mode defaults to auto, takes only auto or manual, and isn't written
// into a project's config.json by WriteDefault.
func TestMode(t *testing.T) {
	dir := t.TempDir()
	if c, _ := Load(dir); c.Mode != ModeAuto {
		t.Fatalf("default mode %q", c.Mode)
	}
	if err := WriteDefault(dir); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, FileName)); strings.Contains(string(data), `"mode"`) {
		t.Fatalf("WriteDefault wrote a mode: %s", data)
	}
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(`{"mode":"sometimes"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "unknown mode") {
		t.Fatalf("bad mode: %v", err)
	}
}

// SetMode changes only the mode: every other setting in the file stays,
// including ones this version doesn't know.
func TestSetModeKeepsTheRest(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(`{"extract":{"model":"qwen3:30b-a3b"},"future":{"x":1}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SetMode(dir, ModeManual); err != nil {
		t.Fatal(err)
	}
	c, err := Load(dir)
	if err != nil || c.Mode != ModeManual || c.Extract.Model != "qwen3:30b-a3b" {
		t.Fatalf("after SetMode: %+v %v", c, err)
	}
	var raw map[string]any
	data, _ := os.ReadFile(filepath.Join(dir, FileName))
	if json.Unmarshal(data, &raw) != nil || raw["future"] == nil {
		t.Fatalf("unknown setting lost: %s", data)
	}
	if err := SetMode(dir, "sometimes"); err == nil {
		t.Fatal("a bad mode was written")
	}
	if err := SetMode(t.TempDir()+"/new", ModeAuto); err != nil {
		t.Fatalf("SetMode into a missing dir: %v", err)
	}
}

// The removed heuristic provider loads as auto, with a warning shown once.
func TestHeuristicProviderBecomesAuto(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(`{"extract":{"provider":"heuristic"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(dir)
	if err != nil || c.Extract.Provider != ProviderAuto || len(c.Deprecated) != 1 {
		t.Fatalf("heuristic config: %+v %v", c, err)
	}
	var out bytes.Buffer
	WarnOnce(dir, c, &out)
	if !strings.Contains(out.String(), `"heuristic" was removed`) {
		t.Fatalf("warning: %q", out.String())
	}
	out.Reset()
	WarnOnce(dir, c, &out)
	if out.Len() != 0 {
		t.Fatalf("warned twice: %q", out.String())
	}
	if p, err := Provider("heuristic"); err != nil || p != ProviderAuto {
		t.Fatalf("Provider(heuristic) = %q, %v", p, err)
	}
	if _, err := Provider("gpt"); err == nil {
		t.Fatal("unknown provider accepted")
	}
	// A config without old settings never warns.
	clean, _ := Load(t.TempDir())
	WarnOnce(dir, clean, &out)
	if out.Len() != 0 {
		t.Fatalf("warned without a reason: %q", out.String())
	}
}
