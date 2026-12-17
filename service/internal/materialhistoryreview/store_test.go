// Test-only implementation; an explicit scope and one immutable source revision
// stand in for the future authenticated scope adapter and ordered manifest.
package materialhistoryreview

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var (
	busy         = errors.New("pending or protected")
	conflict     = errors.New("refresh selection")
	denied       = errors.New("not available")
	rollbackTest = errors.New("rollback injected")
	deleteTest   = errors.New("removal interrupted")
)

type store struct {
	db  *sql.DB
	dir string
	key []byte
}
type scope struct{ Org, Owner, Conversation int }
type input struct {
	scope
	ID               string
	Parent, Revision int
	Title            string
	Confirmed        bool
}
type attempt struct {
	q        input
	id       []byte
	existing int
}

func randomID() []byte {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}
func request(u scope, id string, parent int, title string) input {
	return input{u, id, parent, 1, title, true}
}
func snapshot(q input) []byte {
	b, _ := json.Marshal([]any{"synthetic-v1", q.Revision, q.Title})
	return b
}
func hash(b []byte) []byte  { h := sha256.Sum256(b); return h[:] }
func digest(q input) []byte { return hash(snapshot(q)) }
func (s *store) file(id []byte) string {
	if len(id) != 16 {
		panic("invalid internal key")
	}
	return filepath.Join(s.dir, hex.EncodeToString(id)+".pdf")
}
func assertFile(t *testing.T, s *store, a attempt, exists bool) {
	t.Helper()
	info, e := os.Stat(s.file(a.id))
	if exists {
		must(t, e)
		if info.Mode().Perm() != 0600 {
			t.Fatal("not private")
		}
	} else if !os.IsNotExist(e) {
		t.Fatal("unexpected object")
	}
}
func countFiles(t *testing.T, s *store) int {
	t.Helper()
	files, e := os.ReadDir(s.dir)
	must(t, e)
	return len(files)
}
func one(r sql.Result, e error) error {
	if e != nil {
		return e
	}
	n, e := r.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return conflict
	}
	return nil
}
func transaction(s *store, fn func(*sql.Tx) error) error {
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = fn(tx); e != nil {
		return e
	}
	return tx.Commit()
}

// All mutators must lock the owner-bound context before request or object rows.
// No object I/O occurs while holding this lock.
func lock(tx *sql.Tx, u scope, write bool) (int, error) {
	var tip int
	var state string
	var save, ok bool
	e := tx.QueryRow("SELECT tip,state,can_save,legacy_ok FROM review_context WHERE conversation=? AND org=? AND owner=? AND active=1 FOR UPDATE", u.Conversation, u.Org, u.Owner).Scan(&tip, &state, &save, &ok)
	if errors.Is(e, sql.ErrNoRows) || state == "deleted" || write && (!save || !ok || state != "open") {
		return 0, denied
	}
	return tip, e
}
func source(tx *sql.Tx, q input) error {
	var readable bool
	e := tx.QueryRow("SELECT readable FROM review_source WHERE conversation=? AND revision=? FOR UPDATE", q.Conversation, q.Revision).Scan(&readable)
	if e != nil || !readable {
		return denied
	}
	return nil
}
func (s *store) prepare(q input) (attempt, error) {
	a := attempt{q: q}
	if !q.Confirmed || q.ID == "" || len(q.ID) > 64 || q.Title == "" || len(q.Title) > 100 || q.Parent < 0 {
		return a, denied
	}
	e := transaction(s, func(tx *sql.Tx) error {
		tip, e := lock(tx, q.scope, true)
		if e != nil {
			return e
		}
		if e = source(tx, q); e != nil {
			return e
		}
		var parent int
		var old, previous []byte
		var version sql.NullInt64
		e = tx.QueryRow("SELECT parent,digest,current_attempt,completed_version FROM review_request WHERE conversation=? AND request_id=? FOR UPDATE", q.Conversation, q.ID).Scan(&parent, &old, &previous, &version)
		if e == nil {
			if parent != q.Parent || !bytes.Equal(old, digest(q)) {
				return conflict
			}
			if version.Valid {
				a.existing = int(version.Int64)
				return nil
			}
			var state string
			var valid bool
			if e = tx.QueryRow("SELECT state,COALESCE(due>NOW(6),0) FROM review_attempt WHERE conversation=? AND attempt=? FOR UPDATE", q.Conversation, previous).Scan(&state, &valid); e != nil {
				return e
			}
			if state == "committed" || valid && (state == "reserved" || state == "staged") {
				return busy
			}
			if _, e = tx.Exec("UPDATE review_attempt SET state='pending',due=NOW(6) WHERE attempt=? AND state IN ('reserved','staged')", previous); e != nil {
				return e
			}
		} else if errors.Is(e, sql.ErrNoRows) {
			if _, e = tx.Exec("INSERT INTO review_request(conversation,request_id,parent,digest) VALUES(?,?,?,?)", q.Conversation, q.ID, q.Parent, digest(q)); e != nil {
				return e
			}
		} else {
			return e
		}
		if tip > 0 && (tip == q.Parent || tip == q.Parent+1) {
			var match bool
			e = tx.QueryRow("SELECT digest=? AND revoked=0 FROM review_version WHERE conversation=? AND version_no=?", digest(q), q.Conversation, tip).Scan(&match)
			if e != nil {
				return e
			}
			if match {
				a.existing = tip
				return one(tx.Exec("UPDATE review_request SET completed_version=? WHERE conversation=? AND request_id=? AND completed_version IS NULL", tip, q.Conversation, q.ID))
			}
		}
		if q.Parent != tip {
			return conflict
		}
		a.id = randomID()
		if _, e = tx.Exec("INSERT INTO review_attempt(attempt,conversation,request_id,state,due) VALUES(?,?,?,'reserved',NOW(6)+INTERVAL 1 MINUTE)", a.id, q.Conversation, q.ID); e != nil {
			return e
		}
		return one(tx.Exec("UPDATE review_request SET current_attempt=? WHERE conversation=? AND request_id=? AND completed_version IS NULL", a.id, q.Conversation, q.ID))
	})
	if e == nil && a.existing > 0 {
		_, e = s.read(q.scope, a.existing)
	}
	return a, e
}

// Simulated private object. The PDF renderer itself is covered separately.
func (a attempt) data() []byte { return []byte(fmt.Sprintf("fixture-%s:%x", a.q.Title, a.id)) }
func (s *store) stage(a attempt) error {
	f, e := os.OpenFile(s.file(a.id), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	_, err := f.Write(a.data())
	e = f.Close()
	if err != nil {
		return err
	}
	if e != nil {
		return e
	}
	return one(s.db.Exec("UPDATE review_attempt SET state='staged' WHERE conversation=? AND attempt=? AND state='reserved' AND due>NOW(6)", a.q.Conversation, a.id))
}
func (s *store) finish(a attempt, inject bool) (int, error) {
	q := a.q
	data, e := s.object(a.id)
	if e != nil || !bytes.Equal(data, a.data()) {
		return 0, denied
	}
	var published int
	e = transaction(s, func(tx *sql.Tx) error {
		tip, e := lock(tx, q.scope, true)
		if e != nil {
			return e
		}
		if e = source(tx, q); e != nil {
			return e
		}
		var valid bool
		e = tx.QueryRow("SELECT r.current_attempt=a.attempt AND r.completed_version IS NULL AND r.digest=? AND r.parent=? AND a.state='staged' AND a.due>NOW(6) FROM review_request r JOIN review_attempt a USING(conversation,request_id) WHERE r.conversation=? AND r.request_id=? AND a.attempt=? FOR UPDATE", digest(q), q.Parent, q.Conversation, q.ID, a.id).Scan(&valid)
		if e != nil {
			return e
		}
		if !valid {
			return busy
		}
		if tip != q.Parent {
			if tip != q.Parent+1 {
				return conflict
			}
			var match bool
			e = tx.QueryRow("SELECT digest=? AND revoked=0 FROM review_version WHERE conversation=? AND version_no=?", digest(q), q.Conversation, tip).Scan(&match)
			if e != nil {
				return e
			}
			if !match {
				return conflict
			}
			published = tip
			e = one(tx.Exec("UPDATE review_attempt SET state='pending',due=NOW(6) WHERE attempt=? AND state='staged'", a.id))
			if e != nil {
				return e
			}
		} else {
			published = tip + 1
			_, e = tx.Exec("INSERT INTO review_version(conversation,version_no,document_no,revision,digest,snapshot,attempt,size_bytes,checksum) VALUES(?,?,?,?,?,?,?,?,?)", q.Conversation, published, randomID(), q.Revision, digest(q), string(snapshot(q)), a.id, len(data), hash(data))
			if e != nil {
				return e
			}
			e = one(tx.Exec("UPDATE review_context SET tip=? WHERE conversation=? AND tip=?", published, q.Conversation, tip))
			if e != nil {
				return e
			}
			e = one(tx.Exec("UPDATE review_attempt SET state='committed',due=NULL WHERE attempt=? AND state='staged' AND due>NOW(6)", a.id))
			if e != nil {
				return e
			}
		}
		e = one(tx.Exec("UPDATE review_request SET completed_version=? WHERE conversation=? AND request_id=? AND current_attempt=? AND completed_version IS NULL", published, q.Conversation, q.ID, a.id))
		if e != nil {
			return e
		}
		if inject {
			return rollbackTest
		}
		return nil
	})
	if e != nil {
		return 0, e
	}
	_, e = s.read(q.scope, published)
	return published, e
}
func (s *store) object(id []byte) ([]byte, error) {
	f, e := os.Open(s.file(id))
	if e != nil {
		return nil, denied
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 1025))
	if e != nil || len(b) > 1024 {
		return nil, denied
	}
	return b, nil
}

const visible = " FROM review_version v JOIN review_context c USING(conversation) JOIN review_source s USING(conversation,revision) WHERE c.conversation=? AND c.org=? AND c.owner=? AND c.active=1 AND c.state<>'deleted' AND v.revoked=0 AND s.readable=1"

func (s *store) read(u scope, n int) ([]byte, error) {
	meta := func() ([]byte, []byte, int, error) {
		var id, sum []byte
		var size int
		e := s.db.QueryRow("SELECT v.attempt,v.checksum,v.size_bytes"+visible+" AND version_no=?", u.Conversation, u.Org, u.Owner, n).Scan(&id, &sum, &size)
		return id, sum, size, e
	}
	id, sum, size, e := meta()
	if e != nil {
		return nil, denied
	}
	b, e := s.object(id)
	if e != nil || len(b) != size || !bytes.Equal(hash(b), sum) {
		return nil, denied
	}
	id2, sum2, size2, e := meta()
	if e != nil || !bytes.Equal(id, id2) || !bytes.Equal(sum, sum2) || size != size2 {
		return nil, denied
	}
	return b, nil
}
func (s *store) cursor(u scope, anchor, last int, expiry int64) string {
	payload := fmt.Sprintf("%d.%d.%d", anchor, last, expiry)
	mac := hmac.New(sha256.New, s.key)
	fmt.Fprintf(mac, "mh-v1:%d:%d:%d:%s", u.Org, u.Owner, u.Conversation, payload)
	return payload + "." + hex.EncodeToString(mac.Sum(nil))
}
func (s *store) list(u scope, cursor string) ([]int, string, error) {
	var anchor, last int
	var expiry int64
	tx, e := s.db.Begin()
	if e != nil {
		return nil, "", e
	}
	defer tx.Rollback()
	e = tx.QueryRow("SELECT tip FROM review_context WHERE conversation=? AND org=? AND owner=? AND active=1 AND state<>'deleted'", u.Conversation, u.Org, u.Owner).Scan(&anchor)
	if e != nil {
		return nil, "", denied
	}
	last = anchor + 1
	if cursor != "" {
		if len(cursor) > 150 || strings.Count(cursor, ".") != 3 {
			return nil, "", denied
		}
		_, e = fmt.Sscanf(cursor, "%d.%d.%d.", &anchor, &last, &expiry)
		if e != nil || last < 1 || last > anchor || expiry <= time.Now().Unix() || !hmac.Equal([]byte(cursor), []byte(s.cursor(u, anchor, last, expiry))) {
			return nil, "", denied
		}
	}
	rows, e := tx.Query("SELECT v.version_no"+visible+" AND v.version_no<=? AND v.version_no<? ORDER BY v.version_no DESC LIMIT 7", u.Conversation, u.Org, u.Owner, anchor, last)
	if e != nil {
		return nil, "", e
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var n int
		if e = rows.Scan(&n); e != nil {
			return nil, "", e
		}
		out = append(out, n)
	}
	if e = rows.Err(); e != nil {
		return nil, "", e
	}
	if len(out) == 7 {
		return out[:6], s.cursor(u, anchor, out[5], time.Now().Unix()+300), nil
	}
	return out, "", nil
}
func (s *store) withdraw(u scope, n int) error {
	return transaction(s, func(tx *sql.Tx) error {
		if _, e := lock(tx, u, true); e != nil {
			return e
		}
		var id []byte
		e := tx.QueryRow("SELECT attempt FROM review_version WHERE conversation=? AND version_no=? AND revoked=0 FOR UPDATE", u.Conversation, n).Scan(&id)
		if e != nil {
			return e
		}
		if e = one(tx.Exec("UPDATE review_version SET revoked=1 WHERE attempt=? AND revoked=0", id)); e != nil {
			return e
		}
		return one(tx.Exec("UPDATE review_attempt SET state='pending',due=NOW(6) WHERE attempt=? AND state='committed'", id))
	})
}

// Synthetic worker receives an attempt from the due index. An expired request
// may allocate a NEW key but can never resurrect a claimed attempt.
func (s *store) collect(id []byte, fail bool) error {
	var c int
	if e := s.db.QueryRow("SELECT conversation FROM review_attempt WHERE attempt=?", id).Scan(&c); e != nil {
		return e
	}
	claim := randomID()
	e := transaction(s, func(tx *sql.Tx) error {
		var n int
		if e := tx.QueryRow("SELECT conversation FROM review_context WHERE conversation=? FOR UPDATE", c).Scan(&n); e != nil {
			return e
		}
		var due bool
		if e := tx.QueryRow("SELECT state<>'committed' AND COALESCE(due<=NOW(6),0) FROM review_attempt WHERE attempt=? AND conversation=? FOR UPDATE", id, c).Scan(&due); e != nil {
			return e
		}
		if !due {
			return busy
		}
		if e := tx.QueryRow("SELECT COUNT(*) FROM review_version WHERE attempt=? AND revoked=0", id).Scan(&n); e != nil {
			return e
		}
		if n != 0 {
			return busy
		}
		return one(tx.Exec("UPDATE review_attempt SET state='cleaning',gc_claim=?,tries=tries+1,due=NOW(6)+INTERVAL 30 SECOND WHERE attempt=? AND state<>'committed' AND due<=NOW(6)", claim, id))
	})
	if e != nil {
		return e
	}
	var del error
	if fail {
		del = deleteTest
	} else {
		del = os.Remove(s.file(id))
		if os.IsNotExist(del) {
			del = nil
		}
	}
	e = transaction(s, func(tx *sql.Tx) error {
		if del != nil {
			return one(tx.Exec("UPDATE review_attempt SET state='pending',gc_claim=NULL,due=NOW(6)+INTERVAL 10 SECOND WHERE attempt=? AND state='cleaning' AND gc_claim=?", id, claim))
		}
		// A tombstone is eligible for a later pass to catch in-flight orphan writes.
		e := one(tx.Exec("UPDATE review_attempt SET state='tombstone',gc_claim=NULL,due=NOW(6)+INTERVAL 1 HOUR WHERE attempt=? AND state='cleaning' AND gc_claim=?", id, claim))
		if e != nil {
			return e
		}
		_, e = tx.Exec("UPDATE review_version SET snapshot=NULL WHERE attempt=? AND revoked=1", id)
		return e
	})
	if e != nil {
		return e
	}
	return del
}
