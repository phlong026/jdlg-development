package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"service/model"
)

func TestAgentReconcileCLIArgumentsAndNoImplicitDatabase(t *testing.T) {
	noOpen := func(context.Context, string) (reconcileReader, func() error, error) {
		t.Fatal("invalid/help command attempted to open a database")
		return nil, nil, nil
	}
	run := "run_" + strings.Repeat("a", 32)
	for _, args := range [][]string{
		{}, {"--page", "--run", run}, {"--run", "secret://not-a-run"},
		{"--page", "--limit", "0"}, {"--page", "--limit", "101"},
		{"--page", "--after-run-id", "2"}, {"--page", "--after-run-id", "2", "--through-run-id", "1"},
		{"--page", "--user-id", "-1"}, {"--page", "--user-id", "18446744073709551616"},
		{"--page", "--timeout", "0s"}, {"--page", "--timeout", "121s"},
		{"--run", run, "--limit", "1"}, {"--run", run, "--after-run-id", "0"},
		{"--page", "--apply"}, {"--page", "secret://extra-value"},
	} {
		var out bytes.Buffer
		err := runWith(args, "unused", &out, noOpen)
		if !errors.Is(err, errArguments) || out.Len() != 0 || strings.Contains(err.Error(), "secret") {
			t.Fatalf("invalid command returned unsafe output: %v %q", err, out.String())
		}
	}
	if err := runWith([]string{"--page"}, "", io.Discard, noOpen); !errors.Is(err, errConfiguration) {
		t.Fatalf("missing explicit DSN: %v", err)
	}
	var help bytes.Buffer
	if err := runWith([]string{"--help"}, "", &help, noOpen); err != nil || !strings.Contains(help.String(), "no apply/repair") {
		t.Fatalf("help: %v %q", err, help.String())
	}
	got, err := parseOptions([]string{"--run", run, "--user-id", "7"})
	if err != nil || got.query.TaskNo != run || got.query.UserID != 7 || got.query.Limit != 0 || got.timeout != 15*time.Second {
		t.Fatalf("single Run options: %+v %v", got, err)
	}
	got, err = parseOptions([]string{"--page", "--after-run-id", "5", "--through-run-id", "8", "--limit", "3", "--timeout", "2m"})
	if err != nil || got.query.AfterRunID != 5 || got.query.ThroughRunID != 8 || got.query.Limit != 3 || got.timeout != 2*time.Minute {
		t.Fatalf("page options: %+v %v", got, err)
	}
}

func TestAgentReconcileCLIConnectorConfigurationIsBounded(t *testing.T) {
	cfg, err := databaseConfig("fixture:fake-password@tcp(127.0.0.1:3306)/fixture_db?loc=Local&parseTime=false&multiStatements=true&allowAllFiles=true&rejectReadOnly=true&timeout=1h&readTimeout=2h", 3*time.Second)
	if err != nil || !cfg.ParseTime || cfg.Loc != time.UTC || cfg.MultiStatements || cfg.AllowAllFiles || cfg.RejectReadOnly ||
		cfg.Timeout != 3*time.Second || cfg.ReadTimeout != 3*time.Second || cfg.WriteTimeout != 3*time.Second {
		t.Fatalf("unsafe connection settings: %v", err)
	}
	if _, ok := cfg.Logger.(quietMySQLLogger); !ok {
		t.Fatal("driver logging can expose connection errors")
	}
	for _, dsn := range []string{"", "fixture:secret@tcp(127.0.0.1:3306)/", "bad-secret-dsn"} {
		if _, err := databaseConfig(dsn, time.Second); !errors.Is(err, errConfiguration) || strings.Contains(err.Error(), "secret") {
			t.Fatalf("DSN validation exposed raw input: %v", err)
		}
	}
}

type commandReader struct {
	inspect func(context.Context, model.AgentReconcileOptions) (*model.AgentReconcilePage, error)
}

func (r commandReader) Inspect(ctx context.Context, in model.AgentReconcileOptions) (*model.AgentReconcilePage, error) {
	return r.inspect(ctx, in)
}

func TestAgentReconcileCLIReadOnlyReportAndSafeFailures(t *testing.T) {
	var opened, inspected, closed int
	open := func(ctx context.Context, dsn string) (reconcileReader, func() error, error) {
		opened++
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 15*time.Second || dsn != "explicit-fixture" {
			t.Fatal("whole command deadline or explicit configuration lost")
		}
		reader := commandReader{inspect: func(same context.Context, in model.AgentReconcileOptions) (*model.AgentReconcilePage, error) {
			inspected++
			if same != ctx || in.Limit != 50 {
				t.Fatal("reader did not receive the bounded command context/options")
			}
			return &model.AgentReconcilePage{ReadOnly: true, ThroughRunID: "18446744073709551615", Runs: []model.AgentReconcileRun{{Issues: []string{"usage_aggregate_overflow"}}}}, nil
		}}
		return reader, func() error { closed++; return nil }, nil
	}
	var out bytes.Buffer
	if err := runWith([]string{"--page"}, "explicit-fixture", &out, open); err != nil || opened != 1 || inspected != 1 || closed != 1 {
		t.Fatalf("read-only command: %v calls=%d/%d/%d", err, opened, inspected, closed)
	}
	if !strings.Contains(out.String(), `"through_run_id": "18446744073709551615"`) || !strings.Contains(out.String(), `"read_only": true`) || !strings.Contains(out.String(), "usage_aggregate_overflow") {
		t.Fatalf("report lost exact strings/issues: %s", out.String())
	}
	for _, where := range []string{"connect", "query"} {
		t.Run(where, func(t *testing.T) {
			raw := errors.New("database secret-password https://private.invalid/object")
			bad := func(context.Context, string) (reconcileReader, func() error, error) {
				if where == "connect" {
					return nil, nil, raw
				}
				return commandReader{inspect: func(context.Context, model.AgentReconcileOptions) (*model.AgentReconcilePage, error) { return nil, raw }}, func() error { return nil }, nil
			}
			var output bytes.Buffer
			err := runWith([]string{"--page"}, "explicit-fixture", &output, bad)
			if !errors.Is(err, model.ErrAgentReconcileUnavailable) || output.Len() != 0 || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "https") {
				t.Fatalf("raw failure escaped: %v %q", err, output.String())
			}
		})
	}
}
