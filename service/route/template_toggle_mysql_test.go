package route

import (
	"context"
	"testing"
	"time"

	"service/model"
)

// Exercise the relationship transaction, not just the standalone counter.
func TestTemplateToggleDifferentRowsMySQL(t *testing.T) {
	db, _, templates := reactionPageFixture(t)
	ctx := t.Context()
	likes := model.NewTemplateLikeModel(db)
	if err := likes.InitTable(); err != nil {
		t.Fatal(err)
	}
	if liked, n, err := templates.ToggleLike(ctx, likes, 1, 100); err != nil || !liked || n != 101 {
		t.Fatal(liked, n, err)
	}
	before := templatePageSelects(t, db)
	if liked, n, err := templates.ToggleLike(ctx, likes, 1, 100); err != nil || liked || n != 100 {
		t.Fatal(liked, n, err)
	}
	if n := templatePageSelects(t, db) - before; n != 2 {
		t.Errorf("cancel SELECTs=%d, want template lock and counter verification", n)
	}
	const writers = 8
	db.SetMaxOpenConns(writers)
	db.SetMaxIdleConns(writers)
	type result struct {
		id    int64
		liked bool
		count int64
		err   error
	}
	for _, add := range []bool{true, false, true, false} {
		ready, start := make(chan struct{}, writers), make(chan struct{})
		results := make(chan result, writers)
		for i := range writers {
			go func(id int64) {
				ready <- struct{}{}
				<-start
				liked, n, err := templates.ToggleLike(ctx, likes, id-99, id)
				results <- result{id, liked, n, err}
			}(int64(100 + i))
		}
		for range writers {
			<-ready
		}
		close(start)
		delta := 0
		if add {
			delta = 1
		}
		for range writers {
			r := <-results
			if r.err != nil || r.liked != add || r.count != r.id+int64(delta) {
				t.Errorf("add=%v result=%+v", add, r)
			}
		}
		var wrong, total, matched int
		err := db.QueryRowContext(ctx, `SELECT COUNT(*),
			(SELECT COUNT(*) FROM template_likes),
			(SELECT COUNT(*) FROM template_likes WHERE user_id BETWEEN 1 AND 8 AND template_id=user_id+99)
			FROM templates WHERE like_count<>id+IF(id BETWEEN 100 AND 107,?,0)`, delta).Scan(&wrong, &total, &matched)
		if err != nil || wrong != 0 || total != writers*delta || matched != total {
			t.Fatalf("add=%v wrong=%d total=%d matched=%d err=%v", add, wrong, total, matched, err)
		}
	}
	// A rejected counter change must also undo a successful deletion.
	if _, err := db.ExecContext(ctx, "INSERT INTO template_likes (user_id, template_id) VALUES (1,100)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "CREATE TRIGGER preserve_count BEFORE UPDATE ON templates FOR EACH ROW SET NEW.like_count=OLD.like_count"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := templates.ToggleLike(ctx, likes, 1, 100); err == nil {
		t.Fatal("silent mismatch committed")
	}
	if liked, err := likes.HasLiked(1, 100); err != nil || !liked {
		t.Fatal("cancellation did not roll back", err)
	}
}

// The membership decision must see the transaction that held the template
// lock, even when this call started before that writer committed.
func TestTemplateToggleAfterLockWaitMySQL(t *testing.T) {
	db, _, templates := reactionPageFixture(t)
	db.SetMaxOpenConns(4)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	likes := model.NewTemplateLikeModel(db)
	if err := likes.InitTable(); err != nil {
		t.Fatal(err)
	}
	for _, insert := range []bool{true, false} {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		n, query := 100, "DELETE FROM template_likes WHERE user_id=1 AND template_id=100"
		if insert {
			n, query = 101, "INSERT INTO template_likes (user_id,template_id) VALUES (1,100)"
		}
		if _, err = tx.ExecContext(ctx, "UPDATE templates SET like_count=? WHERE id=100", n); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
		type result struct {
			liked bool
			n     int64
			err   error
		}
		done := make(chan result, 1)
		go func() { on, count, err := templates.ToggleLike(ctx, likes, 1, 100); done <- result{on, count, err} }()
		for {
			var waiting bool
			if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM performance_schema.data_locks WHERE OBJECT_SCHEMA=DATABASE() AND OBJECT_NAME='templates' AND LOCK_STATUS='WAITING')`).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			if waiting {
				break
			}
			select {
			case early := <-done:
				t.Fatalf("did not wait for template: %+v", early)
			default:
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		r := <-done
		if r.err != nil || r.liked == insert || r.n != int64(201-n) {
			t.Fatalf("insert=%t: %+v", insert, r)
		}
		if insert {
			// Restore the liked state so the next owner can withdraw it.
			if on, n, err := templates.ToggleLike(ctx, likes, 1, 100); err != nil || !on || n != 101 {
				t.Fatal(on, n, err)
			}
		}
	}
}

// Keep standalone updates independent. A failure on one key must not roll
// back the other seven commits, nor may a retry decrement them twice.
func TestTemplateStandaloneCounterWaveMySQL(t *testing.T) {
	db, _, templates := reactionPageFixture(t)
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, `CREATE TRIGGER reject_one BEFORE UPDATE ON templates FOR EACH ROW
		BEGIN IF OLD.id=103 THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='blocked counter'; END IF; END`); err != nil {
		t.Fatal(err)
	}
	const workers = 8
	db.SetMaxOpenConns(workers)
	db.SetMaxIdleConns(workers)
	start, ready := make(chan struct{}), make(chan struct{}, workers)
	type result struct {
		id  int64
		err error
	}
	done := make(chan result, workers)
	for i := range workers {
		go func(id int64) { ready <- struct{}{}; <-start; done <- result{id, templates.DecrementLikeCount(id)} }(int64(100 + i))
	}
	for range workers {
		<-ready
	}
	close(start)
	for range workers {
		r := <-done
		if (r.err != nil) != (r.id == 103) {
			t.Errorf("id=%d error=%v", r.id, r.err)
		}
	}
	var bad int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM templates WHERE like_count <> id-IF(id BETWEEN 100 AND 107 AND id<>103,1,0)").Scan(&bad); err != nil || bad != 0 {
		t.Fatal(bad, err)
	}
}
