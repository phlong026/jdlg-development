package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
	"service/internal/testmysql"
	"service/model"
)

func TestOutcomeInspectionCommandRejectsWrites(t *testing.T) {
	for _, args := range [][]string{{"--apply"}, {"--kind", "import", "--retry"}, {"--kind", "notice", "--tenant", "a"}, {"--kind", "video", "--id", "v1", "write"}} {
		var out bytes.Buffer
		if err := inspect(args, "private-value", &out); err == nil || strings.Contains(err.Error(), "private-value") || out.Len() != 0 {
			t.Fatal("unsafe command accepted or configuration leaked")
		}
	}
}
func TestOutcomeInspectionCommandMySQL(t *testing.T) {
	const key = "JDLG_TEST_MYSQL_DSN"
	db := testmysql.Open(t, key)
	cfg, err := mysql.ParseDSN(os.Getenv(key))
	if err != nil {
		t.Fatal("bad fixture")
	}
	if err = db.QueryRow("SELECT DATABASE()").Scan(&cfg.DBName); err != nil || !strings.HasPrefix(cfg.DBName, "jdlg_p1_test_") {
		t.Fatal("wrong fixture")
	}
	if err = model.NewAIVideoStudioStore(db).InitTables(); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO ai_video_studio_tasks(id,batch_id,user_id,item_index,status,external_id) VALUES ('v1','b1',9,1,'uncertain','https://private-value')"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err = inspect([]string{"--kind", "video", "--id", "v1"}, cfg.FormatDSN(), &out); err != nil {
		t.Fatal(err)
	}
	var page model.OutcomePage
	if json.Unmarshal(out.Bytes(), &page) != nil || len(page.Items) != 1 || page.Items[0].Action != "verify" || strings.Contains(out.String(), "private-value") {
		t.Fatal("unexpected inspection result")
	}
}
