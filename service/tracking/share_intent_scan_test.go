package tracking

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	mysql "github.com/go-sql-driver/mysql"
)

// 生产回归（2026-10-29）：访问列表 7 天/30 天档位整体 422「查询范围过大」。
// clientShares 核验预热分享是否有真实转发意图时，把窗口内所有分享会话的原始
// 事件整段拉进内存；分享覆盖的会话随流量增长后，这一扫描单独吃满单请求读预算。
// 核验逻辑只使用 share_intent 事件，扫描必须按事件类型收敛。
func TestClientSharesIntentScanStaysWithinReadBudget(t *testing.T) {
	s, scope := fixture(t)
	r := &memoryRepo{data: map[string]Record{}}
	start := s.Now().AddDate(0, 0, -6)
	const sessions = 400
	const fillerPerSession = 80 // 400×80 条填充事件（3.2 万行）超过 3 万行读预算，share_intent 只有 400 条
	for i := 0; i < sessions; i++ {
		session := fmt.Sprintf("session-%04d", i)
		visitor := fmt.Sprintf("anon-%04d", i)
		shareID := fmt.Sprintf("share-%04d", i)
		shareAt := start.Add(time.Duration(i) * time.Minute)
		for j := 0; j < fillerPerSession; j++ {
			at := shareAt.Add(time.Duration(j+1) * time.Second)
			ev := Event{Schema: 1, ID: fmt.Sprintf("seg-%04d-%03d", i, j), Type: "visible_segment", Session: session, View: "view-" + session, Route: "pages/contentreader/contentreader", Occurred: at, Received: at, Delta: 1000, AppState: "foreground", PageState: "visible", Monotonic: 20000}
			row := record("event", ev.ID, "owner-a", at, ev)
			row.Visitor, row.Session = visitor, session
			if e := r.Insert(row); e != nil {
				t.Fatal(e)
			}
		}
		sh := Share{ID: shareID, Route: "pages/contentreader/contentreader", Owner: "owner-a", Sharer: visitor, Session: session, Prepared: true, Origin: "miniprogram"}
		row := record("share", shareID, "owner-a", shareAt, sh)
		row.Visitor, row.Session = visitor, session
		if e := r.Insert(row); e != nil {
			t.Fatal(e)
		}
		intent := Event{Schema: 1, ID: "intent-" + shareID, Type: "share_intent", Session: session, Route: "pages/contentreader/contentreader", Share: shareID, SourceChannel: "app_message", Occurred: shareAt.Add(time.Minute), Received: shareAt.Add(time.Minute), AppState: "foreground", PageState: "visible", Monotonic: 20000}
		row = record("event", intent.ID, "owner-a", intent.Occurred, intent)
		row.Visitor, row.Session, row.Share = visitor, session, shareID
		if e := r.Insert(row); e != nil {
			t.Fatal(e)
		}
	}
	var out []shareFact
	// 直接以种子 repo 作为读事务通道：这里验证的是预算与扫描路径本身，
	// 不依赖 service 的存储封装。
	run := func(ctx context.Context, fn func(Repository) error) error { return fn(r) }
	err := boundedTransaction(run, context.Background(), func(rr Repository) error {
		var e error
		out, e = clientShares(rr, scope, Filter{Start: start, End: s.Now().Add(time.Nanosecond), AsOf: s.Now()})
		return e
	})
	if err != nil {
		t.Fatalf("分享意图核验应在读预算内完成: %v", err)
	}
	if len(out) != sessions {
		t.Fatalf("预热分享应有意图背书并全部计入: got=%d want=%d", len(out), sessions)
	}
}

// 生产回归（2026-12-08）：管理台客户查看 30 天档 422「查询范围过大」。
// 小程序每打开一个页面就写入预热分享令牌，30 天窗口内全租户有约 1.4 万条分享行，
// 其中带真实转发意图的只有约 650 条。clientShares 为核验这 650 条把 1.4 万行全部
// 读进单事务读预算，留给主扫描与意向重算的额度不足。分享行的读取量必须只随
// 真实转发手势增长，不随预热令牌的数量增长。
func TestClientSharesReadBudgetIgnoresPreheatShareVolume(t *testing.T) {
	s, scope := fixture(t)
	r := &memoryRepo{data: map[string]Record{}}
	start := s.Now().AddDate(0, 0, -6)
	seed := func(id, visitor, channel string, prepared bool, offset time.Duration) (Share, time.Time) {
		session, shareID := "session-"+id, "share-"+id
		at := start.Add(offset)
		sh := Share{ID: shareID, Route: "pages/contentreader/contentreader", Owner: "owner-a", Sharer: visitor, Session: session, Channel: channel, Prepared: prepared, Origin: "miniprogram"}
		row := record("share", "row-"+id, "owner-a", at, sh)
		row.Visitor, row.Session, row.Share = visitor, session, shareID
		if e := r.Insert(row); e != nil {
			t.Fatal(e)
		}
		return sh, at
	}
	const preheat = maxQueryRecords + 1 // 超过读预算的预热令牌，全部没有转发意图
	for i := 0; i < preheat; i++ {
		seed(fmt.Sprintf("preheat-%05d", i), fmt.Sprintf("anon-%05d", i), "timeline", true, time.Duration(i)*time.Second)
	}
	intent := func(sh Share, session, channel string, at time.Time) {
		ev := Event{Schema: 1, ID: "intent-" + sh.ID, Type: "share_intent", Session: session, Route: sh.Route, Share: sh.ID, SourceChannel: channel, Occurred: at, Received: at}
		row := record("event", ev.ID, "owner-a", at, ev)
		row.Visitor, row.Session, row.Share = sh.Sharer, session, sh.ID
		if e := r.Insert(row); e != nil {
			t.Fatal(e)
		}
	}
	backed, backedAt := seed("backed", "u:11", "app_message", true, time.Hour)
	intent(backed, backed.Session, "app_message", backedAt.Add(time.Minute))
	// 未预热的真实分享同样带意图：按意图和按创建窗口各读到一次，只能计一条。
	real, realAt := seed("real", "u:12", "timeline", false, 2*time.Hour)
	intent(real, real.Session, "timeline", realAt.Add(time.Minute))
	// 意图归属不符的预热分享不得计入。
	foreign, foreignAt := seed("foreign", "u:13", "app_message", true, 3*time.Hour)
	intent(foreign, "session-other", "app_message", foreignAt.Add(time.Minute))

	var out []shareFact
	run := func(ctx context.Context, fn func(Repository) error) error { return fn(r) }
	err := boundedTransaction(run, context.Background(), func(rr Repository) error {
		var e error
		out, e = clientShares(rr, scope, Filter{Start: start, End: s.Now().Add(time.Nanosecond), AsOf: s.Now()})
		return e
	})
	if err != nil {
		t.Fatalf("预热令牌数量不应打满读预算: %v", err)
	}
	if len(out) != 2 || out[0].id != backed.ID || out[0].channel != "app_message" || out[1].id != real.ID || out[1].channel != "timeline" {
		t.Fatalf("应只计入两条有意图背书的分享并保持时间正序: %+v", out)
	}
}

// 预热排除同样必须落在 SQL 谓词里：否则 MySQL 仍把整窗分享行传回 Go 内存，
// 读预算照样被预热令牌打满（内存兜底路径只过滤匹配行，SQL 路径靠 WHERE 收敛）。
func TestScopedQueryPushesPreheatExclusionDownToSQL(t *testing.T) {
	const predicate = "COALESCE(JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.prepared')),'false')<>'true'"
	if query, _ := buildScopedQuery("tenant", "share", RecordQuery{ExcludePreparedShares: true}, 10); !strings.Contains(query, predicate) {
		t.Fatalf("预热排除未下推到 SQL: %s", query)
	}
	if query, _ := buildScopedQuery("tenant", "share", RecordQuery{}, 10); strings.Contains(query, "$.prepared") {
		t.Fatal("未要求排除预热时不应生成 JSON 谓词")
	}
	if query, _ := buildScopedQuery("tenant", "event", RecordQuery{ExcludePreparedShares: true}, 10); !strings.Contains(query, "1=0") {
		t.Fatalf("非分享记录不应命中预热排除: %s", query)
	}
}

// 预热排除只对分享记录有意义：SQL 对其它类型追加 1=0，内存兜底必须同样一行都不返回。
func TestPreparedExclusionRejectsNonShareKindsInMemory(t *testing.T) {
	r := &memoryRepo{data: map[string]Record{}}
	at := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
	for _, row := range []Record{
		record("event", "event-000001", "owner-a", at, Event{ID: "event-000001", Type: "share_intent"}),
		record("entry", "entry-000001", "owner-a", at, map[string]string{"route_key": "pages/home/home"}),
	} {
		if e := r.Insert(row); e != nil {
			t.Fatal(e)
		}
	}
	run := func(ctx context.Context, fn func(Repository) error) error { return fn(r) }
	err := boundedTransaction(run, context.Background(), func(rr Repository) error {
		// 阳性对照：不带排除时同一读取能返回种子事件，避免种子失效后空转通过。
		seeded, e := scopedRecords(rr, "event", RecordQuery{})
		if e != nil {
			return e
		}
		if len(seeded) != 1 {
			t.Fatalf("不带预热排除时应读到种子事件: %+v", seeded)
		}
		for _, kind := range []string{"event", "entry"} {
			rows, e := scopedRecords(rr, kind, RecordQuery{ExcludePreparedShares: true})
			if e != nil {
				return e
			}
			if len(rows) != 0 {
				t.Fatalf("%s 记录不应命中预热排除: %+v", kind, rows)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// 类型下推必须落在 SQL 谓词里，否则 MySQL 会先把整个会话的事件传回 Go 内存，
// 读预算照样被打满（内存兜底路径只过滤匹配行，SQL 路径靠 WHERE 收敛）。
func TestScopedQueryPushesEventTypeDownToSQL(t *testing.T) {
	query, args := buildScopedQuery("tenant", "event", RecordQuery{Types: []string{"share_intent"}}, 10)
	if !strings.Contains(query, "JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.event_type')) IN (?)") {
		t.Fatalf("类型过滤未下推到 SQL: %s", query)
	}
	// 参数顺序：谓词参数在 LIMIT 之前（前面还有 payload 守卫、租户与 kind 参数）。
	if n := len(args); n < 2 || args[n-2] != "share_intent" || args[n-1] != 10 {
		t.Fatalf("类型参数须在 LIMIT 前且值正确: %v", args)
	}
	if query, _ := buildScopedQuery("tenant", "event", RecordQuery{}, 10); strings.Contains(query, "event_type") {
		t.Fatal("无类型过滤时不应生成 JSON 谓词")
	}
}

// SQL 路径必须在真库上验证：预热排除与按分享 ID 回查都下推成了 WHERE 谓词，
// 内存兜底通过并不代表 MySQL 只传回需要的行。需要一次性回环 MySQL 库。
func TestClientSharesPreheatExclusionWithMySQL(t *testing.T) {
	dsn := os.Getenv("JDLG_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set JDLG_TEST_MYSQL_DSN to a disposable loopback MySQL database")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("parse JDLG_TEST_MYSQL_DSN: %v", err)
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil || cfg.Net != "tcp" || (host != "127.0.0.1" && host != "localhost" && host != "::1") {
		t.Fatalf("JDLG_TEST_MYSQL_DSN must use loopback TCP, got network=%q", cfg.Net)
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1) // 会话级临时表只在创建它的连接上可见
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// 会话级临时表与生产列一致，不依赖一次性库是否执行过迁移。
	if _, err = db.ExecContext(ctx, `CREATE TEMPORARY TABLE tracking_records (
		tenant_id VARCHAR(64) NOT NULL, kind VARCHAR(24) NOT NULL, record_id VARCHAR(128) NOT NULL,
		owner_id VARCHAR(64) NOT NULL DEFAULT '', visitor_key VARCHAR(128) NOT NULL DEFAULT '',
		session_id VARCHAR(128) NOT NULL DEFAULT '', content_id VARCHAR(128) NOT NULL DEFAULT '',
		share_id VARCHAR(128) NOT NULL DEFAULT '', occurred_at DATETIME(6) NOT NULL, payload JSON NOT NULL,
		PRIMARY KEY (tenant_id, kind, record_id),
		INDEX tracking_scope_time (tenant_id, kind, owner_id, occurred_at),
		INDEX tracking_session_time (tenant_id, kind, session_id, occurred_at, record_id),
		INDEX tracking_kind_share (tenant_id, kind, share_id)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`); err != nil {
		t.Fatal(err)
	}
	const tenant = "local-preheat-fixture"
	now := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
	insert := func(row Record) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `INSERT INTO tracking_records(tenant_id,kind,record_id,owner_id,visitor_key,session_id,content_id,share_id,occurred_at,payload) VALUES (?,?,?,?,?,?,?,?,?,?)`,
			tenant, row.Kind, row.ID, row.Owner, row.Visitor, row.Session, row.Content, row.Share, row.At.UTC().Format("2006-01-02 15:04:05.999999"), string(row.Payload)); err != nil {
			t.Fatal(err)
		}
	}
	seed := func(id string, age time.Duration, prepared, intent bool) {
		session, shareID := "session-"+id, "share-"+id
		at := now.Add(-age)
		sh := Share{ID: shareID, Route: "pages/contentreader/contentreader", Owner: "owner-a", Sharer: "u:" + id, Session: session, Channel: "app_message", Prepared: prepared, Origin: "miniprogram"}
		row := record("share", "row-"+id, "owner-a", at, sh)
		row.Visitor, row.Session, row.Share = sh.Sharer, session, shareID
		insert(row)
		if !intent {
			return
		}
		ev := Event{Schema: 1, ID: "intent-" + shareID, Type: "share_intent", Session: session, Route: sh.Route, Share: shareID, SourceChannel: "app_message", Occurred: at, Received: at}
		row = record("event", ev.ID, "owner-a", at, ev)
		row.Visitor, row.Session, row.Share = sh.Sharer, session, shareID
		insert(row)
	}
	seed("real", 2*time.Hour, false, true)    // 未预热的分享
	seed("backed", time.Hour, true, true)     // 有意图背书的预热令牌
	seed("idle", 30*time.Minute, true, false) // 没有转发意图的预热令牌
	store := NewSQLStore(db, 0, 0)
	scope := Scope{Tenant: tenant, Actor: 1, Owners: []string{"owner-a"}, View: true}
	var out []shareFact
	run := func(ctx context.Context, fn func(Repository) error) error {
		return store.ReadTransaction(ctx, tenant, fn)
	}
	if err := boundedTransaction(run, ctx, func(r Repository) error {
		var e error
		out, e = clientShares(r, scope, Filter{Start: now.Add(-24 * time.Hour), End: now, AsOf: now})
		return e
	}); err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 || out[0].id != "share-real" || out[1].id != "share-backed" {
		t.Fatalf("MySQL 应只返回未预热的分享与有意图背书的预热令牌，并保持时间正序: %+v", out)
	}
	// 最终输出证明不了过滤发生在 SQL：Go 侧的意图校验也会丢掉无意图的令牌。
	// 直接读一次未预热的分享行，预热令牌不应从 MySQL 传回。
	err = boundedTransaction(run, ctx, func(r Repository) error {
		plain, e := scopedRecords(r, "share", RecordQuery{Owners: scope.Owners, AtFrom: now.Add(-24 * time.Hour), AtBefore: now, AtThrough: now, ExcludePreparedShares: true})
		if e != nil {
			return e
		}
		if len(plain) != 1 || plain[0].Share != "share-real" {
			return fmt.Errorf("MySQL 应只传回未预热的分享行: %+v", plain)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
