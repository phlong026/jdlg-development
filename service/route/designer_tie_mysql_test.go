package route

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"testing"

	"service/model"
)

func TestDesignerRepresentativeUsesStableLatestTie(t *testing.T) {
	db, r := designerPageFixture(t)
	if _, err := db.Exec("UPDATE templates SET created_at='2026-03-01' WHERE creator_user_id=1"); err != nil {
		t.Fatal(err)
	}
	tm := model.NewTemplateModel(db)
	for _, limit := range []int{1, 2, 8, 128, 500} {
		rows, err := tm.ListPublishedByCreatorUserID(1, "", limit, 0)
		if err != nil || len(rows) == 0 || rows[0].ID != 600 {
			t.Fatalf("different latest work for limit %d: %v", limit, err)
		}
	}
	before := templatePageSelects(t, db)
	var reply struct {
		Data struct {
			List []struct {
				ID   int              `json:"designer_user_id"`
				Work struct{ ID int } `json:"representative_work"`
			}
		}
	}
	if err := json.Unmarshal(designerRequest(t, r, "?page_size=50&sort=latest"), &reply); err != nil {
		t.Fatal(err)
	}
	if reads := templatePageSelects(t, db) - before; reads > 6 {
		t.Errorf("extra read for a tied timestamp: %d", reads)
	}
	for _, v := range reply.Data.List {
		if v.ID == 1 {
			if v.Work.ID != 600 {
				t.Errorf("representative=%d", v.Work.ID)
			}
			return
		}
	}
	t.Fatal("missing designer")
}

func TestDesignerPageMySQLBulkImport(t *testing.T) {
	db, r := designerPageFixture(t)
	_, err := db.Exec("INSERT INTO templates (id,name,category,main_tab,description,thumbnail,preview_url,images,price,is_free,download_count,like_count,status,publish_scope,creator,creator_user_id,created_at,updated_at) SELECT 1000+100*d.id+s.n,CONCAT('bulk-',d.id,'-',s.n),'villa','template','说明','https://example.org/a.jpg','','[]',12,0,s.n,101-s.n,'published','square','author',d.id,'2026-03-01','2026-03-01' FROM users d CROSS JOIN seq s WHERE d.id<=50 AND s.n<=100")
	if err != nil {
		t.Fatal(err)
	}
	tm := model.NewTemplateModel(db)
	for _, path := range []string{"?page_size=50&sort=latest", "?page_size=50&sort=latest&main_tab=material"} {
		n := templatePageSelects(t, db)
		raw := designerRequest(t, r, path)
		reads := templatePageSelects(t, db) - n
		// A deterministic ID tie-breaker avoids a second query per creator.
		const maxReads = 6
		if reads < 1 || reads > maxReads {
			t.Errorf("bulk %s: %d SELECTs, want 1..%d", path, reads, maxReads)
		}
		var reply struct {
			Data struct {
				List []struct {
					ID       int                                          `json:"designer_user_id"`
					Work     struct{ ID int }                             `json:"representative_work"`
					Previews struct{ Popular, Latest []struct{ ID int } } `json:"work_previews"`
				}
			}
		}
		if err := json.Unmarshal(raw, &reply); err != nil {
			t.Fatal(err)
		}
		if len(reply.Data.List) != 50 || bytes.Contains(raw, []byte("never-public")) {
			t.Fatal("missing cards or disclosure")
		}
		for _, card := range reply.Data.List {
			if path == "?page_size=50&sort=latest" {
				cnt, err := tm.CountPublishedByCreatorUserID(int64(card.ID), "")
				if err != nil {
					t.Fatal(err)
				}
				values, err := tm.ListPublishedByCreatorUserID(int64(card.ID), "", int(cnt), 0)
				if err != nil {
					t.Fatal(err)
				}
				if len(values) == 0 {
					t.Fatalf("missing original works for %d", card.ID)
				}
				if int64(card.Work.ID) != values[0].ID {
					t.Errorf("diff %d got=%d original=%d", card.ID, card.Work.ID, values[0].ID)
				}
			}

			if card.ID < 1 || card.ID > 50 {
				t.Fatalf("unexpected creator %d", card.ID)
			}
			if path == "?page_size=50&sort=latest" {
				if len(card.Previews.Latest) != 2 || card.Previews.Latest[0].ID != 1100+100*card.ID || len(card.Previews.Popular) != 2 || card.Previews.Popular[0].ID != card.ID {
					t.Fatalf("wrong previews %+v", card)
				}
			} else if card.Work.ID != card.ID || len(card.Previews.Latest) != 1 {
				t.Fatalf("wrong material %+v", card)
			}
		}
		t.Logf("bulk=%s selects=%d bytes=%d sha256=%x", path, reads, len(raw), sha256.Sum256(raw))
	}
}
