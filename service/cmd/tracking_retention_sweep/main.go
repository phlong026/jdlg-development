package main

// 追踪记录保留期清扫（与 reconcile_tracking_summaries 同一运维模式）：
//   试运行：go run ./cmd/tracking_retention_sweep -env /www/.../.env -tenant ... -actor ... -owners admin,designer-4
//   真删除：同上加 -apply
// 明细（event/event_hash/sequence/rate/view_binding/entry/note_view/note_open…）
// 默认保留 90 天、汇总（session/identity/share/daily_summary 等）默认 180 天，
// 与隐私告知一致；按增量决策可显式传更短的天数（如 -raw-days 30），但不得晚于策略线。
// 删除走 tracking 包既有的「试运行 → 凭审核摘要清除」路径：删前固化会话汇总投影，
// 每轮写 retention_purge 审计；存量用推进式时间切片分批，避免一次性巨事务。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"service/component"
	"service/config"
	"service/tracking"
)

type cliOptions struct {
	envPath     string
	tenant      string
	actor       int64
	owners      []string
	rawDays     int
	summaryDays int
	roundRows   int
	maxRounds   int
	apply       bool
	timeout     time.Duration
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "tracking retention sweep failed: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	options, err := parseOptions(args)
	if err != nil {
		return err
	}
	if options.envPath != "" {
		if err := config.LoadLocalEnvFile(options.envPath); err != nil {
			return fmt.Errorf("load environment file: %w", err)
		}
	}
	if os.Getenv("MYSQL_DSN") == "" {
		return errors.New("MYSQL_DSN is required")
	}
	trackingConfig := tracking.LoadConfig()
	if trackingConfig.Tenant == "" || trackingConfig.Tenant != options.tenant {
		return errors.New("--tenant must equal TRACKING_TENANT")
	}

	appConfig := config.Init()
	db, err := component.InitMySQL(appConfig)
	if err != nil {
		return fmt.Errorf("connect MySQL: %w", err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), options.timeout)
	defer cancel()
	scope, err := loadAuthorizedScope(ctx, db, options.tenant, options.actor, options.owners)
	if err != nil {
		return err
	}
	service := tracking.New(tracking.NewSQLStore(db, 1, 1), trackingConfig)

	policy := tracking.RetentionPolicy{Enabled: true, RawDays: options.rawDays, SummaryDays: options.summaryDays}
	if !options.apply {
		// 试运行：跨事务分页只读盘点保留线上的存量计数，不做任何删除。
		counts, total, truncated, e := service.CountRetentionCandidates(ctx, scope, policy, time.Now().UTC(), 2000000)
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"mode":           "dry-run",
			"counts":         counts,
			"total":          total,
			"truncated":      truncated,
			"raw_before":     time.Now().UTC().AddDate(0, 0, -options.rawDays).Format(time.RFC3339),
			"summary_before": time.Now().UTC().AddDate(0, 0, -options.summaryDays).Format(time.RFC3339),
			"note":           "默认只做试运行；确认计数后加 -apply 执行删除",
		})
	}
	result, err := service.SweepRetention(ctx, scope, policy, tracking.RetentionSweepOptions{RoundRows: options.roundRows, MaxRounds: options.maxRounds})
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(result); err != nil {
		return fmt.Errorf("write result: %w", err)
	}
	if !result.Done {
		return fmt.Errorf("sweep stopped with %d rows remaining; run again to continue", result.Remaining)
	}
	return nil
}

func loadAuthorizedScope(ctx context.Context, db *sql.DB, tenant string, actor int64, requested []string) (tracking.Scope, error) {
	// 与 reconcile_tracking_summaries 同一授权口径：平台管理员 + 所请求归属均有
	// can_manage/can_rules 授予。保留期清除额外需要删除能力，故 scope 带上 Delete。
	scope := tracking.Scope{Tenant: tenant, Actor: actor, Owners: requested, Manage: true, Delete: true, Rules: true}
	rows, err := db.QueryContext(ctx, `SELECT t.owner_id
		FROM tracking_access t
		JOIN users u ON u.id=t.user_id
		JOIN management_access a ON a.user_id=t.user_id
		WHERE t.user_id=? AND t.tenant_id=? AND t.enabled=TRUE
		AND t.can_manage=TRUE AND t.can_rules=TRUE
		AND u.user_type='management' AND a.enabled=TRUE
		AND a.scope='platform_admin'`, actor, tenant)
	if err != nil {
		return tracking.Scope{}, fmt.Errorf("read management tracking grants: %w", err)
	}
	defer rows.Close()
	granted := map[string]bool{}
	for rows.Next() {
		var owner string
		if err := rows.Scan(&owner); err != nil {
			return tracking.Scope{}, fmt.Errorf("read management tracking grant: %w", err)
		}
		granted[owner] = true
	}
	if err := rows.Err(); err != nil {
		return tracking.Scope{}, fmt.Errorf("read management tracking grants: %w", err)
	}
	for _, owner := range requested {
		if !granted[owner] {
			return tracking.Scope{}, fmt.Errorf("actor is not authorized for owner %q", owner)
		}
	}
	return scope, nil
}

func parseOptions(args []string) (cliOptions, error) {
	var options cliOptions
	var owners string
	var err error
	flags := flag.NewFlagSet("tracking_retention_sweep", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	flags.StringVar(&options.envPath, "env", "", "optional KEY=value environment file")
	flags.StringVar(&options.tenant, "tenant", "", "tracking tenant (must equal TRACKING_TENANT)")
	flags.Int64Var(&options.actor, "actor", 0, "authorized management account ID")
	flags.StringVar(&owners, "owners", "", "comma-separated authorized owner IDs")
	flags.IntVar(&options.rawDays, "raw-days", 90, "keep raw detail rows newer than this many days")
	flags.IntVar(&options.summaryDays, "summary-days", 180, "keep summary rows newer than this many days")
	flags.IntVar(&options.roundRows, "round-rows", 20000, "rows deleted per purge round (stock slicing budget)")
	flags.IntVar(&options.maxRounds, "max-rounds", 60, "purge rounds per run")
	flags.BoolVar(&options.apply, "apply", false, "delete expired rows; default is dry-run")
	flags.DurationVar(&options.timeout, "timeout", 30*time.Minute, "whole operation timeout")
	if err = flags.Parse(args); err != nil {
		return options, err
	}
	if flags.NArg() != 0 {
		return options, errors.New("unexpected positional arguments")
	}
	options.tenant = strings.TrimSpace(options.tenant)
	if options.tenant == "" || options.actor <= 0 {
		return options, errors.New("--tenant and a positive --actor are required")
	}
	if options.rawDays < 1 || options.summaryDays < options.rawDays {
		return options, errors.New("--raw-days must be positive and not later than --summary-days")
	}
	for _, owner := range strings.Split(owners, ",") {
		owner = strings.TrimSpace(owner)
		if owner != "" && !contains(options.owners, owner) {
			options.owners = append(options.owners, owner)
		}
	}
	if len(options.owners) == 0 {
		return options, errors.New("--owners is required (comma-separated owner IDs)")
	}
	return options, nil
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
