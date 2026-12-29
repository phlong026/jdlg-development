package component

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	cos "github.com/tencentyun/cos-go-sdk-v5"
	"service/config"
	"service/internal/testmysql"
	"service/model"
)

// Exercise the real price freeze, debit, queue, provider POST, save and
// settlement. Only provider and COS traffic terminate at the loopback server.
func TestImageQuoteMatchesProviderAndDeliveryMySQL(t *testing.T) {
	for _, tc := range []struct {
		name, kind   string
		count, batch any
		quote, posts int
		surplus, gap bool
	}{
		{"text_conflict", "text", 2, 9, 2, 1, false, false},
		{"image_conflict", "image", 1, 3, 1, 1, false, false},
		{"legacy_equal", "image", 2, "2", 2, 1, false, false},
		{"missing_count", "text", nil, 9, 1, 1, false, false},
		{"missing_batch", "image", 3, nil, 3, 1, false, false},
		{"capped_count", "image", 9, 9, 3, 1, false, false},
		{"queued_mutation", "text", 2, nil, 2, 1, false, false},
		{"stale_node", "text", 2, nil, 2, 1, false, false},
		{"runninghub_extra", "text", 2, nil, 2, 1, true, false},
		{"runninghub_gap", "image", 3, nil, 3, 1, false, true},
		{"native_extra", "seedream", 2, nil, 2, 1, true, false},
		{"native_gap_and_extra", "seedream", 3, nil, 3, 1, true, true},
		{"single_extra", "generic", 1, nil, 1, 1, true, false},
		{"gemini_extra", "gemini", 1, nil, 1, 1, true, false},
		{"gemini_thought_only", "gemini", 1, nil, 1, 1, false, false},
		{"parallel_extra", "generic", 3, nil, 3, 3, true, false},
		{"async_seedream", "async", 3, nil, 3, 3, false, false},
		{"async_extra", "async", 2, nil, 2, 2, true, false},
		{"async_gap_and_extra", "async", 2, nil, 2, 2, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
			for _, q := range []string{"CREATE TABLE users(id BIGINT PRIMARY KEY,stones BIGINT)", "INSERT INTO users VALUES(1,1000)"} {
				if _, err := db.ExecContext(t.Context(), q); err != nil {
					t.Fatal(err)
				}
			}
			tasks := model.NewAITaskModel(db)
			for _, setup := range []func() error{tasks.InitTable, model.NewStoneRecordModel(db).InitTable, model.NewUserOrderModel(db).InitTable, model.NewAIPricingModel(db, nil).InitTable} {
				if err := setup(); err != nil {
					t.Fatal(err)
				}
			}
			scene := "ai_draw_multi"
			payload := map[string]any{"prompt": "render", "model": "untrusted"}
			if tc.kind == "text" || tc.kind == "image" {
				scene = "new_minnan_tool_" + tc.kind + "_to_image"
			}
			if tc.kind == "image" {
				payload["original_image_url"] = "openapi/original.png"
				payload["reference_image_url"] = "openapi/reference.jpg"
			}
			if tc.count != nil {
				payload["generate_count"] = tc.count
			}
			if tc.batch != nil {
				payload["batch_size"] = tc.batch
			}
			var calls, extraDownloads atomic.Int32
			img := encodeDrawSourceFixture(t, image.NewRGBA(image.Rect(0, 0, 64, 64)), false)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodPut:
					w.WriteHeader(200)
					return
				case http.MethodGet:
					if r.URL.Path == "/extra.png" {
						extraDownloads.Add(1)
					}
					w.Header().Set("Content-Type", "image/png")
					w.Write(img)
					return
				case http.MethodPost:
				default:
					t.Error("unexpected provider method")
					w.WriteHeader(400)
					return
				}
				n := calls.Add(1)
				w.Header().Set("X-Request-Id", fmt.Sprintf("fixture-%d", n))
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				running := tc.kind == "text" || tc.kind == "image"
				if running {
					nodes, _ := body["nodeInfoList"].([]any)
					fields := map[string]any{}
					for _, raw := range nodes {
						node := raw.(map[string]any)
						fields[fmt.Sprint(node["nodeId"], "/", node["fieldName"])] = node["fieldValue"]
					}
					id := "12"
					if tc.kind == "image" {
						id = "111"
						if fields["76/image"] != "openapi/original.png" || fields["118/image"] != "openapi/reference.jpg" {
							t.Error("media references changed")
						}
					}
					if fields[id+"/batch_size"] != strconv.Itoa(tc.quote) || fields["900/style"] != "keep" {
						t.Errorf("node %s quantity=%v, charged=%d, custom=%v", id, fields[id+"/batch_size"], tc.quote, fields["900/style"])
					}
				} else if tc.kind == "async" && (body["sequential_image_generation"] == "auto" || body["n"] != float64(1)) {
					t.Error("async slot requested its own batch")
				}
				count := tc.quote
				if tc.posts > 1 {
					count = 1
				}
				var images []any
				for i := 0; i < count; i++ {
					if tc.gap && (i == 1 || tc.kind == "async" && n == 1) {
						images = append(images, map[string]any{})
						continue
					}
					images = append(images, map[string]any{"url": fmt.Sprintf("http://%s/slot-%d.png", r.Host, i+1)})
				}
				if tc.surplus && n == 1 {
					images = append(images, map[string]any{"url": "http://" + r.Host + "/extra.png"})
				}
				out := map[string]any{"data": images}
				if running {
					out = map[string]any{"taskId": "run-77", "status": "SUCCESS", "results": images}
				}
				if tc.kind == "async" {
					out["id"] = fmt.Sprintf("job-%d", n)
					out["status"] = "success"
				}
				if tc.kind == "gemini" {
					parts := []any{
						map[string]any{"thought": true, "inlineData": map[string]any{"data": "draft"}},
						map[string]any{"text": "explanation"},
						map[string]any{"inlineData": map[string]any{"data": base64.StdEncoding.EncodeToString(img)}},
					}
					if tc.surplus {
						parts = append(parts, map[string]any{"inline_data": map[string]any{"data": "extra-output-marker"}})
					}
					out = map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": parts}}}}
				}
				if err := json.NewEncoder(w).Encode(out); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			u, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			client := cos.NewClient(&cos.BaseURL{BucketURL: u}, server.Client())
			client.Conf.EnableCRC = false
			cfg := &config.Config{AI: config.AIConfig{RunningHubAPIKey: "fixture", RunningHubTextToImageAppID: "123", RunningHubImageToImageAppID: "456"}, COS: config.COSConfig{Domain: server.URL}}
			pool := &RequestPool{cfg: cfg, cosClient: client, running: true, taskQueue: make(chan *aiTaskWrapper, 1)}
			proc := NewAITaskProcessor(tasks, nil, nil, nil, nil, nil, nil, pool, cfg)
			task, err := proc.drawService.Create(t.Context(), AIDrawCreateInput{UserID: 1, Scene: scene, Payload: payload})
			if err != nil {
				t.Fatal(err)
			}
			if task.RequestedCount != int64(tc.quote) || task.StonesUsed != int64(20*tc.quote) {
				t.Fatal("invalid fixture debit")
			}
			if err := proc.submitTask(&task.AITask); err != nil || len(pool.taskQueue) != 1 {
				t.Fatal("submit", err)
			}
			work := <-pool.taskQueue
			defer work.taskCtx.Cancel()
			api := work.taskCtx.APIConfig
			api.APIEndpoint = server.URL + "/v1/images/generations"
			if tc.kind == "image" || tc.kind == "text" {
				api.BodyTemplate = strings.Replace(api.BodyTemplate, `"nodeInfoList":[`, `"nodeInfoList":[{"nodeId":"900","fieldName":"style","fieldValue":"keep"},`, 1)
				if tc.name == "stale_node" {
					api.BodyTemplate = strings.ReplaceAll(api.BodyTemplate, "{{batch_size}}", "9")
				}
				if tc.name == "queued_mutation" {
					work.taskCtx.Payload["generate_count"] = float64(3)
				}
			} else {
				api.ProviderCode = "custom"
				api.ProtocolType = "sync"
				api.BodyTemplate = getLaoZhangSeedreamDrawBodyTemplate(false)
				if tc.kind == "gemini" {
					api.ProtocolType = "gemini_sync"
					api.APIEndpoint = server.URL + "/v1beta/models/gemini-3-pro-image-preview:generateContent"
					api.BodyTemplate = getGeminiDrawBodyTemplate(false)
				}
				if tc.kind == "generic" {
					api.BodyTemplate = `{"model":"custom-image","prompt":"{{prompt}}"}`
				}
				if tc.kind == "async" {
					api.ProtocolType = "toapis_async"
				}
			}
			result := pool.executeAITask(work.taskCtx)
			work.callback(result)
			work.callback(result)
			row, err := tasks.GetByTaskNo(task.TaskNo)
			if err != nil {
				t.Fatal(err)
			}
			var detail struct {
				Extra     int      `json:"extra_image_count"`
				Count     int      `json:"generated_count"`
				Images    []string `json:"images"`
				Originals []string `json:"raw_images"`
				Pending   []int    `json:"pending_image_slots"`
				Status    string   `json:"settlement_status"`
			}
			if err := json.Unmarshal([]byte(row.GetResultPayload()), &detail); err != nil {
				t.Fatal(err)
			}
			want := tc.quote
			if tc.gap {
				want--
			}
			pending := tc.surplus || tc.gap
			if int(calls.Load()) != tc.posts || extraDownloads.Load() != 0 || !result.Success || len(result.ResultURLs) != want || len(result.ResultURLsRaw) != want || len(result.ImageModels) != want || len(detail.Images) != want || len(detail.Originals) != want || detail.Count != want {
				t.Errorf("calls=%d extra downloads=%d delivered=%d raw=%d models=%d saved=%d/%d reported=%d expected=%d", calls.Load(), extraDownloads.Load(), len(result.ResultURLs), len(result.ResultURLsRaw), len(result.ImageModels), len(detail.Images), len(detail.Originals), detail.Count, want)
			}
			if result.ImagePending != pending || pending && (row.Status != "running" || detail.Status != "uncertain" || len(detail.Pending) == 0) || !pending && row.Status != "success" {
				t.Errorf("status=%s settlement=%s pending=%v, want pending=%t", row.Status, detail.Status, detail.Pending, pending)
			}
			if tc.kind == "async" && tc.gap && (len(detail.Pending) != 1 || detail.Pending[0] != 1) {
				t.Errorf("unverified async slot shifted: %v", detail.Pending)
			}
			if tc.gap && !tc.surplus && (len(detail.Pending) != 1 || detail.Pending[0] != 2) {
				t.Errorf("middle slot shifted: %v", detail.Pending)
			}
			raw, _ := json.Marshal(result.ResultData)
			if tc.surplus && detail.Extra != 1 || !tc.surplus && detail.Extra != 0 {
				t.Errorf("extra images reported=%d, want one iff surplus=%t", detail.Extra, tc.surplus)
			}
			if strings.Contains(string(raw), "extra-output-marker") || strings.Contains(string(raw), "/extra.png") || strings.Contains(row.GetResultPayload(), "/extra.png") {
				t.Error("unquoted output leaked")
			}
			receipts, err := tasks.ImageAttempts(t.Context(), task.TaskNo)
			if err != nil || len(receipts) != tc.quote {
				t.Fatalf("receipts=%d expected=%d err=%v", len(receipts), tc.quote, err)
			}
			var requests, delivered, held int
			for _, a := range receipts {
				if a.State == "pending" {
					held++
				}
				if a.RequestID != "" {
					requests++
				}
				if a.Delivered {
					delivered++
				}
				if a.Model != result.UsedModel || a.Model == "untrusted" {
					t.Errorf("receipt model=%q result model=%q", a.Model, result.UsedModel)
				}
				if (a.BatchSlots != nil) != (tc.kind == "seedream") {
					t.Errorf("invented or lost batch membership for slot %d", a.Slot)
				}
			}
			if tc.surplus && (held == 0 || !model.ImageRetryBlocked(receipts)) {
				t.Error("surplus receipt settled or eligible for replay")
			}
			if requests != tc.posts || delivered != want {
				t.Errorf("recorded %d provider IDs and %d deliveries", requests, delivered)
			}
			var balance, entries int
			if err := db.QueryRow("SELECT stones,(SELECT COUNT(*) FROM stone_records) FROM users WHERE id=1").Scan(&balance, &entries); err != nil || balance != 1000-20*tc.quote || entries != 1 {
				t.Errorf("wallet=%d entries=%d err=%v", balance, entries, err)
			}
		})
	}
}
