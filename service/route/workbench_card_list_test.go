package route

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"service/tracking"
)

func TestWorkbenchCardsLimitResponseWithoutChangingDetail(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, _ := newWorkbenchHandlerFixture(t, &scope)
	body := "  " + strings.Repeat("庭院", 30000) + "不应下发的尾段"
	created := workbenchRequest(t, router, http.MethodPost, "/workbench/contents", tracking.Draft{Title: "长文", Body: body, BodyFormat: "plain", Rights: "own", Owner: "owner-a"})
	if created.Code != 200 {
		t.Fatal(created.Code)
	}
	var doc struct{ Data tracking.Content }
	if err := json.Unmarshal(created.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	get := func(path string) string {
		r := workbenchRequest(t, router, "GET", "/workbench/contents"+path, nil)
		if r.Code != 200 {
			t.Fatal(r.Code)
		}
		return r.Body.String()
	}
	full := get("?limit=20")
	cards := get("?limit=20&cards=1&window_pages=4")
	t.Logf("original_bytes=%d card_bytes=%d", len(full), len(cards))
	if len(cards) > 3000 || !strings.Contains(cards, "庭院") || strings.Contains(cards, "不应下发的尾段") {
		t.Fatalf("full=%d cards=%d", len(full), len(cards))
	}
	if !strings.Contains(full, "不应下发的尾段") || !strings.Contains(get("/"+doc.Data.ID), "不应下发的尾段") {
		t.Fatal("full response was truncated")
	}
	scope.Owners = []string{"owner-b"}
	if strings.Contains(get("?limit=20&cards=1"), doc.Data.ID) {
		t.Fatal("card escaped owner selection")
	}
}

func TestWorkbenchCardUsesFirstParagraphAndMatchingAuthorizedCover(t *testing.T) {
	cover := tracking.Asset{Kind: "image", ID: "cover", URL: "private"}
	item := tracking.Content{Type: "article", BodyFormat: "article_v2", Body: `{"schema":1,"blocks":[{"kind":"image","media_id":"b"},{"kind":"paragraph","text":" "},{"kind":"paragraph","text":" 首段 "},{"kind":"paragraph","text":"末段"}]}`, Cover: &cover, Media: []tracking.Asset{{ID: "a", Kind: "image"}, {ID: "b", Kind: "image", URL: "private", Title: "private"}}}
	card := workbenchCard(item)
	if card.Summary != "首段" || len(card.Media) != 1 || card.Media[0].ID != "b" || card.Cover.ID != "cover" || card.Body != "" || card.Media[0].URL != "" || card.Cover.URL != "" || item.Cover.URL != "private" || item.Media[1].URL != "private" {
		t.Fatal(card)
	}
	item.ReadOnly = true
	readOnly := workbenchCard(item)
	if readOnly.Cover.URL != "private" || readOnly.Summary != "" || len(readOnly.Media) != 0 {
		t.Fatal(readOnly)
	}
	doc := workbenchCard(tracking.Content{Type: "document", BodyFormat: "document_v1", Media: []tracking.Asset{{Kind: "document", ID: "doc1", MIME: "application/pdf", URL: "private"}}})
	if len(doc.Media) != 1 || doc.Media[0].MIME != "application/pdf" || doc.Media[0].URL != "" {
		t.Fatal(doc)
	}
}

func TestWorkbenchContextFirstCardsUseSameCallerScopeAndListPolicy(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, _ := newWorkbenchHandlerFixture(t, &scope)
	for i := 0; i < 25; i++ {
		r := workbenchRequest(t, router, http.MethodPost, "/workbench/contents", tracking.Draft{Title: "院落" + strconv.Itoa(i), Owner: "owner-a", BodyFormat: "plain", Body: strings.Repeat("设计", 50) + "隐藏尾部", Rights: "own"})
		if r.Code != 200 {
			t.Fatalf("seed: %d %s", r.Code, r.Body.String())
		}
	}
	get := func(query string) []tracking.Content {
		r := workbenchRequest(t, router, "GET", "/workbench/context"+query, nil)
		if r.Code != 200 || strings.Contains(r.Body.String(), "隐藏尾部") {
			t.Fatalf("status=%d leaked body or bad response", r.Code)
		}
		var out struct {
			Data struct {
				FirstCards struct {
					Items []tracking.Content `json:"items"`
				} `json:"first_cards"`
			}
		}
		if err := json.Unmarshal(r.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Data.FirstCards.Items
	}
	if get("") != nil {
		t.Fatal("ordinary context must not read cards")
	}
	if len(get("?cards=1&limit=20&sort=created_at")) != 20 {
		t.Fatal("first page missing")
	}
	if len(get("?cards=1&limit=20&sort=created_at&window_pages=2")) != 25 {
		t.Fatal("second page missing")
	}
	if rows := get("?cards=1&limit=20&content_q=nomatch"); rows == nil || len(rows) != 0 {
		t.Fatal("search not applied")
	}
	scope.Owners = []string{"owner-b"}
	if rows := get("?cards=1&limit=20&owner=owner-a"); rows != nil {
		t.Fatal("stale owner may not supply a page")
	}
	if rows := get("?cards=1&limit=20"); rows == nil || len(rows) != 0 {
		t.Fatal("previous scope visible")
	}
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "false")
	if rows := get("?cards=1&limit=20"); rows != nil {
		t.Fatal("disabled context returned a page")
	}
}

func TestWorkbenchContextSeparatesOptionalCardError(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, _ := newWorkbenchHandlerFixture(t, &scope)
	query := "?cards=1&limit=20&as_of=invalid"
	r := workbenchRequest(t, router, http.MethodGet, "/workbench/context"+query, nil)
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"first_cards_error":{"code":400,"msg":"时间格式无效"}`) || strings.Contains(r.Body.String(), `"first_cards":`) {
		t.Fatalf("optional list error lost: %d %s", r.Code, r.Body.String())
	}
	if code := workbenchRequest(t, router, http.MethodGet, "/workbench/contents"+query, nil).Code; code != 400 {
		t.Fatalf("ordinary list error status changed: %d", code)
	}
}
