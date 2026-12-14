package component

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	cos "github.com/tencentyun/cos-go-sdk-v5"
	"service/config"
	"service/model"
)

// Exercise the real queue, HTTP transport, COS client, MySQL fence and refund.
// The two upstream endpoints are local fixtures, with no billable traffic.
func TestImagePipelineMySQLPartialDelivery(t *testing.T) {
	dsn := os.Getenv("AGENT_MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable AGENT_MYSQL_TEST_DSN")
	}
	conf, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal("invalid test DSN")
	}
	host, _, err := net.SplitHostPort(conf.Addr)
	if err != nil || host != "127.0.0.1" || conf.Net != "tcp" || !strings.HasPrefix(conf.DBName, "jdlg_agent_test") {
		t.Fatal("unsafe image fixture DSN")
	}
	conf.DBName = ""
	admin, err := sql.Open("mysql", conf.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	conf.DBName = "jdlg_agent_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec("CREATE DATABASE " + conf.DBName + " CHARACTER SET utf8mb4"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := admin.Exec("DROP DATABASE " + conf.DBName); err != nil {
			t.Error(err)
		}
	}()
	conf.ParseTime = true
	db, err := sql.Open("mysql", conf.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range []string{"CREATE TABLE users(id BIGINT PRIMARY KEY, stones BIGINT)", "INSERT INTO users VALUES (1,940)"} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	tasks := model.NewAITaskModel(db)
	if err := tasks.InitTable(); err != nil {
		t.Fatal(err)
	}
	if err := model.NewStoneRecordModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	var first, second atomic.Int32
	img := agentDrawPNG(t, 128)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PUT" {
			w.WriteHeader(200)
			return
		}
		switch r.URL.Path {
		case "/v1/images/generations":
			n := first.Add(1)
			if n == 1 {
				panic(http.ErrAbortHandler)
			}
			w.Header().Set("X-Request-ID", fmt.Sprintf("req%d", n))
			if n == 2 {
				w.WriteHeader(429)
				fmt.Fprint(w, `{"error":{"code":"rate_limit_exceeded"}}`)
				return
			}
		case "/v1beta/models/gemini-nano-banana-3:generateContent":
			second.Add(1)
			w.Header().Set("X-Request-ID", "secondary")
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Write(img)
	}))
	defer s.Close()
	u, _ := url.Parse(s.URL)
	client := cos.NewClient(&cos.BaseURL{BucketURL: u}, s.Client())
	client.Conf.EnableCRC = false
	cfg := &config.Config{AI: config.AIConfig{LaoZhangAPIKey: "test-key"}, COS: config.COSConfig{Domain: s.URL}}
	pool := &RequestPool{cfg: cfg, cosClient: client, running: true, taskQueue: make(chan *aiTaskWrapper, 1)}
	proc := NewAITaskProcessor(tasks, nil, nil, nil, nil, nil, nil, pool, cfg)
	task := &model.AITask{TaskNo: strings.Repeat("c", 32), UserID: 1, Scene: "ai_draw_multi", RequestPayload: `{"prompt":"villa","quality":"hd","generate_count":3}`, Status: "processing", StonesUsed: 60}
	if err := tasks.Create(task); err != nil {
		t.Fatal(err)
	}
	if err := proc.submitTask(task); err != nil {
		t.Fatal(err)
	}
	job := <-pool.taskQueue
	plan := job.taskCtx
	if len(plan.FallbackConfigs) != 1 {
		t.Fatal("wrong fallback chain")
	}
	for _, provider := range []*AIAPIConfigData{plan.APIConfig, plan.FallbackConfigs[0]} {
		path, err := url.Parse(provider.APIEndpoint)
		if err != nil {
			t.Fatal(err)
		}
		provider.APIEndpoint = s.URL + path.Path
	}
	result := pool.executeAITask(plan)
	job.callback(result)
	job.callback(result)
	if first.Load() != 3 || second.Load() != 1 || !result.Success || !result.ImagePending || len(result.ResultURLs) != 2 {
		t.Fatalf("primary=%d secondary=%d delivered=%d pending=%v", first.Load(), second.Load(), len(result.ResultURLs), result.ImagePending)
	}
	stored, err := tasks.GetByTaskNo(task.TaskNo)
	if err != nil || stored.Status != "success" || stored.StonesUsed != 40 || stored.APICost.Int64 != 43 || !strings.Contains(stored.GetResultPayload(), `"image_models"`) {
		t.Fatalf("settlement did not preserve both models and partial refund: %v %+v", err, stored)
	}
	rows, err := tasks.ImageAttempts(context.Background(), task.TaskNo)
	if err != nil || len(rows) != 4 || !model.ImageRetryBlocked(rows) {
		t.Fatalf("attempt ledger=%+v err=%v", rows, err)
	}
	var refunds, total int
	if err := db.QueryRow("SELECT COUNT(*),SUM(amount) FROM stone_records WHERE type='task'").Scan(&refunds, &total); err != nil || refunds != 1 || total != 20 {
		t.Fatalf("refund count=%d total=%d err=%v", refunds, total, err)
	}
	if err := proc.submitTask(task); err != nil || len(pool.taskQueue) != 0 {
		t.Fatal("settled job was replayed")
	}
}
