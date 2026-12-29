package route

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNineSearchAlternatingCreatorAndPriceMySQL(t *testing.T) {
	db, r, _ := templatePageFixture(t)
	const path = "/search?keyword=villa&page_size=100"
	checkTemplatePage(t, templatePageRequest(t, r, path), 100, 1)
	// Alternate known, missing, and NULL creators in consecutive Scan calls.
	for _, q := range []string{
		"UPDATE user_profiles SET nickname='工作室' WHERE user_id=1",
		"UPDATE templates SET creator_user_id=CASE MOD(id,4) WHEN 0 THEN 1 WHEN 1 THEN NULL WHEN 2 THEN 10 ELSE 2 END WHERE id>400",
	} {
		if _, e := db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	for _, name := range []string{"工作室", "新昵称"} {
		if _, e := db.Exec("UPDATE user_profiles SET nickname=? WHERE user_id=1", name); e != nil {
			t.Fatal(e)
		}
		raw := templatePageRequest(t, r, path)
		var reply struct {
			Data struct {
				List []struct {
					ID      int
					Creator int          `json:"creator_user_id"`
					Info    *pageCreator `json:"creator_info"`
					Free    bool         `json:"is_free"`
					Images  string
				}
				Total int
			}
		}
		if err := json.Unmarshal(raw, &reply); err != nil || reply.Data.Total != 500 || len(reply.Data.List) != 100 || strings.Contains(string(raw), "never-public") {
			t.Fatal("search payload", err)
		}
		for i, item := range reply.Data.List {
			if item.ID != 500-i || item.Free != (item.ID%2 != 0) || (!item.Free && item.Images != "[]") {
				t.Fatal("price or order", i)
			}
			want := []int{1, 0, 10, 2}[item.ID%4]
			if want != item.Creator || (item.Info == nil) != (want == 0) {
				t.Fatal("creator crossed cards", i)
			}
			if item.Info != nil && (item.Info.UserID != int64(want) || item.Info.Name != []string{name, "", "匿名设计师", "user2"}[item.ID%4]) {
				t.Fatal("creator stale or invalid fallback", i)
			}
		}
	}
	sevenPageWork(t, db, func() []byte { return templatePageRequest(t, r, path) }, 3, 0)
}
