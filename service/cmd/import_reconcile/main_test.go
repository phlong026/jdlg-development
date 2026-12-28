package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"service/route"
)

func TestLegacyImportCLIRequiresExactlyTwoApplyFlags(t *testing.T) {
	hash := strings.Repeat("a0", 32)
	if got, err := parseOptions(nil); err != nil || got != "" {
		t.Fatalf("default must be read-only: %q %v", got, err)
	}
	for _, args := range [][]string{{"--apply", "--expect-sha256", hash}, {"--expect-sha256", hash, "--apply"}} {
		if got, err := parseOptions(args); err != nil || got != hash {
			t.Fatalf("confirmed digest not forwarded: %q %v", got, err)
		}
	}
	for _, args := range [][]string{
		{"--apply"}, {"--expect-sha256", hash}, {"--apply", "--expect-sha256", ""},
		{"--apply", "--expect-sha256", hash[:63]}, {"--apply", "--expect-sha256", hash + "0"},
		{"--apply", "--expect-sha256", strings.ToUpper(hash)}, {"--apply", "--expect-sha256", strings.Repeat("x", 64)},
		{"--apply", "--apply", "--expect-sha256", hash}, {"--expect-sha256", hash, "--apply", "--expect-sha256", hash},
		{"--apply", "--expect-sha256", hash, "secret"}, {"--apply=true", "--expect-sha256", hash}, {"--dsn=secret"},
	} {
		if got, err := parseOptions(args); !errors.Is(err, errArguments) || got != "" || strings.Contains(err.Error(), "secret") {
			t.Fatalf("invalid arguments escaped: %q %v", got, err)
		}
	}
}

func TestLegacyImportCLIStrictSingleObject(t *testing.T) {
	type fixture struct {
		Action string `json:"action"`
		Actor  int64  `json:"actor_id"`
		Hidden bool   `json:"hidden"`
	}
	const body = `{"action":"close","actor_id":9007199254740993,"hidden":false}`
	input := body + strings.Repeat(" ", (64<<10)-len(body))
	var got fixture
	if err := decodeInput(strings.NewReader(input), &got); err != nil || got.Action != "close" || got.Hidden || got.Actor != 9007199254740993 {
		t.Fatalf("valid input lost fields or precision: %+v %v", got, err)
	}
	for _, bad := range []string{
		"", "null", "[]", "{}", input + " ", body + "{}", body + " secret", body[:len(body)-1],
		`{"action":"close","actor_id":1,"hidden":false,"unknown":"secret"}`,
		`{"action":"close","actor_id":1,"hidden":false,"action":"secret"}`,
		`{"action":"close","actor_id":1,"hidden":false,"ACTION":"secret"}`,
		`{"action":"close","actor_id":1,"hidden":false,"\u0061ction":"secret"}`,
		`{"Action":"secret","actor_id":1,"hidden":false}`,
		`{"action":"close","actor_id":"1","hidden":false}`,
		`{"action":"close","actor_id":1,"hidden":null}`,
		`{"action":{"secret":1},"actor_id":1,"hidden":false}`,
		`{"action":"close","actor_id":1}`,
		strings.Replace(body, "close", "\xff", 1), strings.Replace(body, "close", `\ud800`, 1),
	} {
		var dst fixture
		if err := decodeInput(strings.NewReader(bad), &dst); !errors.Is(err, errInput) || strings.Contains(err.Error(), "secret") {
			t.Fatalf("invalid input escaped: %v", err)
		}
	}
}

func TestLegacyImportCLIRequiresDedicatedBoundedDatabase(t *testing.T) {
	for _, dsn := range []string{"", "bad-secret", "fixture:secret@tcp(127.0.0.1:3306)/"} {
		if _, err := databaseConfig(dsn); !errors.Is(err, errConfiguration) || strings.Contains(err.Error(), "secret") {
			t.Fatalf("DSN validation: %v", err)
		}
	}
	cfg, err := databaseConfig("fixture@tcp(127.0.0.1:3306)/fixture_db?loc=Local&parseTime=false&multiStatements=true&allowAllFiles=true&rejectReadOnly=true&timeout=1m&readTimeout=2s")
	if err != nil || cfg.DBName != "fixture_db" || cfg.Loc != time.Local || !cfg.ParseTime || cfg.MultiStatements || cfg.AllowAllFiles || cfg.RejectReadOnly ||
		cfg.Timeout != 20*time.Second || cfg.ReadTimeout != 2*time.Second || cfg.WriteTimeout != 20*time.Second {
		t.Fatalf("unsafe driver settings: %v", err)
	}
	if _, ok := cfg.Logger.(quietMySQLLogger); !ok {
		t.Fatal("driver logs could expose private errors")
	}
}

func TestLegacyImportCLIForwardsOnlyConfirmedDigestAndRedactsFailures(t *testing.T) {
	const dsn = "fixture:secret@tcp(127.0.0.1:3306)/fixture_db"
	zero, version, hidden := int64(0), 0, false
	input, err := json.Marshal(route.ImportReconciliation{
		Action: "close", Actor: 9007199254740993, Key: "secret",
		Version: &version, Hidden: &hidden, ChargeMinor: &zero, RefundMinor: &zero, NetMinor: &zero,
	})
	if err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("ab", 32)
	var calls int
	var expected string
	var fail bool
	reconcile := func(ctx context.Context, db *sql.DB, in route.ImportReconciliation, digest string) (route.ImportReconciliationResult, error) {
		calls++
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 20*time.Second || ctx.Err() != nil || db.Stats().MaxOpenConnections != 1 {
			t.Fatal("missing bounded command context or dedicated connection pool")
		}
		if digest != expected || in.Actor != 9007199254740993 || in.Key != "secret" || in.Hidden == nil || *in.Hidden || in.NetMinor == nil || *in.NetMinor != 0 {
			t.Fatal("digest or evidence changed")
		}
		if fail {
			return route.ImportReconciliationResult{}, errors.New("secret from driver")
		}
		return route.ImportReconciliationResult{Digest: hash, Applied: digest != ""}, nil
	}
	for _, args := range [][]string{nil, {"--apply", "--expect-sha256", hash}} {
		if len(args) > 0 {
			expected = hash
		}
		var output bytes.Buffer
		if err := runWith(args, dsn, bytes.NewReader(input), &output, reconcile); err != nil {
			t.Fatal(err)
		}
		var result route.ImportReconciliationResult
		if json.Unmarshal(output.Bytes(), &result) != nil || result.Digest != hash || result.Applied != (expected != "") || strings.Contains(output.String(), "secret") {
			t.Fatal("report leaked input or lost a decision field")
		}
	}
	if calls != 2 {
		t.Fatalf("expected one operation per command, got %d", calls)
	}
	for _, bad := range []struct {
		args         []string
		config, body string
	}{
		{nil, "", string(input)}, {nil, dsn, string(input) + "{}"}, {[]string{"--apply"}, dsn, string(input)},
		{nil, dsn, strings.Replace(string(input), `"action":`, `"ACTION":"secret","action":`, 1)},
	} {
		var output bytes.Buffer
		err := runWith(bad.args, bad.config, strings.NewReader(bad.body), &output, reconcile)
		if err == nil || strings.Contains(err.Error(), "secret") || output.Len() != 0 || calls != 2 {
			t.Fatal("invalid input escaped into the operation or output")
		}
	}
	fail = true
	var out bytes.Buffer
	err = runWith([]string{"--apply", "--expect-sha256", hash}, dsn, bytes.NewReader(input), &out, reconcile)
	if err == nil || strings.Contains(err.Error(), "secret") || out.Len() != 0 || calls != 3 {
		t.Fatal("failed apply leaked, retried, or reported success")
	}
}
