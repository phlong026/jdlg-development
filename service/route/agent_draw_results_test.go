package route

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/model"
)

type agentResultStorageFake struct{ signed []string }

func (*agentResultStorageFake) Get(context.Context, string, int64) ([]byte, error) { return nil, nil }
func (s *agentResultStorageFake) PreviewURL(_ context.Context, key string) (string, error) {
	s.signed = append(s.signed, key)
	return "https://private.invalid/" + key + "?signed=fixture", nil
}

func agentDrawResultFixture(t *testing.T) *model.AITask {
	t.Helper()
	no := "agt_1111111111111111111111111111"
	object := func(folder, kind string) model.AgentStoredObject {
		return model.AgentStoredObject{ObjectKey: "prefix/agent/results/7/" + no + "/" + folder + "/" + kind + ".png", Size: 4, MIMEType: "image/png", SHA256: strings.Repeat("a", 64)}
	}
	images := []model.AgentStoredImage{}
	for _, slot := range []int{1, 2} {
		folder := strings.Repeat(string(rune('a'+slot)), 32)
		preview := object(folder, "preview")
		images = append(images, model.AgentStoredImage{Index: slot, Raw: object(folder, "raw"), Preview: &preview})
	}
	raw, err := json.Marshal(map[string]any{"agent_storage": model.AgentImageManifest{Version: 1, Images: images}, "requested_count": 3, "generated_count": 2, "refunded_stones": 5, "refunded_image_count": 1, "url_raw": "https://must-not-leak.invalid/raw", "execution_meta": map[string]any{"secret": "provider-private"}, "extra_new_field": "unexpected-private-field"})
	if err != nil {
		t.Fatal(err)
	}
	return &model.AITask{TaskNo: no, UserID: 7, Status: "success", ResultPayload: sql.NullString{String: string(raw), Valid: true}}
}

func TestAgentDrawLegacyPreviewWhitelistAndSparseDownload(t *testing.T) {
	task := agentDrawResultFixture(t)
	storage := &agentResultStorageFake{}
	result := agentDrawPublicResult(task, storage)
	raw, _ := json.Marshal(result)
	for _, secret := range []string{"/raw.png", "agent_storage", "execution_meta", "provider-private", "must-not-leak", "extra_new_field"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("private field leaked: %s", secret)
		}
	}
	if len(storage.signed) != 2 {
		t.Fatal("preview count mismatch")
	}
	for i, key := range storage.signed {
		original, err := agentDrawRawObject(task, i)
		if err != nil || original.ObjectKey != strings.Replace(key, "/preview.png", "/raw.png", 1) {
			t.Fatalf("preview/download mismatch at %d: %v", i, err)
		}
	}
	if _, err := agentDrawRawObject(task, 2); err == nil {
		t.Fatal("non-displayed index accepted")
	}
	task.UserID = 8
	if _, err := agentDrawRawObject(task, 0); err == nil {
		t.Fatal("foreign manifest accepted")
	}
}

func TestAgentDrawOriginalSignsOnlyExplicitAuthorizedBranch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	task := agentDrawResultFixture(t)
	storage := &agentResultStorageFake{}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/download", nil)
	serveAgentDrawOriginal(c, task, 0, false, storage)
	if recorder.Code != 200 || len(storage.signed) != 1 || !strings.HasSuffix(storage.signed[0], "/raw.png") || recorder.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("original signing failed: %d", recorder.Code)
	}
	// The helper receives no arbitrary URL/path and refuses unfinished tasks.
	task.Status = "running"
	recorder = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/download", nil)
	serveAgentDrawOriginal(c, task, 0, false, storage)
	if recorder.Code != 404 || len(storage.signed) != 1 {
		t.Fatal("unfinished original signed")
	}
}
