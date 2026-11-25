package route

import (
	"net/http"
	"testing"

	"service/tracking"
)

func TestProjectNoteCreateHTTPAcceptsOperationIDAndReplaysCommittedResult(t *testing.T) {
	router, _, _, _ := newProjectNoteHandlerFixture(t)
	const projects = "/api/v1/miniprogram/project-notes/projects"
	input := map[string]any{"operation_id": "http-project-create-0001", "name": "张宅", "owner_id": "owner-a", "customer_ref": "u:202"}
	created := projectNoteRequest(t, router, http.MethodPost, projects, input)
	if created.Code != http.StatusOK {
		t.Fatal(created.Code, created.Body.String())
	}
	project := projectNoteData[tracking.ProjectNoteProject](t, created)
	replayed := projectNoteRequest(t, router, http.MethodPost, projects, input)
	if replayed.Code != http.StatusOK || projectNoteData[tracking.ProjectNoteProject](t, replayed).ID != project.ID {
		t.Fatalf("project replay = %d %s", replayed.Code, replayed.Body.String())
	}
	input["name"] = "不同项目"
	conflict := projectNoteRequest(t, router, http.MethodPost, projects, input)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("project replay mismatch = %d %s", conflict.Code, conflict.Body.String())
	}
	path := projects + "/" + project.ID + "/notes"
	draft := map[string]any{"operation_id": "http-note-create-0001", "title": "首版", "body": "正文", "body_format": "plain"}
	created = projectNoteRequest(t, router, http.MethodPost, path, draft)
	if created.Code != http.StatusOK {
		t.Fatal(created.Code, created.Body.String())
	}
	note := projectNoteData[tracking.ProjectNote](t, created)
	for i := 0; i < 3; i++ {
		replayed = projectNoteRequest(t, router, http.MethodPost, path, draft)
		if replayed.Code != http.StatusOK || projectNoteData[tracking.ProjectNote](t, replayed).ID != note.ID {
			t.Fatalf("note replay %d = %d %s", i, replayed.Code, replayed.Body.String())
		}
	}
	draft["body"] = "不同正文"
	conflict = projectNoteRequest(t, router, http.MethodPost, path, draft)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("note replay mismatch = %d %s", conflict.Code, conflict.Body.String())
	}
	draft["unexpected_operation_field"] = true
	rejected := projectNoteRequest(t, router, http.MethodPost, path, draft)
	if rejected.Code != http.StatusBadRequest {
		t.Fatalf("strict decoding was weakened = %d %s", rejected.Code, rejected.Body.String())
	}
}
