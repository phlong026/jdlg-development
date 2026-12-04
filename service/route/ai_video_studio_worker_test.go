package route

import (
	"context"
	"encoding/json"
	"service/aivideostudio"
	"service/model"
	"testing"
)

func TestStudioPersistedDraftBuildMeetsProviderContract(t *testing.T) {
	for _, test := range []struct {
		resolution string
		duration   int
	}{{"768p", 30}, {"2k", 15}} {
		r, e := buildStudioGeneration(context.Background(), nil, model.StudioWorkerTask{ID: "task", Snapshot: model.AIVideoStudioDraft{Mode: "text", Prompt: "courtyard", Ratio: "16:9", Resolution: test.resolution, Duration: test.duration, References: json.RawMessage(`[]`)}})
		if e != nil {
			t.Fatal(e)
		}
		if e = aivideostudio.ValidateGenerationRequest(r); e != nil {
			t.Fatal("stored draft violates provider contract", test.resolution, e)
		}
		if r.Duration != test.duration {
			t.Fatalf("stored duration was changed: got %d, want %d", r.Duration, test.duration)
		}
	}
}
