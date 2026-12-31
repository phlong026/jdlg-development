package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestCollectionRefusesAnUnsupportedSchemeOrArbitraryInstance(t *testing.T) {
	for _, scene := range []string{`{"palette":"unregistered"}`, `{"assets":[{"index":318,"profile":"bed"}]}`} {
		raw := strings.Replace(reqForTest(t, "stage"), `{"scale"`, `{"studio":true,"scene":`+scene+`,"scale"`, 1)
		if err := run(strings.NewReader(raw), &bytes.Buffer{}, t.TempDir()); err == nil {
			t.Fatalf("unsupported scene accepted: %s", scene)
		}
	}
}

func TestProbeReportsActualPalette(t *testing.T) {
	raw := strings.Replace(reqForTest(t, "stage"), `{"scale"`, `{"studio":true,"scene":{"palette":"oak_mist","probe_only":true},"scale"`, 1)
	var out bytes.Buffer
	if err := run(strings.NewReader(raw), &out, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	var frames []struct {
		Scene struct {
			Colors map[string]string `json:"colors"`
		}
	}
	if err := json.Unmarshal(out.Bytes(), &frames); err != nil || len(frames) != 1 || len(frames[0].Scene.Colors) != 14 {
		t.Fatal("missing render palette")
	}
}
