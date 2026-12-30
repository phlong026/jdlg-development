package component

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cos "github.com/tencentyun/cos-go-sdk-v5"
	"service/config"
	"service/internal/testmysql"
	"service/model"
)

// The worker receives a normal, already charged task. Only remote generation
// and object storage are replaced with loopback HTTP fixtures.
func TestImageDispatchSettlementMySQL(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		count                       int
		wantCalls                   [4]int32
		delivered, attempts, refund int
		status                      string
	}{
		{"mixed", 3, [4]int32{3, 1}, 2, 4, 0, "running"},
		{"rejected_slot", 3, [4]int32{3, 1}, 2, 4, 20, "success"},
		{"unknown", 1, [4]int32{1}, 0, 1, 0, "running"},
		{"chain_three_slots", 3, [4]int32{3, 3, 3}, 3, 9, 0, "success"},
		{"changed_bill", 1, [4]int32{1, 1}, 0, 2, 0, "running"},
		{"async_poll_other_job", 1, [4]int32{1}, 0, 1, 0, "running"},
		{"async_poll_refused", 1, [4]int32{1}, 0, 1, 0, "running"},
		{"async_poll_timeout", 1, [4]int32{1}, 0, 1, 0, "running"},
		{"async_three", 3, [4]int32{3}, 0, 3, 0, "running"},
		{"async_timeout", 1, [4]int32{1}, 0, 1, 0, "running"},
		{"image_conflict", 1, [4]int32{1}, 0, 1, 0, "running"},
		{"accepted_conflict", 1, [4]int32{1}, 0, 1, 0, "running"},
		{"truncated_rejection", 1, [4]int32{1}, 0, 1, 0, "running"},
		{"redirect", 1, [4]int32{1}, 0, 1, 0, "running"},
		{"last_slot", 3, [4]int32{3, 1, 1, 1}, 3, 6, 0, "success"},
		{"native_error_slot", 3, [4]int32{1}, 2, 3, 0, "running"},
		{"native_receipt_fault", 3, [4]int32{1}, 0, 3, 0, "running"},
		{"native_partial", 3, [4]int32{1}, 2, 3, 0, "running"},
		{"native_custom", 3, [4]int32{1}, 2, 3, 0, "running"},
		{"chain", 1, [4]int32{1, 1, 1, 1}, 1, 4, 0, "success"},
		{"receipt_fault", 1, [4]int32{1}, 0, 1, 0, "running"},
		{"reserve_fault", 1, [4]int32{}, 0, 0, 0, "running"},
		{"rejected", 1, [4]int32{1, 1}, 0, 2, 20, "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec("CREATE TABLE users (id BIGINT PRIMARY KEY,stones BIGINT)")
			exec("INSERT INTO users VALUES (1,?)", 1000-20*tc.count)
			tasks := model.NewAITaskModel(db)
			if err := tasks.InitTable(); err != nil {
				t.Fatal(err)
			}
			if err := model.NewStoneRecordModel(db).InitTable(); err != nil {
				t.Fatal(err)
			}
			if tc.name == "native_receipt_fault" {
				exec("ALTER TABLE ai_image_attempts ADD CONSTRAINT reject_middle_slot CHECK (slot<>2 OR finished_at IS NULL)")
			}
			if tc.name == "receipt_fault" {
				exec("CREATE TRIGGER fail_receipt BEFORE UPDATE ON ai_image_attempts FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='receipt fault'")
			}
			if tc.name == "reserve_fault" {
				exec("CREATE TRIGGER fail_reserve BEFORE INSERT ON ai_image_attempts FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='reserve fault'")
			}
			pollCase := strings.HasPrefix(tc.name, "async_poll_")
			var polls atomic.Int32
			var calls [4]atomic.Int32
			img := encodeDrawSourceFixture(t, image.NewRGBA(image.Rect(0, 0, 64, 64)), false)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPut {
					w.WriteHeader(http.StatusOK)
					return
				}
				if pollCase && r.Method == http.MethodGet && r.URL.Path == "/web/job-77" {
					polls.Add(1)
					switch tc.name {
					case "async_poll_other_job":
						fmt.Fprintf(w, `{"id":"job-88","status":"success","url":"http://%s/result.png"}`, r.Host)
					case "async_poll_refused":
						w.WriteHeader(http.StatusTooManyRequests)
						fmt.Fprint(w, `{"error":{"code":"rate_limit_exceeded"}}`)
					case "async_poll_timeout":
						<-r.Context().Done()
					}
					return
				}
				if pollCase && r.URL.Path == "/result.png" {
					t.Error("downloaded output of another provider task")
					w.Header().Set("Content-Type", "image/png")
					w.Write(img)
					return
				}
				route := map[string]int{"/web": 0, "/vip": 1, "/v1beta/models/gemini-3-pro-image-preview:generateContent": 2, "/last": 3}
				i, ok := route[r.URL.Path]
				if !ok || r.Method != http.MethodPost {
					t.Errorf("unexpected generation %s %s", r.Method, r.URL.Path)
					w.WriteHeader(400)
					return
				}
				if i == 3 || strings.HasPrefix(tc.name, "native_") {
					var body struct {
						Count   int    `json:"generate_count"`
						Model   string `json:"model"`
						N       int    `json:"n"`
						Batch   int    `json:"batch_size"`
						Seed    int    `json:"seed"`
						Options struct {
							Max int `json:"max_images"`
						} `json:"sequential_image_generation_options"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if tc.name == "native_custom" && (body.Model != "seedream-4-5-251128" || body.N > 1 || body.Batch > 1 || body.Seed != 77) {
						t.Errorf("custom payload changed billed model or quantity, or lost seed: %+v", body)
					}
					if tc.name == "last_slot" && (body.Count > 1 || body.Options.Max > 1) {
						t.Errorf("replacement requested the original batch: %+v", body)
					}
					if strings.HasPrefix(tc.name, "native_") && body.Options.Max != 3 {
						t.Errorf("native batch was split: %+v", body)
					}
				}
				n := calls[i].Add(1)
				w.Header().Set("X-Request-Id", fmt.Sprintf("provider-%d-%d", i, n))
				switch {
				case i == 0 && (tc.name == "unknown" || tc.name == "mixed" && n == 2):
					panic(http.ErrAbortHandler)
				case i == 0 && tc.name == "native_receipt_fault":
					w.WriteHeader(http.StatusTooManyRequests)
					fmt.Fprint(w, `{"error":{"code":"rate_limit_exceeded"}}`)
					return
				case i == 0 && tc.name == "native_error_slot":
					data := base64.StdEncoding.EncodeToString(img)
					fmt.Fprintf(w, `{"data":[{"b64_json":"%s"},{"error":"rejected","b64_json":"%s"},{"b64_json":"%s"}]}`, data, data, data)
					return
				case i == 0 && strings.HasPrefix(tc.name, "native_"):
					data := base64.StdEncoding.EncodeToString(img)
					fmt.Fprintf(w, `{"data":[{"b64_json":"%s"},{"b64_json":"%s"}]}`, data, data)
					return
				case i == 0 && tc.name == "image_conflict":
					w.WriteHeader(http.StatusServiceUnavailable)
					fmt.Fprint(w, `{"error":{"code":"model_not_available"},"url":"https://example.test/output"}`)
					return
				case i == 0 && tc.name == "accepted_conflict":
					w.WriteHeader(503)
					fmt.Fprint(w, `{"external_task_id":"already-created","error":{"code":"model_not_available"}}`)
					return
				case i == 0 && pollCase:
					fmt.Fprint(w, `{"id":"job-77","status":"pending"}`)
					return
				case i == 0 && tc.name == "async_three":
					fmt.Fprintf(w, `{"id":"job-%d","status":"timeout"}`, n)
					return
				case i == 0 && tc.name == "async_timeout":
					fmt.Fprint(w, `{"id":"job-77","status":"timeout"}`)
					return
				case i == 0 && tc.name == "truncated_rejection":
					w.Header().Set("Content-Length", "256")
					w.WriteHeader(429)
					fmt.Fprint(w, `{"error":{"code":"rate_limit_exceeded"}}`)
					return
				case i == 0 && tc.name == "redirect":
					http.Redirect(w, r, "/vip", http.StatusTemporaryRedirect)
					return
				case i == 0 && (n == 1 || tc.name == "chain_three_slots"):
					w.WriteHeader(429)
					fmt.Fprint(w, `{"error":{"code":"rate_limit_exceeded"}}`)
					return
				case (tc.name == "chain" || tc.name == "last_slot") && i > 0 && i < 3 || i == 1 && (tc.name == "changed_bill" || tc.name == "chain_three_slots"):
					if tc.name == "changed_bill" {
						if err := tasks.ReconcileImageAttempt(t.Context(), "provider-0-1", config.LaoZhangConfiguredWebImageModel, 30017); err != nil {
							t.Errorf("reconcile: %v", err)
						}
					}
					w.WriteHeader(503)
					fmt.Fprint(w, `{"error":{"code":"model_not_available"}}`)
					return
				case i == 1 && (tc.name == "rejected_slot" || tc.name == "rejected"):
					w.WriteHeader(400)
					fmt.Fprint(w, `{"error":{"code":"invalid_request"}}`)
					return
				}
				w.Header().Set("Content-Type", "image/png")
				w.Write(img)
			}))
			defer server.Close()
			u, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			client := cos.NewClient(&cos.BaseURL{BucketURL: u}, server.Client())
			client.Conf.EnableCRC = false
			cfg := &config.Config{AI: config.AIConfig{LaoZhangConfiguredChain: true, LaoZhangImageModel: config.LaoZhangConfiguredWebImageModel}, COS: config.COSConfig{Domain: server.URL}}
			pool := &RequestPool{cfg: cfg, cosClient: client, running: true, taskQueue: make(chan *aiTaskWrapper, 1)}
			proc := NewAITaskProcessor(tasks, nil, nil, nil, nil, nil, nil, pool, cfg)
			task := &model.AITask{TaskNo: strings.Repeat("d", 32), UserID: 1, Scene: "ai_draw_multi", RequestPayload: fmt.Sprintf(`{"prompt":"villa","generate_count":%d}`, tc.count), Status: "processing", StonesUsed: int64(20 * tc.count)}
			if err := tasks.Create(task); err != nil {
				t.Fatal(err)
			}
			if err := proc.submitTask(task); err != nil || len(pool.taskQueue) != 1 {
				t.Fatal("submit", err)
			}
			work := <-pool.taskQueue
			defer work.taskCtx.Cancel()
			// Preserve the actual main-branch templates, protocol choices and VIP order.
			if len(work.taskCtx.FallbackConfigs) != 3 {
				t.Fatal("configured fallback chain changed")
			}
			routes := append([]*AIAPIConfigData{work.taskCtx.APIConfig}, work.taskCtx.FallbackConfigs...)
			for i, path := range []string{"/web", "/vip", "/v1beta/models/gemini-3-pro-image-preview:generateContent", "/last"} {
				routes[i].APIEndpoint = server.URL + path
				routes[i].APIKey = ""
			}
			if strings.HasPrefix(tc.name, "native_") {
				work.taskCtx.APIConfig = cloneAIAPIConfigData(routes[3])
				work.taskCtx.APIConfig.APIEndpoint = server.URL + "/web"
			}
			if tc.name == "native_custom" {
				work.taskCtx.APIConfig.ProviderCode = "seedream"
				work.taskCtx.APIConfig.ProtocolType = "sync"
				work.taskCtx.Payload["model"] = "another-model"
				work.taskCtx.Payload["n"] = 9
				work.taskCtx.Payload["batch_size"] = 9
				work.taskCtx.Payload["seed"] = 77
			}
			if pollCase || tc.name == "async_timeout" || tc.name == "async_three" {
				work.taskCtx.APIConfig.ProtocolType = "toapis_async"
				work.taskCtx.APIConfig.ProviderCode = "toapis"
			}
			result := pool.executeAITask(work.taskCtx)
			work.callback(result)
			work.callback(result)
			if tc.status == "running" {
				work.callback(&AITaskResult{TaskNo: task.TaskNo, Error: "late failure"})
			}
			if pollCase && polls.Load() != 1 {
				t.Errorf("got %d polls, want 1", polls.Load())
			}
			for i, c := range tc.wantCalls {
				if calls[i].Load() != c {
					t.Errorf("route %d calls=%d want=%d", i, calls[i].Load(), c)
				}
			}
			if len(result.ResultURLs) != tc.delivered || result.Success != (tc.delivered > 0) {
				t.Errorf("success=%v delivered=%d", result.Success, len(result.ResultURLs))
			}
			row, err := tasks.GetByTaskNo(task.TaskNo)
			if err != nil {
				t.Fatal(err)
			}
			var payload struct {
				Settlement string   `json:"settlement_status"`
				Code       string   `json:"error_code"`
				Generated  int      `json:"generated_count"`
				Refund     int      `json:"refunded_stones"`
				Images     []string `json:"images"`
				Pending    []int    `json:"pending_image_slots"`
			}
			if err := json.Unmarshal([]byte(row.GetResultPayload()), &payload); err != nil {
				t.Fatal(err)
			}
			if row.Status != tc.status || payload.Generated != tc.delivered || len(payload.Images) != tc.delivered || payload.Refund != tc.refund || int(row.StonesUsed) != 20*tc.count-tc.refund {
				t.Errorf("status=%s generated=%d images=%d refund=%d stones=%d", row.Status, payload.Generated, len(payload.Images), payload.Refund, row.StonesUsed)
			}
			if tc.name == "native_error_slot" && (len(payload.Pending) != 1 || payload.Pending[0] != 2) {
				t.Fatalf("lost conflicted second slot: %v", payload.Pending)
			}
			wantPending := 1
			if tc.name == "async_three" || tc.name == "native_receipt_fault" {
				wantPending = 3
			}
			if tc.status == "running" && (payload.Settlement != "uncertain" || payload.Code != "provider_outcome_unknown" || len(payload.Pending) != wantPending) {
				t.Errorf("unknown outcome was not retained: status=%s code=%s pending=%v", payload.Settlement, payload.Code, payload.Pending)
			}
			receipts, err := tasks.ImageAttempts(t.Context(), task.TaskNo)
			if err != nil || len(receipts) != tc.attempts {
				t.Errorf("attempts=%d want=%d err=%v", len(receipts), tc.attempts, err)
			}
			if tc.name == "native_receipt_fault" {
				for _, r := range receipts {
					if r.State != "pending" || r.RequestID != "" || r.Reconciled || r.BatchSlots == nil || *r.BatchSlots != 7 {
						t.Fatal("a partial native rejection was committed")
					}
				}
			}
			if tc.name == "native_partial" || tc.name == "native_custom" {
				if len(receipts) != 3 || receipts[0].RequestID != "provider-0-1" {
					t.Fatal("native batch is missing the provider receipt")
				}
				const micros = 67123
				for i := 0; i < 2; i++ {
					if err := tasks.ReconcileImageAttempt(t.Context(), "provider-0-1", receipts[0].Model, micros); err != nil {
						t.Fatal(err)
					}
				}
				report, err := tasks.ImageSpendSince(t.Context(), time.Now().Add(-time.Hour))
				if err != nil || report.Attempts != 3 || report.Reconciled != 3 || report.ActualUSD == nil || *report.ActualUSD != .067123 {
					t.Errorf("one bill must cover three slots exactly once: %+v, err=%v", report, err)
				}
			}
			if tc.name == "last_slot" && row.APICost.Int64 != 50 {
				t.Errorf("expected two web images and one Seedream image, cost=%d", row.APICost.Int64)
			}
			if tc.name == "mixed" && len(receipts) == 4 {
				var retrySlot, originalSlot, unknownSlot int
				for _, r := range receipts {
					switch {
					case r.Attempt == 2:
						retrySlot = r.Slot
					case r.HTTPStatus == 429:
						originalSlot = r.Slot
					case r.State == "pending":
						unknownSlot = r.Slot
					}
				}
				if retrySlot == 0 || retrySlot != originalSlot || len(payload.Pending) != 1 || unknownSlot != payload.Pending[0] || row.APICost.Int64 != 40 {
					t.Errorf("wrong slots or cost: retry=%d original=%d pending=%d persisted=%v cost=%d", retrySlot, originalSlot, unknownSlot, payload.Pending, row.APICost.Int64)
				}
			}
			if tc.status == "running" {
				page, err := model.InspectExternalOutcomes(t.Context(), db, model.OutcomeQuery{Kind: "draw", ID: task.TaskNo, Limit: 1})
				if err != nil || len(page.Items) != 1 || page.Items[0].Action != "verify" {
					t.Fatalf("not available for review: %+v %v", page, err)
				}
				if tc.name == "async_three" && strings.Join(page.Items[0].Upstream, ",") != "job-1,job-2,job-3" {
					t.Errorf("not all accepted IDs remained reviewable: %+v", page)
				}
				if (pollCase || tc.name == "async_timeout") && (len(page.Items[0].Upstream) != 1 || page.Items[0].Upstream[0] != "job-77") {
					t.Errorf("accepted ID lost: %+v", page)
				}
			}
			var balance, refunds, total int
			if err := db.QueryRow("SELECT stones FROM users WHERE id=1").Scan(&balance); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRow("SELECT COUNT(*),COALESCE(SUM(amount),0) FROM stone_records WHERE type='task'").Scan(&refunds, &total); err != nil {
				t.Fatal(err)
			}
			if balance != 1000-20*tc.count+tc.refund || total != tc.refund || refunds != min(tc.refund, 1) {
				t.Errorf("balance=%d refunds=%d total=%d", balance, refunds, total)
			}
			if err := proc.submitTask(task); err != nil || len(pool.taskQueue) != 0 {
				t.Errorf("redelivered after restart: queue=%d err=%v", len(pool.taskQueue), err)
			}
			if _, err := model.NewAIDrawStore(db).BeginDispatch(t.Context(), task.TaskNo); err == nil {
				t.Error("duplicate dispatch accepted")
			}
		})
	}
}

func TestImageSeedreamDispatchFields(t *testing.T) {
	cfg := &AIAPIConfigData{TaskType: "ai_draw", ProviderCode: "seedream", ProtocolType: "sync", BodyTemplate: getLaoZhangSeedreamDrawBodyTemplate(false)}
	task := &AITaskContext{TaskType: "ai_draw", APIConfig: cfg, Payload: map[string]any{
		"model": "other", "N": 9, "batch_size": 9, "generate_count": 1, "seed": 77, "sequential_image_generation": "auto", "sequential_image_generation_options": map[string]any{"max_images": 9},
	}}
	pool := &RequestPool{}
	body, err := pool.buildRequestBody(task)
	if err != nil || body["model"] != resolveConfiguredModel(cfg) || body["N"] != nil || body["batch_size"] != nil || body["generate_count"] != nil ||
		body["sequential_image_generation"] != "disabled" || body["sequential_image_generation_options"] != nil || body["seed"] != 77 {
		t.Errorf("single request must preserve selected model, one image and custom seed: %v", err)
	}
	cfg.APIKeyLocation, cfg.APIKeyName, cfg.APIKey = "body", "model", "fixture"
	if _, err := pool.buildRequestBody(task); err == nil {
		t.Error("provider credential would replace the billed model")
	}
	cfg.APIKeyName = "custom_key"
	if _, err := pool.buildRequestBody(task); err != nil {
		t.Error("rejected an independent provider credential")
	}
}
