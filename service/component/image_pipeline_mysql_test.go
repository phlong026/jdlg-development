package component

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	cos "github.com/tencentyun/cos-go-sdk-v5"
	"service/config"
	"service/model"
)

// Exercise the real queue, HTTP transport, COS client, MySQL fence and refund.
// The two upstream endpoints are local fixtures, with no billable traffic.
func TestImagePipelineMySQLPartialDelivery(t *testing.T) {
	t.Run("legacy_database_and_cache", func(t *testing.T) { testFixedImagePipeline(t, true, true) })
	t.Run("lost_response", func(t *testing.T) { testFixedImagePipeline(t, true, false) })
	t.Run("confirmed_rejection", func(t *testing.T) { testFixedImagePipeline(t, false, false) })
}

func testFixedImagePipeline(t *testing.T, unknown, legacy bool) {
	t.Cleanup(func() { config.Init() })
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
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Method != http.MethodPost || body["model"] != "gpt-image-2.5-web" || body["n"] != float64(1) || body["quality"] != nil || body["tools"] != nil || body["image_route_policy"] != nil {
				t.Error("unexpected fixed dispatch body")
			}
			n := first.Add(1)
			if n == 1 {
				if unknown {
					panic(http.ErrAbortHandler)
				}
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":{"code":"invalid_input"}}`)
				return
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
	t.Setenv("LAOZHANG_IMAGE_BASE_URL", "")
	t.Setenv("LAOZHANG_API_KEY", "test-key")
	t.Setenv("LAOZHANG_IMAGE_ROUTE_POLICY", "")
	t.Setenv("LAOZHANG_IMAGE_MODEL", "gpt-image-2.6-web")
	t.Setenv("LAOZHANG_IMAGE_2K_SECONDARY", "gpt-image-2.5-sunburst-vip")
	cfg := config.Init()
	cfg.COS.Domain = s.URL
	pool := &RequestPool{cfg: cfg, cosClient: client, running: true, taskQueue: make(chan *aiTaskWrapper, 1)}
	var provider *model.AIAPIConfigModel
	if legacy {
		redisFixture := miniredis.RunT(t)
		cache := redis.NewClient(&redis.Options{Addr: redisFixture.Addr()})
		defer cache.Close()
		provider = model.NewAIAPIConfigModel(db, cache)
		if err := provider.InitTable(); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO ai_api_config (task_type,provider_code,api_endpoint,method,is_active,api_key,body_template)
            VALUES ('ai_draw','gpt-image-2-vip','https://api2.laozhang.ai/v1/images/generations','POST',1,'stale-fixture','{"model":"gpt-image-2.6-web","n":3}')`); err != nil {
			t.Fatal(err)
		}
		if err := provider.InitDefaultConfigs(""); err != nil {
			t.Fatal(err)
		}
		loaded, err := provider.GetByTaskType("ai_draw")
		if err != nil || loaded.ProviderCode != "gpt-image-2-vip" || loaded.APIKey != "stale-fixture" {
			t.Fatal("legacy provider fixture was overwritten")
		}
	}
	proc := NewAITaskProcessor(tasks, provider, nil, nil, nil, nil, nil, pool, cfg)
	task := &model.AITask{TaskNo: strings.Repeat("c", 32), UserID: 1, Scene: "ai_draw_multi", RequestPayload: `{"prompt":"villa","quality":"hd","generate_count":3,"image_route_policy":"configured","model":"gpt-image-2.6-web","tools":["extra"],"n":3}`, Status: "processing", StonesUsed: 60}
	if err := tasks.Create(task); err != nil {
		t.Fatal(err)
	}
	if err := proc.submitTask(task); err != nil {
		t.Fatal(err)
	}
	job := <-pool.taskQueue
	plan := job.taskCtx
	if plan.APIConfig.APIKey != "test-key" || len(plan.FallbackConfigs) != 0 || resolveConfiguredModel(plan.APIConfig) != "gpt-image-2.5-web" {
		t.Fatal("2K must use only Web 2.5")
	}
	path, err := url.Parse(plan.APIConfig.APIEndpoint)
	if err != nil {
		t.Fatal(err)
	}
	plan.APIConfig.APIEndpoint = s.URL + path.Path
	result := pool.executeAITask(plan)
	job.callback(result)
	job.callback(result)
	if first.Load() != 3 || second.Load() != 0 || !result.Success || result.ImagePending != unknown || len(result.ResultURLs) != 1 {
		t.Fatalf("primary=%d secondary=%d delivered=%d pending=%v", first.Load(), second.Load(), len(result.ResultURLs), result.ImagePending)
	}
	stored, err := tasks.GetByTaskNo(task.TaskNo)
	wantStatus, wantStones, wantRefunds, wantTotal := "success", int64(20), 1, 40
	if unknown {
		wantStatus, wantStones, wantRefunds, wantTotal = "running", 60, 0, 0
	}
	if err != nil || stored.Status != wantStatus || stored.StonesUsed != wantStones || stored.APICost.Int64 != 20 || !strings.Contains(stored.GetResultPayload(), `"image_models":["gpt-image-2.5-web"]`) || strings.Contains(stored.GetResultPayload(), `"image_review_pending":true`) != unknown {
		t.Fatalf("settlement did not preserve the delivered slot and partial refund: %v %+v", err, stored)
	}
	rows, err := tasks.ImageAttempts(context.Background(), task.TaskNo)
	if err != nil || len(rows) != 3 || !model.ImageRetryBlocked(rows) {
		t.Fatalf("attempt ledger=%+v err=%v", rows, err)
	}
	states := map[string]int{}
	for _, row := range rows {
		if row.Model != "gpt-image-2.5-web" || row.Attempt != 1 || row.Quality != "2K" || row.RequestedSize == "" {
			t.Errorf("unexpected receipt %+v", row)
		}
		states[row.State]++
	}
	if states["delivered"] != 1 || unknown && (states["pending"] != 1 || states["unbilled"] != 1) || !unknown && states["unbilled"] != 2 {
		t.Fatalf("unexpected receipt states: %v", states)
	}
	var refunds, total int
	if err := db.QueryRow("SELECT COUNT(*),COALESCE(SUM(amount),0) FROM stone_records WHERE type='task'").Scan(&refunds, &total); err != nil || refunds != wantRefunds || total != wantTotal {
		t.Fatalf("refund count=%d total=%d err=%v", refunds, total, err)
	}
	if err := proc.submitTask(task); err != nil || len(pool.taskQueue) != 0 {
		t.Fatal("settled job was replayed")
	}
}
