// image_reconcile imports verified LaoZhang billing rows from stdin.
// It never contacts the image provider or modifies wallets or tasks.
package main

import (
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"service/model"
)

func importCharges(ctx context.Context, in io.Reader, save func(context.Context, string, string, int64) error) error {
	rows := csv.NewReader(in)
	header, err := rows.Read()
	if err != nil || len(header) != 3 || header[0] != "request_id" || header[1] != "model" || header[2] != "usd_micros" {
		return errors.New("账单须使用 request_id,model,usd_micros 三列")
	}
	for i := 2; ; i++ {
		row, err := rows.Read()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("第 %d 条 CSV 记录格式不正确", i)
		}
		micros, err := strconv.ParseInt(row[2], 10, 64)
		if err != nil || micros < 0 || strings.TrimSpace(row[0]) == "" || strings.TrimSpace(row[1]) == "" || strings.TrimSpace(row[0]) != row[0] || strings.TrimSpace(row[1]) != row[1] {
			return fmt.Errorf("第 %d 条记录缺少有效的上游请求 ID、模型或费用", i)
		}
		if err := save(ctx, row[0], row[1], micros); err != nil {
			return fmt.Errorf("第 %d 条记录未能对账，请核实请求 ID、模型、已有金额和数据库状态", i)
		}
	}
}

func main() {
	if len(os.Args) != 2 || os.Args[1] != "-apply" {
		log.Fatal("须明确指定 -apply，并从标准输入传入已核实的账单")
	}
	cfg, err := mysql.ParseDSN(os.Getenv("MYSQL_DSN"))
	if err != nil || cfg.DBName == "" {
		log.Fatal("请在环境中指定已有数据库 MYSQL_DSN")
	}
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		log.Fatal("连接对账数据库失败")
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := importCharges(ctx, os.Stdin, model.NewAITaskModel(db).ReconcileImageAttempt); err != nil {
		log.Fatal(err)
	}
	log.Print("逐笔对账完成")
}
