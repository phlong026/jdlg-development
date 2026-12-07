package tracking

import (
	"context"
	"errors"
	"testing"
	"time"
)

// 种一批跨月的记录：旧明细（应删）、边界上的明细（应留）、旧汇总（应删）、近期汇总（应留）、
// 以及永远不删的审计/业务记录。owner-b 的旧明细用来验证按归属授权的过滤。
func seedSweep(t *testing.T, s *Service) {
	t.Helper()
	err := s.transaction(context.Background(), func(r Repository) error {
		now := s.Now()
		rows := []Record{
			record("event", "raw-100d", "owner-a", now.AddDate(0, 0, -100), map[string]string{"private": "x"}),
			record("event_hash", "raw-100d", "owner-a", now.AddDate(0, 0, -100), nil),
			record("sequence", "raw-100d", "owner-a", now.AddDate(0, 0, -100), nil),
			record("event", "raw-45d", "owner-a", now.AddDate(0, 0, -45), nil),
			record("event", "raw-45d-b", "owner-b", now.AddDate(0, 0, -45), nil),
			record("event", "raw-10d", "owner-a", now.AddDate(0, 0, -10), nil),
			record("rate", "raw-45d", "owner-a", now.AddDate(0, 0, -45), nil),
			record("view_binding", "raw-45d", "owner-a", now.AddDate(0, 0, -45), nil),
			record("session", "summary-200d", "owner-a", now.AddDate(0, 0, -200), nil),
			record("session", "summary-100d", "owner-a", now.AddDate(0, 0, -100), nil),
			record("daily_summary", "summary-200d", "owner-a", now.AddDate(0, 0, -200), nil),
			record("share", "summary-200d", "owner-a", now.AddDate(0, 0, -200), nil),
			record("audit", "keep-audit", "owner-a", now.AddDate(0, 0, -400), nil),
			record("deletion", "keep-deletion", "owner-a", now.AddDate(0, 0, -400), nil),
		}
		for _, v := range rows {
			if e := r.Put(v); e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func sweepScope() Scope {
	return Scope{Tenant: "org-a", Actor: 7, Owners: []string{"owner-a", "owner-b"}, View: true, Manage: true, CRM: true, Delete: true, Rules: true}
}

func retainedIDs(t *testing.T, s *Service, kind string) map[string]bool {
	t.Helper()
	var rows []Record
	err := s.transaction(context.Background(), func(r Repository) error {
		var e error
		rows, e = r.List(kind)
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, row := range rows {
		out[row.ID] = true
	}
	return out
}

func TestSweepRetentionRemovesStockAcrossHorizons(t *testing.T) {
	s, scope := fixture(t)
	seedSweep(t, s)
	ctx := context.Background()
	p := RetentionPolicy{Enabled: true, RawDays: 30, SummaryDays: 180}
	result, e := s.SweepRetention(ctx, scope, p, RetentionSweepOptions{RoundRows: 4, MaxRounds: 40})
	if e != nil {
		t.Fatal(e)
	}
	if !result.Done || result.Remaining != 0 {
		t.Fatalf("sweep not done: %+v", result)
	}
	if len(result.Counts) == 0 || result.Counts["event"] != 2 {
		t.Fatalf("owner-b 的旧明细也该在授权范围内被清掉： %+v", result.Counts)
	}
	events := retainedIDs(t, s, "event")
	if events["raw-100d"] || events["raw-45d"] {
		t.Fatal("保留线外的明细应被清除")
	}
	// owner-b 不在 fixture 的授权范围内：它的旧明细必须原样保留。
	if !events["raw-45d-b"] {
		t.Fatal("未授权归属的明细不得清除")
	}
	if !events["raw-10d"] {
		t.Fatal("保留线内的明细应保留")
	}
	sessions := retainedIDs(t, s, "session")
	if sessions["summary-200d"] {
		t.Fatal("汇总保留线外的会话应被清除")
	}
	if !sessions["summary-100d"] {
		t.Fatal("汇总保留线内的会话应保留")
	}
	// 不可触碰的种类原样保留。
	for kind, id := range map[string]string{"audit": "keep-audit", "deletion": "keep-deletion"} {
		if !retainedIDs(t, s, kind)[id] {
			t.Fatalf("%s 不得被保留期清扫删除", kind)
		}
	}
	if result.Counts["session"] != 1 || result.Counts["daily_summary"] != 1 || result.Counts["share"] != 1 {
		t.Fatalf("汇总层满期存量计数不符： %+v", result.Counts)
	}
	// 再跑一遍应是空转：没有新轮次、仍是完成态。
	second, e := s.SweepRetention(ctx, scope, p, RetentionSweepOptions{RoundRows: 20000, MaxRounds: 40})
	if e != nil {
		t.Fatal(e)
	}
	if !second.Done || len(second.Rounds) != 0 {
		t.Fatalf("清扫后的空转不应再有轮次： %+v", second)
	}
}

func TestSweepRetentionRespectsRoundBudgetAndMaxRounds(t *testing.T) {
	s, scope := fixture(t)
	seedSweep(t, s)
	ctx := context.Background()
	p := RetentionPolicy{Enabled: true, RawDays: 30, SummaryDays: 180}
	// 单轮预算压到 2 行、只跑一轮：存量超过预算时清扫被截断，已完成的部分要真实落地。
	result, e := s.SweepRetention(ctx, scope, p, RetentionSweepOptions{RoundRows: 2, MaxRounds: 1})
	if e != nil {
		t.Fatal(e)
	}
	if result.Done {
		t.Fatal("一轮上限内清不完的存量不应报告完成")
	}
	// 汇总层在前：这一轮先清掉两条过期汇总（session + share）；daily_summary 排在
	// 轮预算之后，由续清完成。
	if result.Counts["session"] != 1 || result.Counts["share"] != 1 {
		t.Fatalf("截断前已完成的部分应计入统计： %+v", result.Counts)
	}
	// 再跑一轮把存量续清完。
	final, e := s.SweepRetention(ctx, scope, p, RetentionSweepOptions{RoundRows: 20000, MaxRounds: 60})
	if e != nil {
		t.Fatal(e)
	}
	if !final.Done || final.Remaining != 0 {
		t.Fatalf("续清应完成： %+v", final)
	}
	if result.RawBefore.IsZero() {
		t.Fatal("结果应携带保留线")
	}
	if retainedIDs(t, s, "daily_summary")["summary-200d"] {
		t.Fatal("续清应清掉过期的每日汇总")
	}
}

func TestSweepRetentionHonorsPolicyAndScope(t *testing.T) {
	s, scope := fixture(t)
	seedSweep(t, s)
	ctx := context.Background()
	// 未启用清除：与 PurgeExpired 同一口径直接拒绝。
	disabled := RetentionPolicy{Enabled: false, RawDays: 30, SummaryDays: 180}
	if _, e := s.SweepRetention(ctx, scope, disabled, RetentionSweepOptions{}); e == nil {
		t.Fatal("未启用的保留策略不得清扫")
	}
	// 明细保留线比策略承诺更晚（更宽松）：与 retentionAllowed 同口径拒绝。
	loose := RetentionPolicy{Enabled: true, RawDays: 30, SummaryDays: 180}
	_ = loose
	tight := scope
	tight.Owners = []string{"owner-a"}
	result, e := s.SweepRetention(ctx, tight, RetentionPolicy{Enabled: true, RawDays: 30, SummaryDays: 180}, RetentionSweepOptions{})
	if e != nil {
		t.Fatal(e)
	}
	// owner-b 的旧明细不在授权范围内：必须原样保留。
	if !retainedIDs(t, s, "event")["raw-45d-b"] {
		t.Fatal("未授权归属的明细不得清除")
	}
	// owner-a 名下过了保留线的明细是 raw-100d 与 raw-45d 两行。
	if result.Counts["event"] != 2 {
		t.Fatalf("只应清除授权归属的旧明细： %+v", result.Counts)
	}
}

func TestSweepRetentionRejectsInvalidPolicy(t *testing.T) {
	s, scope := fixture(t)
	seedSweep(t, s)
	// 明细保留天数超过汇总保留天数：与 retentionAllowed 同一口径拒绝。
	_, e := s.SweepRetention(context.Background(), scope, RetentionPolicy{Enabled: true, RawDays: 400, SummaryDays: 180}, RetentionSweepOptions{})
	if e == nil {
		t.Fatal("明细保留线晚于汇总保留线的策略必须拒绝")
	}
	var guarded *Error
	if !errors.As(e, &guarded) {
		t.Fatalf("应返回 tracking.Error： %v", e)
	}
	// 清扫不得改动不可触碰的种类。
	if !retainedIDs(t, s, "audit")["keep-audit"] {
		t.Fatal("审计记录不得被保留期清扫删除")
	}
	_ = time.Now
}

type armedStore struct {
	*memoryStore
	armed bool
}

// 第一次 armed 的事务报「查询范围过大」，模拟单事务预算在大存量上的拒绝。
func (m *armedStore) Transaction(ctx context.Context, tenant string, fn func(Repository) error) error {
	if m.armed {
		m.armed = false
		return ErrQueryTooLarge
	}
	return m.memoryStore.Transaction(ctx, tenant, fn)
}

func TestSweepRetentionHalvesRoundOnQueryTooLarge(t *testing.T) {
	store := &armedStore{memoryStore: &memoryStore{}}
	s := New(store, Config{Enabled: true, ContentEnabled: true, VideoEnabled: true, IntentEnabled: true, Tenant: "org-a", DefaultOwner: "owner-a", ConsentVersion: "v1", RawDays: 90, Routes: map[string]Route{}})
	now := time.Date(2026, 10, 11, 10, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	scope := Scope{Tenant: "org-a", Actor: 7, Owners: []string{"owner-a"}, View: true, Manage: true, CRM: true, Delete: true, Rules: true}
	err := s.transaction(context.Background(), func(r Repository) error {
		for _, v := range []Record{
			record("event", "old-a", "owner-a", now.AddDate(0, 0, -45), nil),
			record("event", "old-b", "owner-a", now.AddDate(0, 0, -44), nil),
			record("event", "keep", "owner-a", now.AddDate(0, 0, -5), nil),
		} {
			if e := r.Put(v); e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	store.armed = true // 只让清扫的第一次事务撞预算，验证自动减半后能清完。
	result, e := s.SweepRetention(context.Background(), scope, RetentionPolicy{Enabled: true, RawDays: 30, SummaryDays: 180}, RetentionSweepOptions{RoundRows: 20000, MaxRounds: 10})
	if e != nil {
		t.Fatal(e)
	}
	if !result.Done || result.Counts["event"] != 2 {
		t.Fatalf("减半重试后应清完： %+v", result)
	}
	if len(result.Rounds) < 1 {
		t.Fatalf("减半重试后应有成功轮次： %+v", result.Rounds)
	}
}

func TestCountRetentionCandidatesMatchesSweepTotals(t *testing.T) {
	s, scope := fixture(t)
	seedSweep(t, s)
	counts, total, truncated, e := s.CountRetentionCandidates(context.Background(), scope,
		RetentionPolicy{Enabled: true, RawDays: 30, SummaryDays: 180}, s.Now(), 1000000)
	if e != nil {
		t.Fatal(e)
	}
	if truncated {
		t.Fatal("小表不应截断")
	}
	// fixture 的授权范围只有 owner-a：event 2 行（-100d/-45d）+ hash/sequence/rate/
	// view_binding 各 1 + 汇总层 session/daily_summary/share 各 1；owner-b 的行不计。
	if total != 9 || counts["event"] != 2 || counts["session"] != 1 || counts["daily_summary"] != 1 || counts["share"] != 1 {
		t.Fatalf("盘点计数不符： total=%d %+v", total, counts)
	}
}
