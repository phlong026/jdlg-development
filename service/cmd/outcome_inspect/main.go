// outcome_inspect reads a single page from existing business tables.
// It does not load app configuration, initialize schema or start workers.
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
	"time"

	"github.com/go-sql-driver/mysql"
	"service/model"
)

type quietLogger struct{}

func (quietLogger) Print(...any) {}

func inspect(args []string, dsn string, out io.Writer) error {
	flags := flag.NewFlagSet("outcome_inspect", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var q model.OutcomeQuery
	flags.StringVar(&q.Kind, "kind", "", "draw, video, notice or import")
	flags.StringVar(&q.Tenant, "tenant", "", "required for notice and import only")
	flags.StringVar(&q.ID, "id", "", "exact request ID, including completed requests")
	flags.StringVar(&q.After, "after", "", "last request ID on the previous page")
	flags.IntVar(&q.Limit, "limit", 50, "page size, 1..100")
	if flags.Parse(args) != nil || flags.NArg() != 0 || q.Kind == "" {
		return errors.New("参数无效。请指定 --kind，按需提供 --tenant、--id 或 --after 和 --limit")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || cfg.DBName == "" {
		return errors.New("请用 OUTCOME_READ_DSN 指定已有数据库的只读账号")
	}
	const timeout = 15 * time.Second
	cfg.Logger = quietLogger{}
	cfg.AllowAllFiles, cfg.MultiStatements = false, false
	cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout = timeout, timeout, timeout
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return errors.New("无法打开只读连接")
	}
	db := sql.OpenDB(connector)
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	page, err := model.InspectExternalOutcomes(ctx, db, q)
	if err != nil {
		return errors.New("核对失败，请检查请求范围、只读权限和表结构")
	}
	return json.NewEncoder(out).Encode(page)
}
func main() {
	if err := inspect(os.Args[1:], os.Getenv("OUTCOME_READ_DSN"), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
