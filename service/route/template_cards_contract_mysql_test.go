package route

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"reflect"
	"testing"
)

// A client receiving first_cards can continue the same frozen selection with
// either representation. Pagination, protected previews and published quotes
// must agree. Only the compact opt-in can omit the creator and detail fields.
func TestCompactSquareContractAndExpiredCursorMySQL(t *testing.T) {
	db, router, templates := templatePageFixture(t)
	cache := withSquareSnapshots(t, templates)
	for _, size := range []int{12, 500} {
		path := fmt.Sprintf("?main_tab=home&square_exact=1&page_size=%d", size)
		read := func(url string) ([]map[string]any, string, int, int) {
			t.Helper()
			n := templatePageSelects(t, db)
			raw := templatePageRequest(t, router, url)
			reads := templatePageSelects(t, db) - n
			var result struct {
				Code int
				Data struct {
					List        []map[string]any
					Total, Page int
					More        bool   `json:"has_more"`
					Snapshot    string `json:"snapshot_id"`
				}
			}
			if err := json.Unmarshal(raw, &result); err != nil || result.Code != 0 || bytes.Contains(raw, []byte("never-public")) {
				t.Fatal("invalid response or private field")
			}
			d := result.Data
			if d.Total != 500 || d.Page != 1 || d.More != (size < 500) || len(d.List) != size || d.Snapshot == "" || d.Snapshot == "0" {
				t.Fatal("invalid page")
			}
			return d.List, d.Snapshot, len(raw), reads
		}
		full, id, fullBytes, fullReads := read(path)
		cards, snapshot, cardBytes, cardReads := read(path + "&view=cards")
		t.Logf("size=%d full_bytes=%d card_bytes=%d full_reads=%d card_reads=%d", size, fullBytes, cardBytes, fullReads, cardReads)
		if snapshot != id || cardBytes >= fullBytes || fullReads != 4 || cardReads != 3 {
			t.Error("compact page must reuse the rank and avoid hydration of creator profiles")
		}
		for i, card := range cards {
			if card["id"] != float64(500-i) || full[i]["description"] != "说明" || (i == 0 && card["budget_reference"] == nil) {
				t.Fatal("order, full response or published quote changed")
			}
			for _, key := range []string{"id", "name", "category", "main_tab", "sub_tab", "third_tab", "image_width", "image_height", "thumbnail", "budget_reference"} {
				if !reflect.DeepEqual(card[key], full[i][key]) {
					t.Fatalf("different %s at slot %d", key, i)
				}
			}
		}
		cache.FlushAll()
		before := templatePageSelects(t, db)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/miniprogram/templates"+path+"&view=cards&page=2&snapshot_id="+snapshot, nil))
		if w.Code != 409 || bytes.Contains(w.Body.Bytes(), []byte(`"list"`)) || templatePageSelects(t, db) != before {
			t.Fatal("expired card snapshot must fail before reading templates")
		}
	}
}
