package route

import (
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"service/config"
	"service/internal/testmysql"
	"service/model"
)

func TestChatStreamDisabledBeforeWalletMySQL(t *testing.T) {
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	for _, phase := range []string{"no_rows", "active", "disabled", "read_failed"} {
		t.Run(phase, func(t *testing.T) {
			db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
			cache := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
			defer cache.Close()
			providers := model.NewAIAPIConfigModel(db, cache)
			if phase != "read_failed" {
				if err := providers.InitTable(); err != nil {
					t.Fatal(err)
				}
				if phase != "no_rows" {
					if err := providers.InitDefaultConfigs(""); err != nil {
						t.Fatal(err)
					}
				}
				if phase == "disabled" {
					if _, err := db.Exec("UPDATE ai_api_config SET is_active=0 WHERE task_type='ai_chat'"); err != nil {
						t.Fatal(err)
					}
				}
			}
			wallet := &writingWallet{balance: 20}
			walletDB := sql.OpenDB(writingWalletConnector{wallet})
			defer walletDB.Close()
			var calls atomic.Int32
			http.DefaultTransport = writingTransport(func(*http.Request) (*http.Response, error) {
				calls.Add(1)
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("data: [DONE]\n\n"))}, nil
			})
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/stream", nil)
			cfg := &config.Config{AI: config.AIConfig{LaoZhangAPIKey: "unit-test"}}
			serveChatStream(c, ChatStreamRequest{Messages: []ChatMessage{{Role: "user", Content: "test"}}}, &model.CodeSession{UserID: 1}, model.NewUserRedisModel(walletDB, nil), &model.AIPricing{Stones: 7}, providers, cfg)
			if phase == "disabled" || phase == "read_failed" {
				if calls.Load() != 0 || wallet.balance != 20 || wallet.writes != 0 || rec.Code != http.StatusServiceUnavailable {
					t.Errorf("got calls=%d balance=%d writes=%d status=%d", calls.Load(), wallet.balance, wallet.writes, rec.Code)
				}
			} else if calls.Load() != 1 || wallet.balance != 13 || wallet.writes != 1 || rec.Code != http.StatusOK {
				t.Errorf("active route changed: calls=%d balance=%d writes=%d status=%d", calls.Load(), wallet.balance, wallet.writes, rec.Code)
			}
		})
	}
}
