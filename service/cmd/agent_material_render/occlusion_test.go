package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// A small foreground panel covers the middle of the subject. Only the final
// frontmost ID can explain those lost pixels.
func TestFinalVisibilityIdentifiesForegroundAndAvoidsLightingForSearch(t *testing.T) {
	var input map[string]any
	if err := json.Unmarshal([]byte(reqForTest(t, "probe")), &input); err != nil {
		t.Fatal(err)
	}
	path := input["obj"].(string)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString("g wall_4\nv -.3 -.3 1\nv .3 -.3 1\nv 0 .3 1\nf 4 5 6\n"); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	input["components"] = []map[string]any{{"kind": "floor", "index": 318}, {"kind": "wall", "index": 4}}
	input["studio"] = true
	input["scene"] = map[string]bool{"probe_only": true}
	input["shots"].([]any)[0].(map[string]any)["subjects"] = []int{318}
	raw, _ := json.Marshal(input)
	dir := t.TempDir()
	var buf bytes.Buffer
	if err = run(strings.NewReader(string(raw)), &buf, dir); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) > 0 {
		t.Fatal("visibility probes must not publish any image")
	}
	var result []struct {
		Scene struct {
			Background int `json:"background_pixels"`
			Surfaces   map[int]struct {
				Parts    map[string]int
				Blockers map[int]int
				Isolated int `json:"isolated_pixels"`
			}
		}
	}
	if err = json.Unmarshal(buf.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	r := result[0].Scene.Surfaces[318]
	if len(r.Blockers) != 1 || r.Blockers[4] <= 0 || r.Isolated != r.Parts["other"]+r.Blockers[4] ||
		result[0].Scene.Background+r.Isolated != width*height {
		t.Fatalf("occlusion attribution failed %+v", r)
	}
}
