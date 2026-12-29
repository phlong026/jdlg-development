package route

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"service/function"
	"service/model"
)

func TestTemplateOriginAccessMySQL(t *testing.T) {
	f := newGenFixture(t)
	const ref = "https://example.org/origin-reference.jpg"
	f.exec(t, `UPDATE ai_tasks SET request_payload='{"prompt":"private recipe","images":["https://example.org/origin-reference.jpg"]}' WHERE id=5`)
	read := func(user, id, want int) {
		t.Helper()
		path := fmt.Sprintf("/api/v1/miniprogram/templates/%d/original-task", id)
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if user > 0 {
			token, err := function.GenerateToken(fmt.Sprintf("generate-%d", user))
			if err != nil {
				t.Fatal(err)
			}
			req = signedProfileGateRequest(t, path, token, "fixture-device")
		}
		w := httptest.NewRecorder()
		f.route.ServeHTTP(w, req)
		var reply struct {
			Code int `json:"code"`
			Data struct {
				Prompt     string
				References []string `json:"reference_image_urls"`
			} `json:"data"`
		}
		if json.Unmarshal(w.Body.Bytes(), &reply) != nil || w.Code != want || want == 200 && reply.Code != 0 || want != 200 && reply.Code != want {
			t.Errorf("user=%d template=%d got %d code %d, want %d", user, id, w.Code, reply.Code, want)
		}
		if strings.Contains(w.Body.String(), "private recipe") || strings.Contains(w.Body.String(), "template_unlocks") || strings.Contains(w.Body.String(), "ai_tasks") || reply.Data.Prompt != "" {
			t.Error("original task leaked private details")
		}
		if want == 200 {
			if len(reply.Data.References) != 1 || reply.Data.References[0] != ref {
				t.Error("lost authorized original reference")
			}
		} else if strings.Contains(w.Body.String(), ref) || strings.Contains(w.Body.String(), "image.jpg") {
			t.Error("unauthorized reference returned")
		}
	}
	read(0, 10, 401)
	read(1, 10, 200) // purchased platform template
	read(2, 10, 403) // original task owner is not automatically its storefront owner
	read(2, 11, 200) // free
	f.exec(t, "UPDATE templates SET creator_user_id=2,creator='用户投稿',source_type='ai_generated' WHERE id=10")
	read(1, 10, 200)
	read(2, 10, 200)
	for _, state := range []string{"pending", "draft", "archived", "rejected"} {
		f.exec(t, "UPDATE templates SET status='"+state+"' WHERE id=10")
		read(1, 10, 404)
		read(2, 10, 404)
	}
	f.exec(t, "UPDATE templates SET status='published',publish_scope='homepage_only' WHERE id=10")
	read(1, 10, 404)
	f.exec(t, "UPDATE templates SET publish_scope='square',creator_user_id=1 WHERE id=10")
	read(1, 10, 404)
	f.exec(t, "UPDATE templates SET source_type='admin_upload' WHERE id=10")
	read(1, 10, 404) // a legacy submission can predate the source_type column
	f.exec(t, "UPDATE templates SET creator='admin' WHERE id=10")
	read(1, 10, 200) // attributed platform upload
	f.exec(t, "UPDATE templates SET creator_user_id=NULL WHERE id=10", "RENAME TABLE template_unlocks TO unavailable_grants")
	read(1, 10, 500)
	read(1, 11, 200)
	f.exec(t, "RENAME TABLE unavailable_grants TO template_unlocks", "RENAME TABLE ai_tasks TO unavailable_tasks")
	read(1, 10, 500)
}

func TestTemplateOriginMismatchMySQL(t *testing.T) {
	for _, dedicated := range []bool{true, false} {
		t.Run(fmt.Sprint("dedicated=", dedicated), func(t *testing.T) {
			f := newGenFixture(t)
			f.exec(t, "UPDATE templates SET creator='用户投稿',source_type='ai_generated',creator_user_id=1,internal_prompt='copied private' WHERE id=10")
			detail := func(want bool) {
				t.Helper()
				item, err := model.NewTemplateModel(f.db).GetByID(10)
				if err != nil {
					t.Fatal(err)
				}
				data := templateToResponse(item, false, nil, model.NewAITaskModel(f.db))
				if data["has_original_task"] != want {
					t.Errorf("original task availability = %v, want %v", data["has_original_task"], want)
				}
			}
			detail(false)
			submit := func(status int) string {
				t.Helper()
				if dedicated {
					return f.post(t, 1, 10, genKeyBody, status)
				}
				return f.draw(t, 1, drawTemplateBody, status, "")
			}
			if !dedicated {
				f.drawRoutes(f.db)
			}
			submit(404)
			f.check(t, 100, 0)
			f.exec(t, "UPDATE templates SET creator_user_id=2 WHERE id=10")
			detail(true)
			first := submit(200)
			f.exec(t, "UPDATE templates SET creator_user_id=1 WHERE id=10")
			if replay := submit(200); replay != first {
				t.Error("an existing receipt changed on replay")
			}
			if dedicated {
				f.check(t, 80, 1)
			} else {
				f.checkDraw(t, 60, 1)
			}
		})
	}
}

func TestTemplateOriginOverrideMySQL(t *testing.T) {
	f := newGenFixture(t)
	f.exec(t, `UPDATE ai_tasks SET request_payload='{"tool_id":999,"prompt":"wrong-source-prompt","private_source":"wrong-source-metadata"}' WHERE id=5`,
		"UPDATE templates SET creator='用户投稿',source_type='ai_generated',creator_user_id=1,internal_prompt='copied private',make_same_prompt='reviewed override' WHERE id=10")
	f.post(t, 1, 10, genKeyBody, 200)
	f.drawRoutes(f.db)
	f.draw(t, 1, drawTemplateBody, 200, "")
	var count int
	err := f.db.QueryRow(`SELECT COUNT(*) FROM ai_tasks WHERE user_id=1 AND request_payload LIKE '%reviewed override%' AND request_payload NOT LIKE '%copied private%' AND request_payload NOT LIKE '%wrong-source-%' AND JSON_EXTRACT(request_payload,'$.private_source') IS NULL AND JSON_EXTRACT(request_payload,'$.tool_id') IS NULL AND tool_id IS NULL`).Scan(&count)
	if err != nil || count != 2 {
		t.Errorf("managed recipe should not inherit unrelated source data: %d %v", count, err)
	}
}
