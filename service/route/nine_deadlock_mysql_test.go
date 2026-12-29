package route

import (
	"errors"
	"fmt"
	"testing"

	"github.com/go-sql-driver/mysql"
	"service/model"
)

// Deterministic fault at the counter write, after the relationship and
// (for favorites) its receipt have already been inserted. SIGNAL by itself
// only fails one statement. An explicit rollback is required for this to pass.
func TestNineReactionDeadlockMySQL(t *testing.T) {
	db, _, templates := reactionPageFixture(t)
	likes := model.NewTemplateLikeModel(db)
	favorites := model.NewUserFavoriteModel(db)
	for _, init := range []func() error{likes.InitTable, favorites.InitTable} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	fail := func(number int, state string, times int) {
		t.Helper()
		exec("DROP TRIGGER IF EXISTS nine_deadlock")
		exec("SET @nine_calls=0")
		exec(fmt.Sprintf(`CREATE TRIGGER nine_deadlock BEFORE UPDATE ON templates FOR EACH ROW
   BEGIN SET @nine_calls=@nine_calls+1;
    IF @nine_calls<=%d THEN SIGNAL SQLSTATE '%s' SET MYSQL_ERRNO=%d, MESSAGE_TEXT='test reaction write'; END IF;
   END`, times, state, number))
	}
	check := func(n, relation, saved int) {
		t.Helper()
		var a, b, c, bad int
		if err := db.QueryRowContext(ctx, `SELECT @nine_calls,(SELECT COUNT(*) FROM template_likes),
   (SELECT COUNT(*) FROM user_favorites),(SELECT COUNT(*) FROM templates WHERE like_count<>id+IF(id=100,?,0) OR download_count<>id)`, relation).Scan(&a, &b, &c, &bad); err != nil || a != n || b != relation || c != saved || bad != 0 {
			t.Fatalf("calls=%d likes=%d favorites=%d wrong=%d err=%v", a, b, c, bad, err)
		}
	}
	fail(1213, "40001", 1)
	active, count, err := templates.ToggleLike(ctx, likes, 1, 100)
	if err != nil || !active || count != 101 {
		t.Fatalf("lost toggle %v %d %v", active, count, err)
	}
	check(2, 1, 0)
	fail(1213, "40001", 2)
	active, count, err = templates.ToggleLike(ctx, likes, 1, 100)
	if err != nil || active || count != 100 {
		t.Fatalf("lost removal %v %d %v", active, count, err)
	}
	check(3, 0, 0)
	fail(1213, "40001", 1)
	receipt, err := templates.SetTemplateFavorite(ctx, likes, favorites, 1, 100, true)
	if err != nil || receipt == nil || receipt.ID <= 0 {
		t.Fatalf("missing committed receipt %v", err)
	}
	var id int64
	if err = db.QueryRow("SELECT id FROM user_favorites WHERE user_id=1 AND target_type='template' AND target_id=100").Scan(&id); err != nil || id != receipt.ID {
		t.Fatal("stale receipt", id, err)
	}
	check(2, 1, 1)
	for _, tc := range []struct {
		number int
		state  string
		want   int
	}{{1205, "HY000", 1}, {1062, "23000", 1}, {1213, "45000", 1}, {1213, "40001", 8}} {
		fail(tc.number, tc.state, 100)
		got, err := templates.SetTemplateFavorite(ctx, likes, favorites, 1, 100, false)
		var dbErr *mysql.MySQLError
		if got != nil || !errors.As(err, &dbErr) || int(dbErr.Number) != tc.number || string(dbErr.SQLState[:]) != tc.state {
			t.Fatalf("should surface %d/%s, got %v", tc.number, tc.state, err)
		}
		check(tc.want, 1, 1)
	}
	fail(1213, "40001", 1)
	if _, err := templates.SetTemplateFavorite(ctx, likes, favorites, 1, 100, false); err != nil {
		t.Fatal(err)
	}
	check(2, 0, 0)
}
