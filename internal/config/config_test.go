package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	c, err := Load(dir)
	if err != nil || c != Default() {
		t.Fatalf("missing file: %+v %v", c, err)
	}
	if err := WriteDefault(dir); err != nil {
		t.Fatal(err)
	}
	if c, err := Load(dir); err != nil || c != Default() {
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
