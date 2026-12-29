package tracking

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

func TestRecentTemplateViewsWithMySQL(t *testing.T) {
	dsn := os.Getenv("JDLG_TEMPLATE_VIEWS_MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("no isolated MySQL fixture configured")
	}
	config, err := mysql.ParseDSN(dsn)
	if err != nil || config.Net != "tcp" || config.DBName == "" {
		t.Fatal("MySQL fixture requires a local TCP DSN and explicit schema")
	}
	host, _, err := net.SplitHostPort(config.Addr)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("MySQL fixture only supports a loopback address")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal("could not open MySQL fixture")
	}
	db.SetMaxOpenConns(1) // All tests use the same session-private temporary table.
	defer db.Close()
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `CREATE TEMPORARY TABLE tracking_records (
		tenant_id VARCHAR(64) NOT NULL, kind VARCHAR(24) NOT NULL, record_id VARCHAR(128) NOT NULL,
		content_id VARCHAR(128) NOT NULL, occurred_at DATETIME(6) NOT NULL, payload JSON NOT NULL,
		PRIMARY KEY (tenant_id, kind, record_id),
		INDEX tracking_content_time (tenant_id, content_id, occurred_at)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`); err != nil {
		t.Fatal(err)
	}
	tenant := "local-consent-fixture"
	defaultTemplate := int64(42)
	at := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	boundary := at.AddDate(0, 0, -30)
	fixtures := []struct {
		tenant, kind, route, eventType, view string
		template                             int64
		at                                   time.Time
	}{
		{tenant, "event", templateTrackingRoute, "page_view", "view-a", 42, at.Add(-time.Minute)},
		{tenant, "event", templateTrackingRoute, "page_view", "view-a", 42, at.Add(-time.Second)},
		{tenant, "event", templateTrackingRoute, "page_view", "view-A", 42, at.Add(-time.Minute)},
		{tenant, "event", templateTrackingRoute, "page_view", "view-boundary", 42, boundary},
		{tenant, "event", templateTrackingRoute, "page_view", "view-too-old", 42, boundary.Add(-time.Microsecond)},
		{tenant, "event", templateTrackingRoute, "page_view", "view-future", 42, at},
		{"other-tenant", "event", templateTrackingRoute, "page_view", "view-other-tenant", 42, at.Add(-time.Minute)},
		{tenant, "event", templateTrackingRoute, "page_view", "view-other-template", 43, at.Add(-time.Minute)},
		{tenant, "event", "pages/another/another", "page_view", "view-other-route", 42, at.Add(-time.Minute)},
		{tenant, "event", templateTrackingRoute, "visible_segment", "view-not-a-page", 42, at.Add(-time.Minute)},
		{tenant, "daily_summary", templateTrackingRoute, "page_view", "view-summary", 42, at.Add(-time.Minute)},
		{tenant, "event", templateTrackingRoute, "page_view", "", 42, at.Add(-time.Minute)},
	}
	for index, row := range fixtures {
		payload, _ := json.Marshal(Event{Type: row.eventType, Route: row.route, View: row.view})
		_, err := db.ExecContext(ctx, "INSERT INTO tracking_records VALUES (?, ?, ?, ?, ?, ?)",
			row.tenant, row.kind, fmt.Sprint(index), LegacyID(templateTrackingRoute, row.template), row.at, payload)
		if err != nil {
			t.Fatal(err)
		}
	}
	svc := New(NewSQLStore(db, 1, 1), Config{Tenant: tenant, Enabled: true, ConsentVersion: "v1"})
	for template, want := range map[int64]int64{defaultTemplate: 3, 43: 1, 999: 0} {
		got, err := svc.RecentTemplateViews(ctx, template, at)
		if err != nil || got != want {
			t.Fatalf("template %d: got %d, want %d: %v", template, got, want, err)
		}
	}
	svc.Config.ConsentVersion = ""
	if _, err = svc.RecentTemplateViews(ctx, defaultTemplate, at); !errors.Is(err, ErrUnavailable) {
		t.Fatal("missing consent configuration reported numeric views")
	}
	svc.Config.ConsentVersion = "v1"

	// More raw facts than the query budget must not yield an apparently exact count.
	values := "(?, 'event', ?, ?, ?, '{}')"
	content := LegacyID(templateTrackingRoute, 44)
	for base := 0; base <= maxTemplateViewScanRows; base += 1000 {
		n := min(1000, maxTemplateViewScanRows+1-base)
		args := make([]any, 0, n*4)
		for i := range n {
			args = append(args, tenant, fmt.Sprintf("overflow-%d", base+i), content, at.Add(-time.Minute))
		}
		if _, err := db.ExecContext(ctx, "INSERT INTO tracking_records VALUES "+strings.TrimSuffix(strings.Repeat(values+",", n), ","), args...); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := svc.RecentTemplateViews(ctx, 44, at); got != 0 || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("got a partial count: count=%d error=%v", got, err)
	}

	// The raw limit includes every kind, even when only one event is countable.
	if _, err := db.ExecContext(ctx, "DELETE FROM tracking_records WHERE tenant_id=? AND kind='event' AND record_id='overflow-0'", tenant); err != nil {
		t.Fatal(err)
	}
	valid, err := json.Marshal(Event{Type: "page_view", Route: templateTrackingRoute, View: "at-the-limit"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE tracking_records SET payload=? WHERE tenant_id=? AND kind='event' AND record_id='overflow-1'", valid, tenant); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.RecentTemplateViews(ctx, 44, at); err != nil || got != 1 {
		t.Fatalf("exactly %d raw records must still count: got %d, error %v", maxTemplateViewScanRows, got, err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO tracking_records VALUES (?, 'daily_summary', 'overflow-other', ?, ?, '{}')", tenant, content, at.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.RecentTemplateViews(ctx, 44, at); got != 0 || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("non-event must still use the raw budget: got %d, error %v", got, err)
	}

	// This connection-private fixture makes a payload read observable without
	// guessing whether the machine can parse 20,001 JSON values in 400 ms.
	if _, err := db.ExecContext(ctx, "ALTER TABLE tracking_records RENAME COLUMN payload TO unreadable_payload"); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.RecentTemplateViews(ctx, 44, at); got != 0 || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("over-budget query touched payload: got %d, error %v", got, err)
	}
	var queryErr *mysql.MySQLError
	if got, err := svc.RecentTemplateViews(ctx, 42, at); got != 0 || !errors.As(err, &queryErr) || queryErr.Number != 1054 {
		t.Fatalf("unexpected error for an in-budget broken query: got %d, error %v", got, err)
	}
}
