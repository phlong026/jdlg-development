package component

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"service/config"
	"service/internal/testmysql"
	"service/model"
)

func TestAIProviderStateBeforeDispatchMySQL(t *testing.T) {
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	for _, scene := range []string{"ai_draw_single", "ai_chat_single"} {
		for _, phase := range []string{"no_rows", "enabled", "disabled", "queued_then_disabled", "read_failed"} {
			t.Run(scene+"/"+phase, func(t *testing.T) {
				db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
				exec := func(q string, args ...any) {
					t.Helper()
					if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
						t.Fatal(err)
					}
				}
				exec("CREATE TABLE users (id BIGINT PRIMARY KEY,stones BIGINT)")
				exec("INSERT INTO users VALUES (1,980)")
				tasks := model.NewAITaskModel(db)
				if err := tasks.InitTable(); err != nil {
					t.Fatal(err)
				}
				if err := model.NewStoneRecordModel(db).InitTable(); err != nil {
					t.Fatal(err)
				}
				cache := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
				defer cache.Close()
				providers := model.NewAIAPIConfigModel(db, cache)
				if err := providers.InitTable(); err != nil {
					t.Fatal(err)
				}
				if phase != "no_rows" {
					if err := providers.InitDefaultConfigs(""); err != nil {
						t.Fatal(err)
					}
				}
				if phase == "disabled" {
					exec("UPDATE ai_api_config SET is_active=0")
				}
				if phase == "read_failed" {
					exec("RENAME TABLE ai_api_config TO unavailable_providers")
				}
				var calls atomic.Int32
				http.DefaultTransport = agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
					calls.Add(1)
					return agentDrawHTTPResponse(400, []byte(`{"error":"invalid input"}`)), nil
				})
				cfg := &config.Config{AI: config.AIConfig{LaoZhangAPIKey: "unit-test"}}
				pool := &RequestPool{cfg: cfg, running: true, taskQueue: make(chan *aiTaskWrapper, 1)}
				proc := NewAITaskProcessor(tasks, providers, nil, nil, nil, nil, nil, pool, cfg)
				task := &model.AITask{TaskNo: strings.Repeat("a", 32), UserID: 1, Scene: scene, RequestPayload: `{"prompt":"test","generate_count":1}`, Status: "processing", StonesUsed: 20}
				if err := tasks.Create(task); err != nil {
					t.Fatal(err)
				}
				if err := proc.submitTask(task); err != nil {
					t.Fatal(err)
				}
				if phase == "queued_then_disabled" {
					if len(pool.taskQueue) != 1 {
						t.Fatal("active provider should accept the job")
					}
					exec("UPDATE ai_api_config SET is_active=0")
				}
				if len(pool.taskQueue) > 0 {
					work := <-pool.taskQueue
					defer work.taskCtx.Cancel()
					result := pool.executeAITask(work.taskCtx)
					work.callback(result)
					work.callback(result)
				}
				var want int32
				if phase == "no_rows" || phase == "enabled" {
					want = 1
				}
				if n := calls.Load(); n != want {
					t.Errorf("got %d billable requests, want %d", n, want)
				}
				if want == 0 {
					rows, err := tasks.ImageAttempts(t.Context(), task.TaskNo)
					if err != nil || len(rows) != 0 {
						t.Errorf("unexpected receipt after blocked dispatch: %d, %v", len(rows), err)
					}
				}
				var balance, refunds int64
				if err := db.QueryRow("SELECT stones,(SELECT COUNT(*) FROM stone_records WHERE type='task') FROM users WHERE id=1").Scan(&balance, &refunds); err != nil {
					t.Fatal(err)
				}
				if balance != 1000 || refunds != 1 {
					t.Errorf("balance=%d refunds=%d", balance, refunds)
				}
			})
		}
	}
}

func TestAgentDrawDisabledWhileQueuedMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	providers := model.NewAIAPIConfigModel(db, nil)
	if err := providers.InitTable(); err != nil {
		t.Fatal(err)
	}
	if err := providers.InitDefaultConfigs(""); err != nil {
		t.Fatal(err)
	}
	pool, initial, _ := agentDrawFixture(t)
	initial.agentTask.RequestPayload = `{"prompt":"design","quality":"uhd"}`
	repo := &agentDrawRepositoryFixture{task: initial.agentTask}
	pool.running, pool.taskQueue = true, make(chan *aiTaskWrapper, 1)
	pool.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(*http.Request) (*http.Response, error) {
		t.Fatal("disabled 4K generation reached the provider")
		return nil, nil
	})}
	proc := &AITaskProcessor{drawService: NewAIDrawService(repo), requestPool: pool, apiConfigModel: providers, cfg: &config.Config{AI: config.AIConfig{LaoZhangAPIKey: "fixture"}}}
	if err := proc.submitTask(&repo.task.AITask); err != nil || len(pool.taskQueue) != 1 {
		t.Fatalf("initial dispatch missing: %v", err)
	}
	work := <-pool.taskQueue
	defer work.taskCtx.Cancel()
	if _, err := db.Exec("UPDATE ai_api_config SET is_active=0 WHERE task_type='ai_draw'"); err != nil {
		t.Fatal(err)
	}
	work.callback(pool.executeAITask(work.taskCtx))
	if repo.dispatches != 0 || len(repo.settlements) != 1 || !repo.settlements[0].PreDispatchFailure || repo.settlements[0].Status != "failed" {
		t.Fatal("disabled job spent the Agent dispatch fence")
	}
}
