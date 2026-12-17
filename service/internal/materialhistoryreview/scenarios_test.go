package materialhistoryreview

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReview(t *testing.T) {
	db := reviewDB(t)
	makeCase := func(c int) (*store, scope) {
		u := scope{91, 7, c}
		run(t, db, "INSERT INTO review_context(conversation,org,owner,legacy_ok) VALUES(?,?,?,1)", c, u.Org, u.Owner)
		run(t, db, "INSERT INTO review_source(conversation,revision) VALUES(?,1),(?,2)", c, c)
		return &store{db: db, dir: t.TempDir(), key: randomID()}, u
	}
	t.Run("ExplicitOnlyLegacyGateAndRollback", func(t *testing.T) {
		s, u := makeCase(1)
		q := request(u, "user-click", 0, "一层")
		q.Confirmed = false
		_, err := s.prepare(q)
		if err == nil {
			t.Fatal("unconfirmed save")
		}
		q.Confirmed = true
		run(t, db, "UPDATE review_context SET legacy_ok=0 WHERE conversation=1")
		if _, err = s.prepare(q); err == nil {
			t.Fatal("unknown old versions")
		}
		for _, table := range []string{"review_request", "review_version", "review_attempt"} {
			var n int
			must(t, db.QueryRow("SELECT COUNT(*) FROM "+table+" WHERE conversation=1").Scan(&n))
			if n != 0 {
				t.Fatal(table, n)
			}
		}
		run(t, db, "UPDATE review_context SET legacy_ok=1 WHERE conversation=1")
		a := stage(t, s, q)
		if _, err = s.finish(a, true); !errors.Is(err, rollbackTest) {
			t.Fatal(err)
		}
		if n := s.tip(t, u); n != 0 {
			t.Fatalf("rolled back pointer=%d", n)
		}
		if _, err = s.read(u, 1); err == nil {
			t.Fatal("rolled back version visible")
		}
		if err = s.collect(a.id, false); !errors.Is(err, busy) {
			t.Fatal("fresh attempt collected", err)
		}
		expire(t, s, a)
		must(t, s.collect(a.id, false))
		assertFile(t, s, a, false)
		if n := save(t, s, q); n != 1 {
			t.Fatal(n)
		}
	})
	t.Run("CommittedReplayAndMismatchedRequest", func(t *testing.T) {
		s, u := makeCase(2)
		q := request(u, "id", 0, "会客厅")
		if save(t, s, q) != 1 {
			t.Fatal("failed publish")
		}
		before, err := s.read(u, 1)
		must(t, err)
		if save(t, s, q) != 1 {
			t.Fatal("lost response changed version")
		}
		if save(t, s, request(u, "alias", 0, "会客厅")) != 1 {
			t.Fatal("missed same parent duplicate")
		}
		q.Title = "别的房间"
		if _, err = s.prepare(q); !errors.Is(err, conflict) {
			t.Fatal(err)
		}
		q.Parent = 1
		if _, err = s.prepare(q); !errors.Is(err, conflict) {
			t.Fatal(err)
		}
		q.ID = "revision"
		q.Revision = 2
		if save(t, s, q) != 2 {
			t.Fatal("revision")
		}
		if save(t, s, request(u, "id", 0, "会客厅")) != 1 {
			t.Fatal("retry silently returned latest")
		}
		after, err := s.read(u, 1)
		must(t, err)
		if !bytes.Equal(before, after) {
			t.Fatal("frozen bytes changed")
		}
		if _, err = s.prepare(request(u, "stale", 0, "别的房间")); !errors.Is(err, conflict) {
			t.Fatal("stale parent accepted")
		}
	})
	t.Run("ConcurrentCAS", func(t *testing.T) {
		for i, mode := range []string{"same-request", "same-content", "different-content"} {
			t.Run(mode, func(t *testing.T) {
				s, u := makeCase(i + 3)
				var reserved, done sync.WaitGroup
				const n = 8
				reserved.Add(n)
				done.Add(n)
				type result struct {
					a   attempt
					n   int
					err error
				}
				res := make(chan result, n)
				for j := 0; j < n; j++ {
					go func(j int) {
						defer done.Done()
						id, title := fmt.Sprint(j), "room"
						if i == 0 {
							id = "same"
						}
						if i == 2 {
							title += id
						}
						a, err := s.prepare(request(u, id, 0, title))
						if err == nil {
							err = s.stage(a)
						}
						reserved.Done()
						reserved.Wait()
						version := 0
						if err == nil {
							version, err = s.finish(a, false)
						}
						res <- result{a, version, err}
					}(j)
				}
				done.Wait()
				close(res)
				success := 0
				for r := range res {
					if r.err == nil {
						if r.n != 1 {
							t.Fatal("wrong winner", r.n)
						}
						success++
					} else if !(errors.Is(r.err, conflict) && i == 2 || errors.Is(r.err, busy) && i == 0) {
						t.Fatal(mode, r.err)
					}
					if r.a.id != nil {
						expire(t, s, r.a)
						if e := s.collect(r.a.id, false); e != nil && !errors.Is(e, busy) {
							t.Fatal(e)
						}
					}
				}
				want := 1
				if i == 1 {
					want = n
				}
				if s.tip(t, u) != 1 || success != want {
					t.Fatal(success, want)
				}
				if _, err := s.read(u, 1); err != nil {
					t.Fatal(err)
				}
				if countFiles(t, s) != 1 {
					t.Fatal("orphaned or lost live file")
				}
				t.Logf("%d concurrent attempts: %d successes, one version, one file", n, success)
			})
		}
	})
	t.Run("OrphanLateUploadAndRecovery", func(t *testing.T) {
		s, u := makeCase(6)
		q := request(u, "id", 0, "客厅")
		a, err := s.prepare(q)
		must(t, err)
		expire(t, s, a)
		must(t, s.collect(a.id, false))
		// The old, fenced uploader completes after cleanup; it cannot publish.
		if err = s.stage(a); err == nil {
			t.Fatal("lease resurrection")
		}
		assertFile(t, s, a, true)
		if n := save(t, s, q); n != 1 {
			t.Fatal("retry")
		}
		expire(t, s, a)
		if err = s.collect(a.id, true); !errors.Is(err, deleteTest) {
			t.Fatal(err)
		}
		assertFile(t, s, a, true)
		expire(t, s, a)
		must(t, s.collect(a.id, false))
		assertFile(t, s, a, false)
		expire(t, s, a)
		must(t, s.collect(a.id, false))
		if _, err = s.read(u, 1); err != nil {
			t.Fatal("old attempt damaged retry", err)
		}
	})
	t.Run("PermissionChangesAndReadOnlyHistory", func(t *testing.T) {
		s, u := makeCase(7)
		q := request(u, "first", 0, "plan")
		if save(t, s, q) != 1 {
			t.Fatal("initial")
		}
		for _, other := range []scope{{92, 7, 7}, {91, 9, 7}, {91, 7, 8}} {
			if _, e := s.read(other, 1); e == nil {
				t.Fatal("foreign read")
			}
			if _, _, e := s.list(other, ""); e == nil {
				t.Fatal("foreign list")
			}
			if _, e := s.prepare(request(other, "second", 1, "new")); e == nil {
				t.Fatal("foreign claim")
			}
		}
		pending := stage(t, s, request(u, "second", 1, "next"))
		run(t, db, "UPDATE review_context SET active=0 WHERE conversation=7")
		if _, e := s.finish(pending, false); e == nil {
			t.Fatal("revoked during render")
		}
		if _, e := s.read(u, 1); e == nil {
			t.Fatal("disabled owner")
		}
		run(t, db, "UPDATE review_context SET active=1,original_run='failed',state='archive',can_save=0 WHERE conversation=7")
		if _, e := s.read(u, 1); e != nil {
			t.Fatal("original task failed but prior document should remain", e)
		}
		if _, e := s.prepare(request(u, "third", 1, "new")); e == nil {
			t.Fatal("archive write")
		}
		run(t, db, "UPDATE review_source SET readable=0 WHERE conversation=7")
		if _, e := s.read(u, 1); e == nil {
			t.Fatal("source revoked")
		}
		if rows, _, e := s.list(u, ""); e != nil || len(rows) != 0 {
			t.Fatal(rows, e)
		}
		run(t, db, "UPDATE review_context SET state='deleted' WHERE conversation=7")
		run(t, db, "UPDATE review_source SET readable=1 WHERE conversation=7")
		if _, e := s.read(u, 1); e == nil {
			t.Fatal("deleted")
		}
	})
	t.Run("SixEntrySignedCursor", func(t *testing.T) {
		s, u := makeCase(8)
		for n := 1; n <= 13; n++ {
			if save(t, s, request(u, fmt.Sprint(n), n-1, fmt.Sprint(n))) != n {
				t.Fatal(n)
			}
			if n == 1 || n == 6 || n == 7 {
				rows, next, e := s.list(u, "")
				must(t, e)
				if len(rows) != min(n, 6) || (next == "") != (n <= 6) {
					t.Fatal(n, rows, next)
				}
			}
		}
		rows, next, e := s.list(u, "")
		must(t, e)
		if fmt.Sprint(rows) != "[13 12 11 10 9 8]" {
			t.Fatal(rows)
		}
		if _, _, e = s.list(u, next+"X"); e == nil {
			t.Fatal("tamper")
		}
		_, foreign := makeCase(9)
		if _, _, e = s.list(foreign, next); e == nil {
			t.Fatal("foreign cursor")
		}
		if _, _, e = s.list(u, s.cursor(u, 13, 8, time.Now().Unix()-1)); e == nil {
			t.Fatal("expired cursor")
		}
		save(t, s, request(u, "14", 13, "14"))
		page, next, e := s.list(u, next)
		must(t, e)
		if fmt.Sprint(page) != "[7 6 5 4 3 2]" {
			t.Fatal(page)
		}
		last, next, e := s.list(u, next)
		must(t, e)
		if fmt.Sprint(last) != "[1]" || next != "" {
			t.Fatal(last)
		}
		data, e := s.read(u, 7)
		must(t, e)
		if !strings.Contains(string(data), "fixture-7:") {
			t.Fatal("wrong version")
		}
		t.Logf("snapshot %v → %v → %v; concurrent V14 excluded", rows, page, last)
	})
	t.Run("WithdrawAndRetryDeletion", func(t *testing.T) {
		s, u := makeCase(10)
		q := request(u, "v1", 0, "plan")
		a := stage(t, s, q)
		n, e := s.finish(a, false)
		must(t, e)
		if n != 1 {
			t.Fatal(n)
		}
		if e := s.collect(a.id, false); !errors.Is(e, busy) {
			t.Fatal("live object claimed", e)
		}
		if e := s.withdraw(scope{92, u.Owner, u.Conversation}, 1); e == nil {
			t.Fatal("foreign deletion")
		}
		must(t, s.withdraw(u, 1))
		if _, e = s.read(u, 1); e == nil {
			t.Fatal("retracted version still readable")
		}
		if _, e = s.prepare(q); e == nil {
			t.Fatal("replayed revoked version")
		}
		if e = s.collect(a.id, true); !errors.Is(e, deleteTest) {
			t.Fatal(e)
		}
		assertFile(t, s, a, true)
		expire(t, s, a)
		must(t, s.collect(a.id, false))
		assertFile(t, s, a, false)
		var scrubbed bool
		must(t, db.QueryRow("SELECT snapshot IS NULL FROM review_version WHERE conversation=10 AND version_no=1").Scan(&scrubbed))
		if !scrubbed {
			t.Fatal("snapshot retained after deletion")
		}
		if save(t, s, request(u, "v2", 1, "replacement")) != 2 {
			t.Fatal("deleted version number reused")
		}
	})
}
func stage(t *testing.T, s *store, q input) attempt {
	t.Helper()
	a, e := s.prepare(q)
	must(t, e)
	must(t, s.stage(a))
	return a
}
func save(t *testing.T, s *store, q input) int {
	t.Helper()
	a, e := s.prepare(q)
	must(t, e)
	if a.existing != 0 {
		return a.existing
	}
	must(t, s.stage(a))
	n, e := s.finish(a, false)
	must(t, e)
	return n
}
func expire(t *testing.T, s *store, a attempt) {
	t.Helper()
	run(t, s.db, "UPDATE review_attempt SET due=NOW(6)-INTERVAL 1 SECOND WHERE attempt=? AND state<>'committed'", a.id)
}
func (s *store) tip(t *testing.T, u scope) int {
	t.Helper()
	var n int
	must(t, s.db.QueryRow("SELECT tip FROM review_context WHERE conversation=?", u.Conversation).Scan(&n))
	return n
}
