package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"service/agent/whitebox"
	"strings"
	"testing"
)

func TestImportedGlassRemainsDistinctFromItsFrame(t *testing.T) {
	faces, _, err := whitebox.ParseOBJ([]byte("g window_7\nv 0 0 0\nv 1 0 0\nv 0 0 1\nv 0.02 0 0\nf 1 2 3\nf 1 4 3\n"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := prepareScene(faces, whitebox.MaterialSpec{Components: map[int]whitebox.Finish{7: {Kind: "window"}}}, &sceneOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s.clay[0].Tone != 254 || s.clay[1].Tone >= 245 || faces[0].Tone != 200 {
		t.Fatal("window pane and frame became indistinguishable", s.clay)
	}
}

func TestFinalSurfaceTotalsMatchTheRenderedObjects(t *testing.T) {
	raw := strings.Replace(reqForTest(t, "object"), "floor_318", "chair_318", 1)
	model, _, _ := strings.Cut(raw, "\"shots\":")
	var in map[string]any
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		t.Fatal(err)
	}
	path := in["obj"].(string)
	obj, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, bytes.ReplaceAll(obj, []byte("floor_318"), []byte("chair_318")), 0600); err != nil {
		t.Fatal(err)
	}
	task := model + `"components":[{"kind":"chair","index":318}],"studio":true,"scene":{},"shots":[{"id":"object","subjects":[318],"camera":{"Eye":[0,0,2],"Look":[0,0,0],"OrthoWidth":4},"floor_finish":"floor_wet_stone"}]}`
	var out bytes.Buffer
	if err = run(strings.NewReader(task), &out, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	var records []struct {
		Scene struct {
			Surfaces map[int]struct {
				Parts    map[string]int
				Isolated int `json:"isolated_pixels"`
			}
		}
	}
	if err = json.Unmarshal(out.Bytes(), &records); err != nil {
		t.Fatal(err)
	}
	observed := records[0].Scene.Surfaces[318]
	if observed.Isolated == 0 || observed.Parts["other"] != observed.Isolated {
		t.Fatalf("bad evidence %+v", observed)
	}
}

func TestSceneControlsAreOptInAndNeverMoveEngineeringPasses(t *testing.T) {
	req := reqForTest(t, "fixed")
	for _, opts := range []string{`"scene":{},`, `"studio":true,"scene":{"poses":[{"index":318,"degrees":30}]},`} {
		if err := run(strings.NewReader("{"+opts+req[1:]), &bytes.Buffer{}, t.TempDir()); err == nil {
			t.Fatal("invalid scene request accepted")
		}
	}
	current, prev := t.TempDir(), t.TempDir()
	var out bytes.Buffer
	if err := run(strings.NewReader(req), &bytes.Buffer{}, prev); err != nil {
		t.Fatal(err)
	}
	if err := run(strings.NewReader(`{"studio":true,"scene":{"decorate":true},`+req[1:]), &out, current); err != nil {
		t.Fatal(err)
	}
	var meta []map[string]any
	if err := json.Unmarshal(out.Bytes(), &meta); err != nil || len(meta) != 1 || meta[0]["scene"] == nil {
		t.Fatalf("missing scene summary: %v", err)
	}
	read := func(dir, suffix string) []byte {
		raw, err := os.ReadFile(filepath.Join(dir, "fixed__"+suffix+".png"))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	for _, suffix := range []string{"base", "instance", "material", "depth", "normal"} {
		if !bytes.Equal(read(current, suffix), read(prev, suffix)) {
			t.Fatal("unexpected engineering change", suffix)
		}
	}
	_ = read(current, "scene_clay")
	if !bytes.Equal(read(current, "scene_support"), read(current, "studio_instance")) {
		t.Fatal("no decor expected on a slab")
	}
}
