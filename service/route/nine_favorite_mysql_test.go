package route

import (
	"bytes"
	"encoding/json"
	"testing"

	"service/model"
)

func TestNineFavoriteAuthorAndLegacySlotsMySQL(t *testing.T) {
	db, get := favoritePageFixture(t)
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	// Current favorites come first, even when a newer legacy like overlaps.
	// A quoted price is not a grant, and a legacy login is not a public alias.
	exec("UPDATE templates SET creator_user_id=NULL,creator='  Wx_hidden  ' WHERE id IN (100,101)")
	exec("UPDATE user_favorites SET created_at='2026-02-01' WHERE user_id=3")
	check := func(path string, first, count int) {
		t.Helper()
		raw := get(path)
		var reply struct {
			Code int
			Data struct {
				Total int
				List  []struct {
					ID                      int
					Author, Image, Subtitle string
					CreatedAt               string `json:"created_at"`
				}
			}
		}
		if err := json.Unmarshal(raw, &reply); err != nil || reply.Code != 0 || reply.Data.Total != 104 || len(reply.Data.List) != count {
			t.Fatal("favorite slots or total changed", err)
		}
		if bytes.Contains(bytes.ToLower(raw), []byte("wx_hidden")) || bytes.Contains(raw, []byte("never-public")) {
			t.Error("private author or prompt exposed")
		}
		for i, card := range reply.Data.List {
			if card.ID != first-i || card.Subtitle != "说明" || card.ID%2 == 0 && card.Image != "" {
				t.Fatal("incorrect sort, subtitle or paid media", i)
			}
			if card.ID >= 100 && card.Author != "匿名设计师" {
				t.Error("internal identity used as author")
			}
			if card.ID == 101 && card.CreatedAt != "0001-01-01T00:00:00Z" {
				t.Error("synthesized legacy timestamp")
			}
		}
		sevenPageWork(t, db, func() []byte { return get(path) }, 5, 0)
	}
	check("?page_size=20", 100, 20)
	check("?page=6&page_size=20", 101, 1)
	exec("UPDATE templates SET creator='工作室' WHERE id=101")
	if !bytes.Contains(get("?page=6&page_size=20"), []byte("工作室")) {
		t.Fatal("visible fallback did not refresh")
	}
	exec("UPDATE templates SET publish_scope='homepage_only' WHERE id=101")
	if !bytes.Contains(get("?page=6&page_size=20"), []byte(`"list":[]`)) {
		t.Fatal("withdrawing the last visible card did not empty page six")
	}
}

func TestNineFavoriteInternalNamesMySQL(t *testing.T) {
	db, get := favoritePageFixture(t)
	exec := func(q string) {
		t.Helper()
		if _, e := db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	exec("INSERT INTO user_favorites(user_id,target_type,target_id) VALUES(3,'designer',2),(3,'designer',1)")
	exec("UPDATE users SET username=CONCAT('  Wx_secret',id) WHERE id IN(1,2)")
	exec("UPDATE user_profiles SET nickname=' wx_private' WHERE user_id=1")
	check := func(titles ...string) {
		t.Helper()
		raw := get("?type=designer")
		var r struct {
			Data struct {
				Total int
				List  []struct{ Title string }
			}
		}
		if e := json.Unmarshal(raw, &r); e != nil || r.Data.Total != 2 || len(r.Data.List) != len(titles) || bytes.Contains(bytes.ToLower(raw), []byte("wx_")) {
			t.Errorf("hidden names or positions incorrect, total=%d visible=%d", r.Data.Total, len(r.Data.List))
			return
		}
		for i, name := range titles {
			if r.Data.List[i].Title != name {
				t.Errorf("wrong display name %d", i)
			}
		}
	}
	check("设计师", "设计师")
	exec("UPDATE user_profiles SET nickname=' 新工作室 ' WHERE user_id=1")
	exec("UPDATE users SET username='别墅设计' WHERE id=2")
	check("新工作室", "别墅设计")
	exec("UPDATE user_profiles SET designer_visible=0 WHERE user_id=1")
	check("别墅设计")
	exec("UPDATE users SET user_type='management' WHERE id=2")
	check()
	assets := model.NewInspirationAssetModel(db)
	if err := assets.InitTable(); err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO inspiration_assets(id,title,status,creator,description,cover_image,images,tags) VALUES(1,'I','published',' WX_hidden ','','','[]','[]')")
	for _, name := range []string{"匿名设计师", "工作室"} {
		card := buildNonTemplateFavoriteCard(favoriteRef{TargetType: model.FavoriteTargetInspiration, TargetID: 1}, nil, assets, nil, nil, nil)
		if card == nil || card["author"] != name {
			t.Errorf("incorrect inspiration fallback")
		}
		exec("UPDATE inspiration_assets SET creator='工作室' WHERE id=1")
	}
}

func TestNineFavoriteFailuresDoNotLeakMySQL(t *testing.T) {
	db, get := favoritePageFixtureExpect(t, 500)
	if _, err := db.Exec("DROP TABLE user_favorites"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"?page_size=20", "/status?target_type=template&target_id=100"} {
		var reply struct {
			Code int
			Msg  string
		}
		raw := get(path)
		if err := json.Unmarshal(raw, &reply); err != nil || reply.Code != 500 || reply.Msg == "" || bytes.Contains(raw, []byte("user_favorites")) || bytes.Contains(raw, []byte("1146")) {
			t.Errorf("database failure escaped from %s", path)
		}
	}
}
