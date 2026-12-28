package route

import (
	"bytes"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"service/model"
)

func TestNineEightWritersAndRankMySQL(t *testing.T) {
	db, router, templates := reactionPageFixture(t)
	ctx := t.Context()
	likes := model.NewTemplateLikeModel(db)
	if err := likes.InitTable(); err != nil {
		t.Fatal(err)
	}
	const q = "?main_tab=home&page_size=500"
	ref := reactionPageRequest(t, router, q)
	checkReactionPage(t, ref, 500, 1)
	migrate := func(path string) {
		t.Helper()
		script, err := os.ReadFile("../sql/" + path + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.ExecContext(ctx, string(script)); err != nil {
			t.Fatal(err)
		}
	}
	timestamp := func() time.Time {
		t.Helper()
		var stamp time.Time
		if err := db.QueryRowContext(ctx, "SELECT updated_at FROM templates WHERE id=499").Scan(&stamp); err != nil {
			t.Fatal(err)
		}
		return stamp
	}
	old := timestamp()
	migrate("template_rank_pages_up")
	migrate("template_rank_prefix_up")
	const workers = 8
	db.SetMaxOpenConns(workers)
	db.SetMaxIdleConns(workers)
	check := func(want int) {
		t.Helper()
		var wrong, relationships, first int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM templates WHERE like_count<>id+IF(id=499,?,0) OR download_count<>id", want).Scan(&wrong); err != nil || wrong != 0 {
			t.Fatal(wrong, err)
		}
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM template_likes WHERE template_id=499 AND user_id BETWEEN 1 AND 8").Scan(&relationships); err != nil || relationships != want {
			t.Fatal(relationships, err)
		}
		if err := db.QueryRowContext(ctx, `SELECT id FROM templates FORCE INDEX (idx_public_tab_rank) WHERE main_tab='home'
            AND status='published' AND publish_scope='square' ORDER BY like_count DESC,created_at DESC,id DESC LIMIT 1`).Scan(&first); err != nil || (want > 0 && first != 499) || (want == 0 && first != 500) {
			t.Fatal(first, err)
		}
	}
	type result struct {
		liked bool
		count int64
		err   error
	}
	for _, add := range []bool{true, false} {
		ready := make(chan struct{}, workers)
		start := make(chan struct{})
		done := make(chan result, workers)
		for i := 1; i <= workers; i++ {
			go func(userID int64) {
				ready <- struct{}{}
				<-start
				liked, n, err := templates.ToggleLike(ctx, likes, userID, 499)
				done <- result{liked, n, err}
			}(int64(i))
		}
		for range workers {
			<-ready
		}
		close(start)
		counts := make([]int64, workers)
		for i := range counts {
			r := <-done
			if r.err != nil || r.liked != add {
				t.Errorf("add=%v liked=%v err=%v", add, r.liked, r.err)
			}
			counts[i] = r.count
		}
		slices.Sort(counts)
		for i, n := range counts {
			want := int64(499 + i)
			if add {
				want++
			}
			if n != want {
				t.Fatalf("committed count receipts %v", counts)
			}
		}
		if add {
			check(workers)
		} else {
			check(0)
		}
	}
	for _, id := range []int64{501, 502, 503} {
		if _, _, err := templates.ToggleLike(ctx, likes, 1, id); !errors.Is(err, model.ErrTemplateNotPublic) {
			t.Fatalf("id=%d err=%v", id, err)
		}
	}
	if _, err := db.ExecContext(ctx, "CREATE TRIGGER nine_rewrite BEFORE UPDATE ON templates FOR EACH ROW SET NEW.like_count=OLD.like_count"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := templates.ToggleLike(ctx, likes, 1, 499); err == nil {
		t.Fatal("silent counter change committed")
	}
	check(0)
	var total int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM template_likes").Scan(&total); err != nil || total != 0 {
		t.Fatal(total, err)
	}
	if _, err := db.ExecContext(ctx, "DROP TRIGGER nine_rewrite"); err != nil {
		t.Fatal(err)
	}
	// Exactly one row received a new server timestamp. Require that value
	// in the response before comparing the entire post-rollback payload.
	current := timestamp()
	if old.Equal(current) {
		t.Fatal("successful toggles did not advance updated_at")
	}
	at := func(stamp time.Time) []byte { return []byte(`"updated_at":"` + stamp.Format(time.RFC3339Nano) + `"`) }
	if bytes.Count(ref, at(old)) != 1 {
		t.Fatal("expected one original timestamp")
	}
	expected := bytes.Replace(ref, at(old), at(current), 1)
	if !bytes.Equal(expected, reactionPageRequest(t, router, q)) {
		t.Fatal("response after round trip")
	}
	migrate("template_rank_prefix_down")
	migrate("template_rank_pages_down")
	check(0)
	if !bytes.Equal(expected, reactionPageRequest(t, router, q)) {
		t.Fatal("response after rollback")
	}
}
