// agent_reconcile reads existing Agent accounting facts. It never initializes
// configuration/schema, starts workers, calls providers, or adjusts balances.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"time"

	"service/model"

	mysql "github.com/go-sql-driver/mysql"
)

const helpText = `Read-only Agent cost reconciliation.

Set MYSQL_DSN explicitly, with an existing database and a read-only account.
  agent_reconcile --run run_<32 lowercase hex> [--user-id N]
  agent_reconcile --page [--limit 50] [--user-id N]
  agent_reconcile --page --after-run-id N --through-run-id N [--limit 50]

--timeout defaults to 15s and must be between 1s and 2m; --limit is 1..100.
Each command reads one repeatable-read snapshot. Page anchors fix candidate
Run IDs, not accounting facts across commands. All amounts are decimal strings.
USD microdollars, CNY fen estimates, and stones are separate units. Unknown or
in-flight results are not free usage. Frozen-price estimates are not invoices.
Successful inspection exits 0 even when the JSON report contains issues.
There is no apply/repair mode and no automatic loading of environment files.
`

var errArguments = errors.New("invalid arguments; use --help")
var errConfiguration = errors.New("MYSQL_DSN must explicitly select an existing database")
var runNumber = regexp.MustCompile(`^run_[0-9a-f]{32}$`)

type commandOptions struct {
	query   model.AgentReconcileOptions
	timeout time.Duration
	help    bool
}

func parseOptions(args []string) (commandOptions, error) {
	var options commandOptions
	var page bool
	flags := flag.NewFlagSet("agent_reconcile", flag.ContinueOnError)
	// The flag package otherwise echoes unknown flags/values, which can
	// accidentally include a pasted DSN. Only static usage errors are printed.
	flags.SetOutput(io.Discard)
	flags.StringVar(&options.query.TaskNo, "run", "", "one Run task number")
	flags.BoolVar(&page, "page", false, "one bounded page")
	flags.Int64Var(&options.query.UserID, "user-id", 0, "optional operator user filter")
	flags.Int64Var(&options.query.AfterRunID, "after-run-id", 0, "exclusive lower Run ID")
	flags.Int64Var(&options.query.ThroughRunID, "through-run-id", 0, "inclusive candidate anchor")
	flags.IntVar(&options.query.Limit, "limit", 50, "maximum Runs in one page")
	flags.DurationVar(&options.timeout, "timeout", 15*time.Second, "whole command deadline")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			options.help = true
			return options, nil
		}
		return options, errArguments
	}
	if flags.NArg() != 0 || page == (options.query.TaskNo != "") || options.query.UserID < 0 ||
		options.query.AfterRunID < 0 || options.query.ThroughRunID < 0 || options.query.Limit < 1 || options.query.Limit > 100 ||
		options.timeout < time.Second || options.timeout > 2*time.Minute ||
		(options.query.AfterRunID > 0 && (options.query.ThroughRunID == 0 || options.query.AfterRunID > options.query.ThroughRunID)) {
		return options, errArguments
	}
	if options.query.TaskNo != "" {
		invalid := !runNumber.MatchString(options.query.TaskNo)
		flags.Visit(func(f *flag.Flag) {
			if f.Name == "limit" || f.Name == "after-run-id" || f.Name == "through-run-id" {
				invalid = true
			}
		})
		if invalid {
			return options, errArguments
		}
		options.query.Limit = 0
	}
	return options, nil
}

type reconcileReader interface {
	Inspect(context.Context, model.AgentReconcileOptions) (*model.AgentReconcilePage, error)
}

type readerOpener func(context.Context, string) (reconcileReader, func() error, error)

type quietMySQLLogger struct{}

func (quietMySQLLogger) Print(...any) {}

func databaseConfig(dsn string, timeout time.Duration) (*mysql.Config, error) {
	if dsn == "" {
		return nil, errConfiguration
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || cfg.DBName == "" {
		return nil, errConfiguration
	}
	cfg.ParseTime, cfg.Loc = true, time.UTC
	cfg.MultiStatements, cfg.AllowAllFiles, cfg.RejectReadOnly = false, false, false
	cfg.Logger = quietMySQLLogger{}
	for _, value := range []*time.Duration{&cfg.Timeout, &cfg.ReadTimeout, &cfg.WriteTimeout} {
		if *value <= 0 || *value > timeout {
			*value = timeout
		}
	}
	return cfg, nil
}

func openReader(ctx context.Context, dsn string) (reconcileReader, func() error, error) {
	remaining := 15 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		remaining = time.Until(deadline)
	}
	if remaining <= 0 {
		return nil, nil, context.DeadlineExceeded
	}
	cfg, err := databaseConfig(dsn, remaining)
	if err != nil {
		return nil, nil, err
	}
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, nil, model.ErrAgentReconcileUnavailable
	}
	// Do not use component.InitMySQL: that path can create a database. This
	// connector only opens the explicitly named database; Inspect starts a
	// READ ONLY, REPEATABLE READ transaction containing SELECT statements.
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(2 * time.Minute)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, nil, model.ErrAgentReconcileUnavailable
	}
	return model.NewAgentReconcileModel(db), db.Close, nil
}

func safeCommandError(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return errors.New("reconciliation timed out")
	}
	if errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled) {
		return errors.New("reconciliation cancelled")
	}
	for _, safe := range []error{errConfiguration, model.ErrAgentReconcileInvalid, model.ErrAgentReconcileNotFound} {
		if errors.Is(err, safe) {
			return safe
		}
	}
	return model.ErrAgentReconcileUnavailable
}

func runWith(args []string, dsn string, output io.Writer, open readerOpener) error {
	options, err := parseOptions(args)
	if err != nil {
		return err
	}
	if options.help {
		if _, err := io.WriteString(output, helpText); err != nil {
			return errors.New("unable to write command help")
		}
		return nil
	}
	if dsn == "" {
		return errConfiguration
	}
	ctx, cancel := context.WithTimeout(context.Background(), options.timeout)
	defer cancel()
	reader, close, err := open(ctx, dsn)
	if err != nil {
		return safeCommandError(ctx, err)
	}
	defer close()
	page, err := reader.Inspect(ctx, options.query)
	if err != nil {
		return safeCommandError(ctx, err)
	}
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(page); err != nil {
		return errors.New("unable to write reconciliation report")
	}
	return nil
}

func main() {
	if err := runWith(os.Args[1:], os.Getenv("MYSQL_DSN"), os.Stdout, openReader); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
}
