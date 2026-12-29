package route

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"service/model"
)

func withSquareSnapshots(t *testing.T, tm *model.TemplateModel) *miniredis.Miniredis {
	t.Helper()
	server := miniredis.RunT(t)
	tm.SquareSnapshots = redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { tm.SquareSnapshots.Close() })
	return server
}

func TestSquareExactPastFiveHundredMySQL(t *testing.T) {
	for _, base := range []string{"?", "/search?keyword=never-public&"} {
		t.Run(base, func(t *testing.T) {
			db, r, tm := templatePageFixture(t)
			cache := withSquareSnapshots(t, tm)
			if base != "?" {
				squareSelectionDDL(t, db, "up")
			}
			for _, q := range []string{
				"UPDATE templates SET download_count=1,like_count=1,created_at='2026-01-01'",
				"UPDATE templates SET sub_tab='villa',third_tab='garden' WHERE id IN (1,2,3,501,502)",
				"UPDATE templates SET sub_tab='Villa' WHERE id=4",
				"UPDATE templates SET sub_tab=NULL,third_tab=NULL WHERE id=6",
				"UPDATE templates SET main_tab=' home ',sub_tab=' villa　',third_tab=CONCAT(CHAR(9),'garden') WHERE id=2",
				"INSERT INTO templates(name,category,main_tab,sub_tab,third_tab,description,thumbnail,preview_url,images,status,publish_scope,creator,download_count,like_count,created_at) SELECT name,category,main_tab,'other','garden',description,thumbnail,preview_url,images,status,publish_scope,creator,5000,5000,created_at FROM templates WHERE id BETWEEN 10 AND 21",
			} {
				if _, err := db.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			path := base + "square_exact=1&main_tab=home&sub_tab=villa&third_tab=garden&page_size=2"
			read := func(query string, want []int, total int) string {
				t.Helper()
				raw := templatePageRequest(t, r, query)
				var reply struct {
					Data struct {
						Snapshot string `json:"snapshot_id"`
						Total    int
						List     []struct {
							ID          int
							Description string
							Price       int
							Images      string
						}
					}
				}
				if err := json.Unmarshal(raw, &reply); err != nil {
					t.Fatal(err)
				}
				d := reply.Data
				if bytes.Contains(raw, []byte("never-public")) || d.Total != total || len(d.List) != len(want) || d.Snapshot == "" {
					t.Fatalf("total=%d entries=%d snapshot=%s or leaked prompt", d.Total, len(d.List), d.Snapshot)
				}
				for i, id := range want {
					row := d.List[i]
					if row.ID != id || row.Description != "说明" || id == 2 && (row.Price != 88 || row.Images != "[]") {
						t.Fatalf("unexpected row %v", row)
					}
				}
				return d.Snapshot
			}
			snap := read(path, []int{3, 2}, 3)
			if _, err := db.Exec("INSERT INTO templates(name,category,main_tab,sub_tab,third_tab,description,thumbnail,preview_url,images,status,publish_scope,creator,download_count,like_count) SELECT name,category,main_tab,sub_tab,third_tab,description,thumbnail,preview_url,images,status,publish_scope,creator,6000,6000 FROM templates WHERE id=1"); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("UPDATE templates SET like_count=7000,download_count=7000 WHERE id=1"); err != nil {
				t.Fatal(err)
			}
			if read(path+"&page=2&snapshot_id="+snap, []int{1}, 3) != snap {
				t.Fatal("lost pagination snapshot")
			}
			read(path+"&page=3&snapshot_id="+snap, nil, 3)
			if _, err := db.Exec("UPDATE templates SET status='draft' WHERE id=3"); err != nil {
				t.Fatal(err)
			}
			read(path+"&page=2&snapshot_id="+snap, []int{1}, 2)
			if _, err := db.Exec("UPDATE templates SET status='published' WHERE id=3"); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("UPDATE templates SET publish_scope='homepage_only' WHERE id=1"); err != nil {
				t.Fatal(err)
			}
			read(path+"&page=2&snapshot_id="+snap, nil, 2)
			if refs, err := tm.SearchPublished(t.Context(), "never-public", 8); err != nil || len(refs) != 0 {
				t.Fatal("assistant matched legacy private prompt")
			}
			expectExpired := func(query string) {
				t.Helper()
				w := httptest.NewRecorder()
				r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/miniprogram/templates"+query, nil))
				if w.Code != 409 || bytes.Contains(w.Body.Bytes(), []byte("never-public")) {
					t.Fatalf("invalid snapshot reused: %d", w.Code)
				}
			}
			expectExpired("?square_exact=1&main_tab=other&page=2&page_size=2&snapshot_id=" + snap)
			cache.FastForward(time.Hour)
			expectExpired(path + "&page=2&snapshot_id=" + snap)
			for _, bad := range []string{"-1", "01", "1.0", "1x", "99999999999999999999999"} {
				w := httptest.NewRecorder()
				r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/miniprogram/templates"+path+"&snapshot_id="+bad, nil))
				if w.Code != 400 {
					t.Errorf("invalid snapshot %q returned %d", bad, w.Code)
				}
			}
		})
	}
}

func TestSquareCreatorReadsMySQL(t *testing.T) {
	db, r, _ := templatePageFixture(t)
	for _, size := range []int{8, 12, 20, 100, 500} {
		start := templatePageSelects(t, db)
		checkTemplatePage(t, templatePageRequest(t, r, "?page_size="+strconv.Itoa(size)), size, 1)
		if reads := templatePageSelects(t, db) - start; reads > 4 {
			t.Errorf("%d rows used %d reads", size, reads)
		}
	}
}

func TestSquareExactSnapshotMySQL(t *testing.T) {
	db, r, tm := templatePageFixture(t)
	cache := withSquareSnapshots(t, tm)
	var previous int
	for _, query := range []string{"%25&page_size=2", "%25%25&page_size=3", "villa&page_size=12"} {
		templatePageRequest(t, r, "/search?square_exact=1&main_tab=home&keyword="+query)
		large := 0
		for _, key := range cache.Keys() {
			if value, err := cache.Get(key); err == nil && len(value) > 1000 {
				large++
			}
		}
		if previous != 0 && large != previous {
			t.Error("identical rankings stored repeatedly")
		}
		previous = large
	}
	if previous != 1 {
		t.Errorf("expected one shared ranking, got %d", previous)
	}
	before := templatePageSelects(t, db)
	expired := httptest.NewRecorder()
	r.ServeHTTP(expired, httptest.NewRequest("GET", "/api/v1/miniprogram/templates?square_exact=1&main_tab=home&page_size=4&page=2&snapshot_id=123", nil))
	if expired.Code != 409 || templatePageSelects(t, db) != before {
		t.Error("unrecognized snapshot performed a database scan")
	}
	before = templatePageSelects(t, db)
	cache.Set("square:{ranks}:window", "67108864")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/miniprogram/templates?square_exact=1&main_tab=home&page_size=4", nil))
	if w.Code != 503 {
		t.Errorf("rank creation above memory budget got %d", w.Code)
	}
	if templatePageSelects(t, db) != before {
		t.Error("new rank scanned database after budget exhaustion")
	}
	templatePageRequest(t, r, "/search?square_exact=1&main_tab=home&keyword=villa&page_size=12")
}

func TestSquareExactConcurrentReadersMySQL(t *testing.T) {
	db, _, tm := templatePageFixture(t)
	withSquareSnapshots(t, tm)
	ctx := t.Context()
	const clients = 8
	start := make(chan struct{})
	got := make(chan int64, clients)
	for i := 0; i < clients; i++ {
		go func() {
			<-start
			page, err := tm.SquarePage(ctx, model.SquareSelection{Main: "home"}, 12, 0)
			if err != nil || len(page.Items) != 12 || page.Items[0].ID != 500 || page.Total != 500 || !page.HasMore {
				got <- 0
				return
			}
			got <- page.Snapshot
		}()
	}
	close(start)
	var token int64
	for i := 0; i < clients; i++ {
		n := <-got
		if n == 0 || i > 0 && token != n {
			t.Error("inconsistent public ranking")
		}
		token = n
	}
	if _, err := db.Exec("UPDATE templates SET like_count=99000 WHERE id=10"); err != nil {
		t.Fatal(err)
	}
	fresh, err := tm.SquarePage(ctx, model.SquareSelection{Main: "home"}, 12, 0)
	if err != nil || len(fresh.Items) != 12 || fresh.Items[0].ID != 10 || fresh.Snapshot == token {
		t.Fatal("fresh search reused stale likes", err)
	}
}

func TestSquareExactScanBudgetMySQL(t *testing.T) {
	db, r, tm := templatePageFixture(t)
	cache := withSquareSnapshots(t, tm)
	const prefix = "/api/v1/miniprogram/templates/search?square_exact=1&main_tab=home&page_size=12&keyword="
	lookup := func(n, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", prefix+strings.Repeat("%25", n), nil))
		if w.Code != want {
			t.Errorf("search %d returned %d, want %d", n, w.Code, want)
		}
	}
	for n := 1; n <= 4; n++ {
		lookup(n, 200)
	}
	// Sharing a ranking saves bytes. It must not remove the cost of a fresh search.
	cache.Set("square:{ranks}:window", "67108864")
	cache.Set("square:{ranks}:scans", "1196")
	cache.SetTTL("square:{ranks}:scans", time.Minute)
	for n := 1; n <= 4; n++ {
		lookup(n, 200)
	}
	before := templatePageSelects(t, db)
	for n := 1; n <= 4; n++ {
		lookup(n, 503)
	}
	if templatePageSelects(t, db) != before {
		t.Error("read database with exhausted scan allowance")
	}
	cache.FastForward(time.Minute)
	lookup(1, 200)
	if ttl := cache.TTL("square:{ranks}:scans"); ttl <= 0 || ttl > time.Minute {
		t.Error("missing scan expiry", ttl)
	}
}

func TestSquareExactBoundedQueueMySQL(t *testing.T) {
	db, _, tm := templatePageFixture(t)
	withSquareSnapshots(t, tm)
	ctx, cancel := context.WithCancel(t.Context())
	held, err := db.Conn(ctx)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	defer func() { cancel(); held.Close(); wg.Wait() }()
	before := db.Stats().WaitCount
	for n := 1; n <= 4; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = tm.SquarePage(ctx, model.SquareSelection{Main: "home", Keyword: strings.Repeat("%", n)}, 12, 0)
		}()
	}
	deadline := time.Now().Add(5 * time.Second)
	for db.Stats().WaitCount-before < 4 {
		if time.Now().After(deadline) {
			t.Fatal("four scans did not reach the connection pool")
		}
		time.Sleep(time.Millisecond)
	}
	probe, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	_, err = tm.SquarePage(probe, model.SquareSelection{Main: "home", Keyword: "villa"}, 12, 0)
	if !errors.Is(err, model.ErrSquareRankCapacity) {
		t.Fatalf("fifth scan must fail fast, got %v", err)
	}
	if db.Stats().WaitCount-before != 4 {
		t.Error("fifth scan reached the database")
	}
}

func TestSquareExactNextPageBudgetMySQL(t *testing.T) {
	db, _, tm := templatePageFixture(t)
	cache := withSquareSnapshots(t, tm)
	f := model.SquareSelection{Main: "home"}
	first, err := tm.SquarePage(t.Context(), f, 12, 0)
	if err != nil || !first.HasMore {
		t.Fatal("expected a ranking", err)
	}
	f.Snapshot = first.Snapshot
	cache.Set("square:{ranks}:scans", "1200")
	next, err := tm.SquarePage(t.Context(), f, 12, 12)
	if err != nil || next.Snapshot != first.Snapshot || len(next.Items) != 12 || next.Items[0].ID != 488 {
		t.Fatal("first-page traffic displaced existing reader", err)
	}
	cache.Set("square:{ranks}:continuations", "1200")
	before := templatePageSelects(t, db)
	_, err = tm.SquarePage(t.Context(), f, 12, 24)
	if !errors.Is(err, model.ErrSquareRankCapacity) || templatePageSelects(t, db) != before {
		t.Fatal("missing next-page scan limit", err)
	}
}
