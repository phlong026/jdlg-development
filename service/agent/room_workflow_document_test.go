package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestRoomWorkflowSurveyBindsOriginalPDFAcrossEqualPageImages(t *testing.T) {
	for _, scenario := range []string{"match", "swapped", "absent", "downgrade", "missing-document"} {
		t.Run(scenario, func(t *testing.T) {
			s, g, run, p := workflowFixture(t)
			pdf := bookHash([]byte("correct original"))
			doc := "D1"
			var packet, plan map[string]any
			if json.Unmarshal(mustJSON(t, p), &packet) != nil || json.Unmarshal(s.Plan, &plan) != nil {
				t.Fatal("fixture")
			}
			packet["payload"] = p.Payload
			scene := packet["scene"].(map[string]any)
			scene["version"] = "scene-gate-v2"
			scene["documents"] = map[string]string{doc: pdf}
			current := plan["sources"].([]any)[0].(map[string]any)
			current["document_sha256"] = pdf
			switch scenario {
			case "swapped":
				current["document_sha256"] = bookHash([]byte("different PDF"))
			case "absent":
				delete(current, "document_sha256")
			case "downgrade":
				scene["version"] = "scene-gate-v1"
			case "missing-document":
				delete(scene, "documents")
			}
			s.Plan = mustJSON(t, plan)
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, workflowFilename(run.UserID, g.roomPages())), mustJSON(t, packet), 0600); err != nil {
				t.Fatal(err)
			}
			gate := (&RunProcessor{RoomDeliveryDir: dir}).workflowGate(t.Context(), run, &g)
			note := gate.prepareDelivery(run, s, &g)
			if (scenario == "match") != (note == "" && g.Items[1].Structure != nil) {
				t.Fatal("wrong document outcome", scenario, note)
			}
			if scenario == "match" {
				current["document_sha256"] = bookHash([]byte("later PDF"))
				s.Plan = mustJSON(t, plan)
				if guide, _ := gate.guidance(run, s, &g, g.Items[1]); guide != "" {
					t.Fatal("stale document guidance")
				}
			}
		})
	}
}
func TestRoomWorkflowNeverMixesReplacedPDFPages(t *testing.T) {
	src := func(pdf string, page int) readDocumentSource {
		var s readDocumentSource
		if json.Unmarshal(mustJSON(t, map[string]any{"attachment_id": "test", "document_sha256": pdf, "pages": []any{map[string]int{"page": page}}}), &s) != nil {
			t.Fatal("fixture")
		}
		return s
	}
	old, fresh := bookHash([]byte("old")), bookHash([]byte("current"))
	for _, first := range []string{"", old, fresh} {
		got := mergeReadDocumentSource(src(first, 1), src(fresh, 2))
		if (first == fresh) != (len(got.Pages) == 2) {
			t.Fatal("mixed document sources", first)
		}
	}
}
