package route

import (
	"net/http"
	"strings"
	"testing"

	"service/tracking"
)

func TestProjectMetadataHTTPUsesCharacterLimitsAndKeepsRequestByteCap(t *testing.T) {
	router, _, _, _ := newProjectNoteHandlerFixture(t)
	const projects = "/api/v1/miniprogram/project-notes/projects"
	input := map[string]any{"name": strings.Repeat("宅", 100), "owner_id": "owner-a", "location": strings.Repeat("路", 200), "style": strings.Repeat("😀", 50)}
	created := projectNoteRequest(t, router, http.MethodPost, projects, input)
	if created.Code != http.StatusOK {
		t.Fatalf("valid Unicode metadata rejected: %d %s", created.Code, created.Body.String())
	}
	project := projectNoteData[tracking.ProjectNoteProject](t, created)
	for _, field := range []struct{ name, label, value string }{
		{"name", "项目名称", strings.Repeat("宅", 101)},
		{"location", "项目地点", strings.Repeat("😀", 101)},
		{"style", "建筑风格", strings.Repeat("😀", 51)},
	} {
		patch := map[string]any{"expected_revision": project.Revision, field.name: field.value}
		response := projectNoteRequest(t, router, http.MethodPatch, projects+"/"+project.ID, patch)
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), field.label) {
			t.Fatalf("invalid %s lacked precise error: %d %s", field.name, response.Code, response.Body.String())
		}
	}
	patched := projectNoteRequest(t, router, http.MethodPatch, projects+"/"+project.ID, map[string]any{
		"expected_revision": project.Revision, "name": strings.Repeat("😀", 50), "location": strings.Repeat("😀", 100),
	})
	if patched.Code != http.StatusOK {
		t.Fatalf("valid supplementary characters rejected: %d %s", patched.Code, patched.Body.String())
	}
	tooLarge := projectNoteRequest(t, router, http.MethodPost, projects, map[string]any{"name": strings.Repeat("a", 130<<10), "owner_id": "owner-a"})
	if tooLarge.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("request-byte cap changed: %d %s", tooLarge.Code, tooLarge.Body.String())
	}
}
