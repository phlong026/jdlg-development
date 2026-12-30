package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStudioPreservesEngineeringChannels(t *testing.T) {
	req := reqForTest(t, "camera")
	dir, want := t.TempDir(), t.TempDir()
	var got bytes.Buffer
	if err := run(strings.NewReader(req), &bytes.Buffer{}, want); err != nil {
		t.Fatal(err)
	}
	if err := run(strings.NewReader(`{"studio":true,`+req[1:]), &got, dir); err != nil {
		t.Fatal(err)
	}
	var meta []map[string]any
	if err := json.Unmarshal(got.Bytes(), &meta); err != nil || len(meta) != 1 || meta[0]["studio"] == nil {
		t.Fatalf("missing studio metadata %s", got.Bytes())
	}
	file := func(dir, name string) []byte {
		b, err := os.ReadFile(filepath.Join(dir, "camera__"+name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, name := range []string{"base", "normal", "instance", "depth", "material"} {
		if !bytes.Equal(file(dir, name), file(want, name)) {
			t.Fatal("original pass changed", name)
		}
	}
	for _, name := range []string{"studio", "studio_instance", "studio_depth"} {
		data := file(dir, name)
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil || img.Bounds() != image.Rect(0, 0, width, height) {
			t.Fatal(name, err)
		}
		if name == "studio" && bytes.Equal(data, file(want, "base")) {
			t.Fatal("no light pass")
		}
		if name != "studio" && !bytes.Equal(data, file(want, strings.TrimPrefix(name, "studio_"))) {
			t.Fatal("static geometry moved")
		}
	}
}
