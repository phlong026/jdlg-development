package agent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"service/model"
)

func TestAgentQueryDocumentCreated(t *testing.T) {
	s, repo, _, _ := queryFixture()
	no := "doc_" + strings.Repeat("d", 32)
	for _, tc := range []struct {
		name                   string
		number, version, title any
		valid                  bool
	}{
		{"published", no, 3, "一庭茶叙", true},
		{"invalid ID", "other", 3, "一庭茶叙", false},
		{"zero version", no, 0, "一庭茶叙", false},
		{"version overflow", no, 1 << 32, "一庭茶叙", false},
		{"missing title", no, 3, "", false},
		{"blank title", no, 3, "   ", false},
		{"long title", no, 3, strings.Repeat("a", 256), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			queryEventFixture(repo, "document.created", map[string]any{"document_no": tc.number, "version_no": tc.version, "title": tc.title, "object_key": "SECRET", "execution_id": "SECRET"})
			page, err := s.RunEvents(context.Background(), 41, repo.snapshot.Run.TaskNo, 10, 100)
			if !tc.valid {
				if !errors.Is(err, model.ErrAgentQueryResetRequired) {
					t.Fatalf("invalid document event: %v", err)
				}
				return
			}
			if err != nil || len(page.Events) != 1 || page.NextAfterSeq != 11 {
				t.Fatalf("document didn't advance: %+v %v", page, err)
			}
			var got map[string]any
			if err := json.Unmarshal(page.Events[0].Payload, &got); err != nil || !reflect.DeepEqual(got, map[string]any{"document_no": no, "version_no": float64(3), "title": "一庭茶叙"}) {
				t.Fatalf("unsafe document event: %v %v", got, err)
			}
		})
	}
}
