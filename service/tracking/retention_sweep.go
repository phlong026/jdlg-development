package tracking

// 每日保留期清扫：按「可删明细 / 保留汇总」两张清单，把过了各自保留线的记录分批删除。
// 每轮 = 一个写事务：按键集分页读出本轮预算内的候选（写事务不带读取预算，大表也能扫），
// 先固化受影响会话的汇总投影，再逐行删除，最后写 retention_purge 审计。
//
// 为什么不复用 governance 的 Plan/PurgeExpired：Plan 的候选统计走带预算的只读事务，
// 在几十万行的表上会直接撞「查询范围过大」（2026-12-07 生产实测）；两者依赖的底层
// 固化与删除原语在这里原样复用，删除口径（两张清单、两条保留线、归属授权）与其一致。
//
// 仍刻意不做常驻调度：由服务器 cron 定期调用 cmd/tracking_retention_sweep
// （默认试运行，--apply 才真正删除），与 reconcile_tracking_summaries 同一运维模式。

import (
	"context"
	"errors"
	"sort"
	"time"
)

const (
	defaultSweepRoundRows = 20000
	defaultSweepMaxRounds = 60
	sweepPageRows         = 2000
)

type RetentionSweepOptions struct {
	RoundRows int // 单轮（单个写事务）最多删除多少行，防止巨事务长时间占住租户写锁
	MaxRounds int // 单次清扫最多多少轮
}

type RetentionSweepResult struct {
	Rounds        []map[string]int `json:"rounds"`
	Counts        map[string]int   `json:"counts"`
	RawBefore     time.Time        `json:"raw_before"`
	SummaryBefore time.Time        `json:"summary_before"`
	Done          bool             `json:"done"`
	Remaining     int              `json:"remaining"`
}

func sweepRetentionGroups(p RetentionPolicy, now time.Time) []struct {
	kinds  []string
	before time.Time
} {
	// 汇总层在前：PrepareSummaryRetention 固化投影时会顺带删掉重建会话里过期的
	// daily_summary/summary_state，先收集先计数，轮次统计才不会漏掉这一部分。
	return []struct {
		kinds  []string
		before time.Time
	}{
		{summaryRetentionKinds, now.AddDate(0, 0, -p.SummaryDays)},
		{rawRetentionKinds, now.AddDate(0, 0, -p.RawDays)},
	}
}

// sweepCandidates 在仓储上按线读出一页候选：SQL 仓储走键集分页（每页 sweepPageRows，
// 可用 AfterAt/AfterID 续页）；普通仓储（内存实现、测试）回退全量 List 后按同一键集
// 顺序模拟分页（不推进游标的调用方会重复读到同一批，轮内以已见集合去重兜底）。
func sweepCandidates(r Repository, kind string, owners []string, before time.Time, afterAt time.Time, afterID string) ([]Record, error) {
	if scoped, ok := r.(interface {
		ListScoped(string, RecordQuery) ([]Record, error)
	}); ok {
		return scoped.ListScoped(kind, RecordQuery{Owners: owners, AtBefore: before,
			Limit: sweepPageRows, AfterAt: afterAt, AfterID: afterID})
	}
	rows, e := r.List(kind)
	if e != nil {
		return nil, e
	}
	out := []Record{}
	for _, row := range rows {
		if row.Kind == kind && !row.At.IsZero() && row.At.Before(before) {
			out = append(out, row)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.Before(out[j].At)
		}
		return out[i].ID < out[j].ID
	})
	for index, row := range out {
		if afterID == "" && afterAt.IsZero() {
			return out[index:min(index+sweepPageRows, len(out))], nil
		}
		if row.At.After(afterAt) || (row.At.Equal(afterAt) && row.ID > afterID) {
			end := index + sweepPageRows
			if end > len(out) {
				end = len(out)
			}
			return out[index:end], nil
		}
	}
	return []Record{}, nil
}

// sweepRound 在一个写事务里删除至多 opts.RoundRows 行过线记录。
// 返回本轮各类删除数；removedRows 为 0 表示当前保留线上已没有可清的记录。
func (s *Service) sweepRound(ctx context.Context, scope Scope, p RetentionPolicy, now time.Time, roundRows int) (map[string]int, error) {
	counts := map[string]int{}
	var removed []Record
	err := s.transaction(ctx, func(r Repository) error {
		counts = map[string]int{}
		seen := map[string]bool{}
		removed = nil
		for _, group := range sweepRetentionGroups(p, now) {
			for _, kind := range group.kinds {
				afterAt, afterID := time.Time{}, ""
				for {
					page, e := sweepCandidates(r, kind, scope.Owners, group.before, afterAt, afterID)
					if e != nil {
						return e
					}
					for _, row := range page {
						if row.Kind != kind || row.At.IsZero() || !row.At.Before(group.before) || !scope.Allows(row.Owner) {
							continue
						}
						key := row.Kind + ":" + row.ID
						if seen[key] {
							continue
						}
						seen[key] = true
						removed = append(removed, row)
						counts[kind]++
					}
					if len(page) == 0 || len(removed) >= roundRows {
						break
					}
					last := page[len(page)-1]
					afterAt, afterID = last.At, last.ID
				}
				if len(removed) >= roundRows {
					break
				}
			}
			if len(removed) >= roundRows {
				break
			}
		}
		if len(removed) == 0 {
			return nil
		}
		// 删除前先把受影响会话的汇总投影按「删除后」口径固化，保证按天视图与统计不塌。
		summaryBefore := now.AddDate(0, 0, -p.SummaryDays)
		if e := s.PrepareSummaryRetention(r, removed, now, summaryBefore); e != nil {
			return e
		}
		removals := map[string]Record{}
		for _, row := range removed {
			removals[row.Kind+":"+row.ID] = row
		}
		if e := s.removePrivacyRecords(ctx, r, removals); e != nil {
			return e
		}
		if e := prepareIntentOverrideRetention(r, removed, summaryBefore, now); e != nil {
			return e
		}
		fingerprints := make([]string, 0, len(removed))
		for _, row := range removed {
			fingerprints = append(fingerprints, hash(row.Kind+"\x00"+row.ID+"\x00"+row.Owner+"\x00"+row.At.UTC().Format(time.RFC3339Nano)+"\x00"+string(row.Payload)))
		}
		sort.Strings(fingerprints)
		owners := append([]string{}, scope.Owners...)
		sort.Strings(owners)
		digest := hash(scope.Tenant + ":" + string(marshal(owners)) + ":" + string(marshal(fingerprints)))
		owner := ""
		if len(scope.Owners) == 1 {
			owner = scope.Owners[0]
		}
		return audit(r, owner, "retention_purge", scope.Actor, digest, now, map[string]any{"counts": counts,
			"raw_before": now.AddDate(0, 0, -p.RawDays).UTC(), "summary_before": summaryBefore.UTC()})
	})
	return counts, err
}

// SweepRetention 反复执行 sweepRound，直到保留线上没有可清记录或达到轮数上限。
// Done=false 时 Remaining 给出最后一轮仍剩余的估计（按行数），再次运行即续清。
func (s *Service) SweepRetention(ctx context.Context, scope Scope, p RetentionPolicy, opts RetentionSweepOptions) (RetentionSweepResult, error) {
	result := RetentionSweepResult{Counts: map[string]int{}, Rounds: []map[string]int{}}
	now := s.Now()
	if opts.RoundRows <= 0 {
		opts.RoundRows = defaultSweepRoundRows
	}
	if opts.MaxRounds <= 0 {
		opts.MaxRounds = defaultSweepMaxRounds
	}
	result.RawBefore = now.AddDate(0, 0, -p.RawDays)
	result.SummaryBefore = now.AddDate(0, 0, -p.SummaryDays)
	// 与 PurgeExpired 同一口径：策略未启用即拒绝；整体水平线再做权限与形状校验。
	if !p.Enabled {
		return result, fail(403, "保留期清理未启用")
	}
	if e := s.retentionAllowed(scope, p, result.RawBefore, result.SummaryBefore); e != nil {
		return result, e
	}
	// 固化投影会重读受影响会话的事件，单轮读取行数随删除量浮动：撞上单事务预算时
	// 把本轮预算减半重试该轮（事务已回滚，计数不受影响），减到下限仍失败才报错。
	roundRows := opts.RoundRows
	for rounds := 0; rounds < opts.MaxRounds; rounds++ {
		counts, e := s.sweepRound(ctx, scope, p, now, roundRows)
		if e != nil {
			if errors.Is(e, ErrQueryTooLarge) && roundRows > sweepMinRoundRows {
				roundRows /= 2
				rounds--
				continue
			}
			return result, e
		}
		total := 0
		for _, n := range counts {
			total += n
		}
		if total == 0 {
			result.Done = true
			result.Remaining = 0
			return result, nil
		}
		result.Rounds = append(result.Rounds, counts)
		for kind, n := range counts {
			result.Counts[kind] += n
		}
	}
	result.Done = false
	result.Remaining = -1 // 达到轮数上限：剩余量未知，再跑一次即续清
	return result, nil
}

const sweepMinRoundRows = 200

// CountRetentionCandidates 只读盘点保留线上的存量：跨事务按键集分页计数，
// 每个只读事务各带独立预算，大表也能数完。超过 maxRows 提前收口并标记 truncated。
func (s *Service) CountRetentionCandidates(ctx context.Context, scope Scope, p RetentionPolicy, now time.Time, maxRows int) (map[string]int, int, bool, error) {
	counts := map[string]int{}
	total := 0
	if e := s.retentionAllowed(scope, p, now.AddDate(0, 0, -p.RawDays), now.AddDate(0, 0, -p.SummaryDays)); e != nil {
		return counts, 0, false, e
	}
	truncated := false
	for _, group := range sweepRetentionGroups(p, now) {
		for _, kind := range group.kinds {
			afterAt, afterID := time.Time{}, ""
			for {
				var page []Record
				e := s.readTransaction(ctx, func(r Repository) error {
					var err error
					page, err = sweepCandidates(r, kind, scope.Owners, group.before, afterAt, afterID)
					return err
				})
				if e != nil {
					return counts, total, truncated, e
				}
				for _, row := range page {
					if row.Kind != kind || row.At.IsZero() || !row.At.Before(group.before) || !scope.Allows(row.Owner) {
						continue
					}
					counts[kind]++
					total++
				}
				if len(page) == 0 || len(page) < sweepPageRows {
					break
				}
				last := page[len(page)-1]
				afterAt, afterID = last.At, last.ID
				if total >= maxRows {
					truncated = true
					return counts, total, truncated, nil
				}
			}
			if truncated {
				return counts, total, truncated, nil
			}
		}
	}
	return counts, total, truncated, nil
}
