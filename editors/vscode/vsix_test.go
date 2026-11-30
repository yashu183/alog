package vscode

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

func TestVSIX(t *testing.T) {
	data, err := VSIX()
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
	}
	for _, want := range []string{"[Content_Types].xml", "extension.vsixmanifest", "extension/package.json",
		"extension/extension.js", "extension/format.js", "extension/media/alog.svg"} {
		if !names[want] {
			t.Errorf("missing %s (have %v)", want, names)
		}
	}
	if names["extension/vsix.go"] || names["extension/format.test.js"] {
		t.Error("Go sources and tests must not be packaged")
	}
	for _, f := range zr.File {
		if f.Name == "extension.vsixmanifest" {
			rc, _ := f.Open()
			var b bytes.Buffer
			_, _ = b.ReadFrom(rc)
			if !strings.Contains(b.String(), `Id="alog" Version="0.1.0" Publisher="alog-local"`) {
				t.Errorf("manifest:\n%s", b.String())
			}
		}
	}
}
