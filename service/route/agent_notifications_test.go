package route

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"service/internal/testmysql"
	"service/tracking"
)

const (
	noticeTemplate = "fixture_template_0123456789"
	noticePayload  = `{"template_id":"` + noticeTemplate + `"}`
	noticePage     = "pages/agentdetail/agentdetail?task_no=" + agentRunTestTask + "&conversation_id=conv_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

var noticeMini = wechatCredentials{AppID: "fixture-app", Secret: "fixture-secret"}

func setAgentNoticeConfig(t *testing.T) {
	t.Helper()
	t.Setenv("AGENT_NOTIFY_ENABLED", "true")
	t.Setenv("AGENT_NOTIFY_TEMPLATE_ID", noticeTemplate)
	t.Setenv("AGENT_NOTIFY_ENV", "trial")
	t.Setenv("AGENT_NOTIFY_NAME_KEY", "thing1")
	t.Setenv("AGENT_NOTIFY_STATUS_KEY", "phrase3")
	t.Setenv("AGENT_NOTIFY_TIME_KEY", "time2")
}

func noticeRequest(t *testing.T, service *agentNotifications, owner int64, body string, status int) map[string]any {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	registerAgentNotificationRoutes(r.Group("/api/v1/miniprogram/agent", func(c *gin.Context) { c.Set("user_id", owner) }), service)
	method, path := "GET", "/api/v1/miniprogram/agent/notification-settings?task_no="+agentRunTestTask
	if body != "" {
		method, path = "POST", agentRunTestBase+"/"+agentRunTestTask+"/subscribe?user_id=41"
	}
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	envelope := assertAgentHTTPResponse(t, rec, status)
	if strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), "private") {
		t.Fatal("leaked private data")
	}
	var data map[string]any
	if status == 200 && json.Unmarshal(envelope["data"], &data) != nil {
		t.Fatal("invalid payload")
	}
	return data
}

func TestAgentNotificationsDisabledAndConfig(t *testing.T) {
	setAgentNoticeConfig(t)
	if _, valid := agentNoticeConfigFromEnv(noticeMini); !valid {
		t.Fatal("valid configuration refused")
	}
	for key, bad := range map[string]string{"ENABLED": "1", "ENV": "release", "NAME_KEY": "bad", "STATUS_KEY": "thing1", "TIME_KEY": "time2;", "TEMPLATE_ID": "bad url"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv("AGENT_NOTIFY_"+key, bad)
			if _, valid := agentNoticeConfigFromEnv(noticeMini); valid {
				t.Fatalf("invalid %s was enabled", key)
			}
		})
	}
	if _, ok := agentNoticeConfigFromEnv(wechatCredentials{}); ok {
		t.Fatal("missing credentials admitted")
	}
	noticeRequest(t, nil, 0, "", 401)
	noticeRequest(t, nil, 0, noticePayload, 401)
	info := noticeRequest(t, nil, 41, "", 200)
	if info["enabled"] != false || info["template_id"] != "" || info["subscribed"] != false {
		t.Fatalf("disabled: %v", info)
	}
	noticeRequest(t, nil, 41, noticePayload, 503)
}

func agentNoticeSQL(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func agentNoticeDB(t *testing.T) *sql.DB {
	t.Helper()
	db := testmysql.Open(t, "AGENT_MYSQL_TEST_DSN")
	for file, tables := range map[string][]string{"agent_assistant_v1_up.sql": {"agent_conversations", "agent_runs", "agent_messages"}, "agent_tools_v1_up.sql": {"agent_tasks"}, "agent_run_subscriptions_v1_up.sql": {"agent_run_subscriptions"}} {
		content, err := os.ReadFile("../sql/" + file)
		if err != nil {
			t.Fatal(err)
		}
		for _, table := range tables {
			prefix := "CREATE TABLE IF NOT EXISTS " + table + " ("
			_, rest, ok := strings.Cut(string(content), prefix)
			if !ok {
				t.Fatal("missing table", table)
			}
			definition, _, _ := strings.Cut(rest, ";\n")
			agentNoticeSQL(t, db, prefix+definition)
		}
	}
	agentNoticeSQL(t, db, `CREATE TABLE users(id BIGINT PRIMARY KEY, user_type VARCHAR(16), status VARCHAR(16), openid VARCHAR(128),merge_status VARCHAR(32) DEFAULT 'normal')`)
	agentNoticeSQL(t, db, `INSERT INTO users(id,user_type,status,openid) VALUES(41,'miniprogram','active','private-recipient'),(42,'miniprogram','active','other')`)
	agentNoticeSQL(t, db, `INSERT INTO agent_conversations(id,user_id,conversation_no,last_run_id) VALUES(10,41,'conv_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb',11)`)
	agentNoticeSQL(t, db, `INSERT INTO agent_runs(id,user_id,conversation_id,task_no,user_prompt,idempotency_key) VALUES(11,41,10,?,'private-prompt','request123')`, agentRunTestTask)
	return db
}

func TestAgentNotificationsMySQL(t *testing.T) {
	setAgentNoticeConfig(t)
	db := agentNoticeDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	s := newAgentNotifications(ctx, db, noticeMini)
	if s == nil {
		t.Fatal("missing service")
	}
	var sent atomic.Int64
	var response, label atomic.Value
	response.Store(`{"errcode":0}`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		if r.Method != "POST" || r.URL.Path != "/cgi-bin/message/subscribe/send" || r.URL.Query().Get("access_token") != "local-token" {
			t.Error("unexpected WeChat request")
		}
		var req struct {
			User     string                       `json:"touser"`
			Template string                       `json:"template_id"`
			Page     string                       `json:"page"`
			Env      string                       `json:"miniprogram_state"`
			Data     map[string]map[string]string `json:"data"`
		}
		b, _ := io.ReadAll(r.Body)
		if json.Unmarshal(b, &req) != nil || strings.Contains(string(b), "private-prompt") || req.User != "private-recipient" || req.Template != noticeTemplate || req.Page != noticePage || req.Env != "trial" || req.Data["phrase3"]["value"] == "" || req.Data["thing1"]["value"] == "" || req.Data["time2"]["value"] == "" {
			t.Error("wrong recipient, page, content or template")
		}
		label.Store(req.Data["phrase3"]["value"])
		fmt.Fprint(w, response.Load().(string))
	}))
	t.Cleanup(server.Close)
	s.api.Base = server.URL
	token := func(context.Context, string, string) (string, error) { return "local-token", nil }
	s.api.SharedTokens = map[string]tracking.TokenFunc{noticeMini.AppID: token}
	info := noticeRequest(t, s, 41, "", 200)
	if info["enabled"] != true || info["template_id"] != noticeTemplate || info["subscribed"] != false {
		t.Fatal(info)
	}
	noticeRequest(t, s, 42, "", 404)
	noticeRequest(t, s, 42, noticePayload, 404)
	noticeRequest(t, s, 41, `{"template_id":"other"}`, 400)
	noticeRequest(t, s, 41, `{"template_id":"`+noticeTemplate+`","openid":"other"}`, 400)
	noticeRequest(t, s, 41, `{}`, 400)
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			info, err := s.registration(ctx, 41, agentRunTestTask, true)
			if err != nil || !info.Subscribed {
				t.Errorf("duplicate tap failed: %+v %v", info, err)
			}
		})
	}
	wg.Wait()
	for i := 0; i < 2; i++ {
		receipt := noticeRequest(t, s, 41, noticePayload, 200)
		if receipt["subscribed"] != true || receipt["task_no"] != agentRunTestTask {
			t.Fatal(receipt)
		}
	}
	if noticeRequest(t, s, 41, "", 200)["subscribed"] != true {
		t.Fatal("lost subscription")
	}
	if work, err := s.processOne(ctx); work || err != nil || sent.Load() != 0 {
		t.Fatal("sent while running", work, err)
	}
	agentNoticeSQL(t, db, "UPDATE agent_runs SET status='completed',completed_at=NOW()")
	s.api.SharedTokens[noticeMini.AppID] = func(context.Context, string, string) (string, error) { return "", errors.New("private-token") }
	if _, err := s.processOne(ctx); err == nil || strings.Contains(err.Error(), "private-token") {
		t.Fatal("token handling", err)
	}
	s.api.SharedTokens[noticeMini.AppID] = token
	checkState := func(want string) {
		t.Helper()
		var got string
		if err := db.QueryRow("SELECT state FROM agent_run_subscriptions WHERE run_id=11").Scan(&got); err != nil || got != want {
			t.Fatalf("state %q want %q, err %v", got, want, err)
		}
	}
	checkState("pending")
	for range 5 {
		wg.Go(func() {
			if _, err := s.processOne(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if sent.Load() != 1 {
		t.Fatal("concurrent workers sent more than one notification", sent.Load())
	}
	checkState("accepted")
	if label.Load() != "已完成" {
		t.Fatal("wrong success label", label.Load())
	}

	// An accepted worker turn with unapproved items is not a finished design.
	for _, tc := range []struct{ status, code, goal, want string }{
		{"completed", "", `{"design_version":10,"last_run":11,"intent":{"workflow":"design_document"},"items":[{"id":"D1P1"}]}`, "待确认"},
		{"failed", "", `{"design_version":10,"last_run":11,"intent":{"workflow":"design_document"},"items":[{"id":"D1P1","artifact_id":"art_11111111111111111111111111111111"},{"id":"D1P1R1","run_id":11}]}`, "部分完成"},
		{"failed", "provider_outcome_unknown", "{}", "待核对"},
		{"failed", "tool_failed", "{}", "处理失败"},
		{"completed", "", `{"design_version":10,"last_run":10,"intent":{"workflow":"design_document"},"items":[{"id":"D1P1"}]}`, "已完成"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			agentNoticeSQL(t, db, "DELETE FROM agent_run_subscriptions")
			agentNoticeSQL(t, db, "DELETE FROM agent_messages")
			agentNoticeSQL(t, db, "UPDATE agent_runs SET status='executing_tool'")
			noticeRequest(t, s, 41, noticePayload, 200)
			agentNoticeSQL(t, db, "INSERT INTO agent_messages(user_id,conversation_id,run_id,role,sequence_no,content_json) VALUES(41,10,11,'assistant',1,?)", tc.goal)
			agentNoticeSQL(t, db, "UPDATE agent_runs SET status=?,error_code=?", tc.status, tc.code)
			label.Store("")
			if work, err := s.processOne(ctx); err != nil || !work {
				t.Fatal(work, err)
			}
			checkState("accepted")
			if label.Load() != tc.want {
				t.Fatalf("got %s want %s", label.Load(), tc.want)
			}
		})
	}
	agentNoticeSQL(t, db, "DELETE FROM agent_messages")
	for _, tc := range []struct {
		name, change, reply, state string
		count                      int64
	}{
		{"unknown", "", `{}`, "unknown", 1},
		{"http-break", "", `invalid`, "unknown", 1},
		{"refused", "", `{"errcode":43101}`, "rejected", 1},
		{"rebound", "UPDATE users SET openid='new-user' WHERE id=41", "", "skipped", 0},
		{"banned", "UPDATE users SET status='banned' WHERE id=41", "", "skipped", 0},
		{"merged", "UPDATE users SET merge_status='merged_source' WHERE id=41", "", "skipped", 0},
		{"changed-head", "UPDATE agent_conversations SET last_run_id=22", "", "skipped", 0},
		{"rebound-during-token", "", "", "skipped", 0},
		{"cancelled", "UPDATE agent_runs SET status='cancelled'", "", "skipped", 0},
		{"new-template", "", "", "skipped", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agentNoticeSQL(t, db, "DELETE FROM agent_run_subscriptions")
			agentNoticeSQL(t, db, "UPDATE agent_runs SET status='failed'")
			agentNoticeSQL(t, db, "UPDATE users SET status='active',merge_status='normal',openid='private-recipient' WHERE id=41")
			agentNoticeSQL(t, db, "UPDATE agent_conversations SET last_run_id=11")
			noticeRequest(t, s, 41, noticePayload, 409)
			agentNoticeSQL(t, db, "UPDATE agent_runs SET status='executing_tool'")
			noticeRequest(t, s, 41, noticePayload, 200)
			agentNoticeSQL(t, db, "UPDATE agent_runs SET status='failed'")
			if tc.change != "" {
				agentNoticeSQL(t, db, tc.change)
			}
			if tc.name == "new-template" {
				s.config.templateID = "changed"
				defer func() { s.config.templateID = noticeTemplate }()
			}
			if tc.name == "rebound-during-token" {
				s.api.SharedTokens[noticeMini.AppID] = func(context.Context, string, string) (string, error) {
					agentNoticeSQL(t, db, "UPDATE users SET openid='new-user' WHERE id=41")
					return "local-token", nil
				}
				defer func() { s.api.SharedTokens[noticeMini.AppID] = token }()
			}
			response.Store(tc.reply)
			sent.Store(0)
			for range 2 {
				if _, err := s.processOne(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if sent.Load() != tc.count {
				t.Fatalf("sent=%d want=%d", sent.Load(), tc.count)
			}
			checkState(tc.state)
		})
	}
	agentNoticeSQL(t, db, "DROP TABLE agent_run_subscriptions")
	if newAgentNotifications(ctx, db, noticeMini) != nil {
		t.Fatal("enabled before schema deployment")
	}
}

func TestAgentNotificationsMySQLDelayedBatchConsent(t *testing.T) {
	setAgentNoticeConfig(t)
	db := agentNoticeDB(t)
	s := newAgentNotifications(t.Context(), db, noticeMini)
	const second = "run_cccccccccccccccccccccccccccccccc"
	const last = "run_dddddddddddddddddddddddddddddddd"
	// WeChat permission was requested on 11, then two automatic handoffs
	// committed before the permission dialog returned.
	agentNoticeSQL(t, db, "UPDATE agent_runs SET status='completed' WHERE id=11")
	agentNoticeSQL(t, db, `INSERT INTO agent_runs(id,user_id,conversation_id,parent_run_id,task_no,user_prompt,idempotency_key,status)
 VALUES(12,41,10,11,?,'next',?,'completed'),(13,41,10,12,?,'next',?,'queued')`, second, "auto_batch_"+agentRunTestTask, last, "auto_batch_"+second)
	agentNoticeSQL(t, db, "UPDATE agent_conversations SET last_run_id=13 WHERE id=10")
	noticeRequest(t, s, 42, noticePayload, 404)
	receipt := noticeRequest(t, s, 41, noticePayload, 200)
	if receipt["task_no"] != agentRunTestTask || receipt["subscribed"] != true {
		t.Fatal("receipt must echo the original task", receipt)
	}
	// Old and new clients racing to retry should resolve one binding.
	var wg sync.WaitGroup
	for _, task := range []string{agentRunTestTask, second, last} {
		wg.Go(func() {
			v, err := s.registration(t.Context(), 41, task, true)
			if err != nil || !v.Subscribed {
				t.Errorf("late retry: %+v %v", v, err)
			}
		})
	}
	wg.Wait()
	var count, runID int
	if err := db.QueryRow("SELECT COUNT(*),COALESCE(MAX(run_id),0) FROM agent_run_subscriptions").Scan(&count, &runID); err != nil || count != 1 || runID != 13 {
		t.Fatalf("subscriptions=%d target=%d err=%v", count, runID, err)
	}
	agentNoticeSQL(t, db, "UPDATE users SET openid='rebound' WHERE id=41")
	noticeRequest(t, s, 41, noticePayload, 409)
	agentNoticeSQL(t, db, "DELETE FROM agent_run_subscriptions")
	agentNoticeSQL(t, db, "UPDATE agent_runs SET cancel_requested=1 WHERE id=13")
	noticeRequest(t, s, 41, noticePayload, 409)
	agentNoticeSQL(t, db, "UPDATE agent_runs SET cancel_requested=0 WHERE id=13")
	// Merely following a parent in the same conversation is insufficient:
	// the first manual follow-up must break consent propagation.
	agentNoticeSQL(t, db, "UPDATE agent_runs SET idempotency_key='manual_last' WHERE id=13")
	noticeRequest(t, s, 41, noticePayload, 404)
	agentNoticeSQL(t, db, "UPDATE agent_runs SET idempotency_key=? WHERE id=13", "auto_batch_"+second)
	agentNoticeSQL(t, db, "UPDATE agent_runs SET idempotency_key='manual_next' WHERE id=12")
	noticeRequest(t, s, 41, noticePayload, 404)
	if err := db.QueryRow("SELECT COUNT(*) FROM agent_run_subscriptions").Scan(&count); err != nil || count != 0 {
		t.Fatalf("unexpected subscription across a manual boundary: %d %v", count, err)
	}
}
