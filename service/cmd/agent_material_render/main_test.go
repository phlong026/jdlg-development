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

func reqForTest(t *testing.T, id string) string {
	t.Helper()
	obj := filepath.Join(t.TempDir(), "sample.obj")
	if err := os.WriteFile(obj, []byte("g floor_318\nv -1 -1 0\nv 1 -1 0\nv 0 1 0\nf 1 2 3\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return `{"scale":0.01,"obj":"` + obj + `","shots":[{"id":"` + id + `","camera":{"Eye":[0,0,2],"Look":[0,0,0],"OrthoWidth":4},"floor_finish":"floor_wet_stone"}]}`
}
func TestMaterialRenderEndToEnd(t *testing.T) {
	input := reqForTest(t, "room_4")
	var prev []byte
	for range 2 {
		dir := t.TempDir()
		var out bytes.Buffer
		if err := run(strings.NewReader(input), &out, dir); err != nil {
			t.Fatal(err)
		}
		var result []map[string]any
		if err := json.Unmarshal(out.Bytes(), &result); err != nil || len(result) != 1 || result[0]["id"] != "room_4" {
			t.Fatalf("bad metadata %s", out.Bytes())
		}
		var all []byte
		for _, name := range []string{"base", "instance", "material", "depth", "normal"} {
			raw, err := os.ReadFile(filepath.Join(dir, "room_4__"+name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, raw...)
			im, err := png.Decode(bytes.NewReader(raw))
			if err != nil || im.Bounds() != image.Rect(0, 0, 960, 720) {
				t.Fatal("bad PNG")
			}
			if name == "instance" || name == "material" || name == "depth" {
				g, ok := im.(*image.Gray16)
				if !ok {
					t.Fatal("need 16 bit grayscale")
				}
				v := g.Gray16At(480, 360).Y
				if name == "instance" && v != 318 || name == "material" && v == 0 || name == "depth" && v != 2000 {
					t.Fatalf("bad channel %s=%v", name, v)
				}
			}
		}
		if prev != nil && !bytes.Equal(prev, all) {
			t.Fatal("non-deterministic render")
		}
		prev = all
		if err := run(strings.NewReader(input), &out, dir); err == nil {
			t.Fatal("nonempty output allowed")
		}
	}
}
func TestMaterialRenderRejectsUnsafeRequests(t *testing.T) {
	for _, req := range []string{reqForTest(t, "../x"), reqForTest(t, "A") + "{}", strings.Replace(reqForTest(t, "A"), "floor_wet_stone", "bad_finish", 1)} {
		dir := t.TempDir()
		if err := run(strings.NewReader(req), &bytes.Buffer{}, dir); err == nil {
			t.Fatal("bad request allowed")
		}
		files, err := os.ReadDir(dir)
		if err != nil || len(files) > 0 {
			t.Fatal("bad request wrote files")
		}
	}
}

func TestMaterialBatchFailureDoesNotLeavePartialChannels(t *testing.T) {
	dir := t.TempDir()
	input := strings.Replace(reqForTest(t, "A"), "}]}", `},{"id":"B","camera":{"FOV":0}}]}`, 1)
	var out bytes.Buffer
	err := run(strings.NewReader(input), &out, dir)
	if err == nil || !strings.Contains(err.Error(), "shot B") || out.Len() != 0 {
		t.Fatalf("incomplete batch not rejected: %v", err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatalf("partial channels left behind: %v %v", files, err)
	}
}

func TestMaterialComponentIdentity(t *testing.T) {
	for _, bad := range []string{
		`[{"index":318,"kind":"window"}]`,
		`[{"index":318,"kind":"floor"},{"index":318,"kind":"floor"}]`,
		`[{"index":318,"kind":"floor","finish_id":"invented"}]`,
	} {
		input := strings.Replace(reqForTest(t, "A"), `"shots"`, `"components":`+bad+`,"shots"`, 1)
		if err := run(strings.NewReader(input), &bytes.Buffer{}, t.TempDir()); err == nil {
			t.Fatalf("bad component accepted: %s", bad)
		}
	}
}
