// import_reconcile inspects one historical import. Only an explicit, matching
// approval digest can authorize the transaction implemented by the service.
package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	"service/route"

	"github.com/go-sql-driver/mysql"
)

const (
	timeout  = 20 * time.Second
	maxInput = 64 << 10
)

var (
	errUnconfirmed   = errors.New("reconciliation not confirmed, check existing records before another apply")
	errArguments     = errors.New("usage: import_reconcile [--apply --expect-sha256 <64 lowercase hex digits>] < request.json")
	errInput         = errors.New("expected one complete JSON object on stdin (maximum 64 KiB)")
	errConfiguration = errors.New("IMPORT_RECONCILE_MYSQL_DSN must explicitly select an existing database")
)

func parseOptions(args []string) (string, error) {
	var digest string
	switch {
	case len(args) == 0:
		return "", nil
	case len(args) == 3 && args[0] == "--apply" && args[1] == "--expect-sha256":
		digest = args[2]
	case len(args) == 3 && args[0] == "--expect-sha256" && args[2] == "--apply":
		digest = args[1]
	default:
		return "", errArguments
	}
	if len(digest) != 64 || strings.ToLower(digest) != digest {
		return "", errArguments
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return "", errArguments
	}
	return digest, nil
}

// Every field is required, including explicit zero amounts and false flags.
// encoding/json alone permits case-insensitive aliases, duplicate keys and null.
func decodeInput(src io.Reader, dst any) error {
	data, err := io.ReadAll(io.LimitReader(src, maxInput+1))
	if err != nil || len(data) > maxInput || !utf8.Valid(data) || !json.Valid(data) {
		return errInput
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return errInput
	}
	fields := make(map[string]bool)
	typ := reflect.TypeOf(dst).Elem()
	for i := range typ.NumField() {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		if name == "" || name == "-" || fields[name] {
			return errInput
		}
		fields[name] = true
	}
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || !fields[name] {
			return errInput
		}
		delete(fields, name)
		value, err := d.Token()
		if err != nil || value == nil {
			return errInput
		}
		if _, nested := value.(json.Delim); nested {
			return errInput
		}
		if s, ok := value.(string); ok && strings.ContainsRune(s, utf8.RuneError) {
			return errInput
		}
	}
	if len(fields) != 0 || json.Unmarshal(data, dst) != nil {
		return errInput
	}
	return nil
}

type quietMySQLLogger struct{}

func (quietMySQLLogger) Print(...any) {}

func databaseConfig(dsn string) (*mysql.Config, error) {
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || strings.TrimSpace(cfg.DBName) == "" {
		return nil, errConfiguration
	}
	// Preserve loc to interpret historical DATETIME values as the writer did.
	cfg.ParseTime = true
	cfg.MultiStatements, cfg.AllowAllFiles, cfg.RejectReadOnly = false, false, false
	cfg.Logger = quietMySQLLogger{}
	for _, duration := range []*time.Duration{&cfg.Timeout, &cfg.ReadTimeout, &cfg.WriteTimeout} {
		if *duration <= 0 || *duration > timeout {
			*duration = timeout
		}
	}
	return cfg, nil
}

type reconcileFunc func(context.Context, *sql.DB, route.ImportReconciliation, string) (route.ImportReconciliationResult, error)

func runWith(args []string, dsn string, input io.Reader, output io.Writer, reconcile reconcileFunc) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	expected, err := parseOptions(args)
	if err != nil {
		return err
	}
	cfg, err := databaseConfig(dsn)
	if err != nil {
		return err
	}
	// A pipe might never deliver EOF. Give stdin the same deadline as SQL,
	// and never start the operation after a timeout.
	var request route.ImportReconciliation
	read := make(chan error, 1)
	go func() { read <- decodeInput(input, &request) }()
	select {
	case err := <-read:
		if err != nil {
			return err
		}
	case <-ctx.Done():
		return errInput
	}

	// OpenDB connects lazily to the selected database. Avoid service bootstrap,
	// implicit database creation and providers. The operation owns the transaction.
	connector, err := mysql.NewConnector(cfg)
	if err != nil || ctx.Err() != nil {
		return errConfiguration
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	defer db.Close()
	report, err := reconcile(ctx, db, request, expected)
	if err != nil {
		return errUnconfirmed
	}
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return errUnconfirmed
	}
	return nil
}

func main() {
	if err := runWith(os.Args[1:], os.Getenv("IMPORT_RECONCILE_MYSQL_DSN"), os.Stdin, os.Stdout, route.ReconcileHistoricalImport); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
