package route

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"service/config"
	"service/function"
	"service/model"
)

type writingWallet struct {
	balance int64
	writes  int
}
type writingWalletConnector struct{ wallet *writingWallet }
type writingWalletDriver struct{ wallet *writingWallet }
type writingWalletConn struct{ wallet *writingWallet }
type writingWalletRows struct {
	balance int64
	done    bool
}

func (c writingWalletConnector) Connect(context.Context) (driver.Conn, error) {
	return writingWalletConn{c.wallet}, nil
}
func (c writingWalletConnector) Driver() driver.Driver { return writingWalletDriver{c.wallet} }
func (d writingWalletDriver) Open(string) (driver.Conn, error) {
	return writingWalletConn{d.wallet}, nil
}
func (c writingWalletConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (c writingWalletConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (c writingWalletConn) Close() error                        { return nil }
func (c writingWalletConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.wallet.writes++
	amount := args[0].Value.(int64)
	if strings.Contains(query, "stones=stones-?") {
		if c.wallet.balance < amount {
			return driver.RowsAffected(0), nil
		}
		c.wallet.balance -= amount
	} else if strings.Contains(query, "stones=stones+?") {
		c.wallet.balance += amount
	} else {
		return nil, errors.New("unexpected wallet write")
	}
	return driver.RowsAffected(1), nil
}
func (c writingWalletConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return &writingWalletRows{balance: c.wallet.balance}, nil
}
func (r *writingWalletRows) Columns() []string { return []string{"stones"} }
func (r *writingWalletRows) Close() error      { return nil }
func (r *writingWalletRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = r.balance
	return nil
}

type writingTransport func(*http.Request) (*http.Response, error)

func (fn writingTransport) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestWorkbenchWritingIncludedWithoutWalletChargeAndGenericChatStillBills(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = oldTransport })
	for _, tc := range []struct {
		name                           string
		included                       bool
		providerFails                  bool
		balance, expectedBalance       int64
		expectedWrites, expectedStatus int
	}{
		{"included with zero personal balance", true, false, 0, 0, 0, 200},
		{"included failure never refunds uncharged stones", true, true, 20, 20, 0, 500},
		{"general chat remains charged", false, false, 20, 13, 1, 200},
		{"general chat still checks balance", false, false, 0, 0, 1, 402},
		{"general chat failure retains original refund", false, true, 20, 20, 2, 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wallet := &writingWallet{balance: tc.balance}
			db := sql.OpenDB(writingWalletConnector{wallet})
			defer db.Close()
			pricing := &aiPublicPricingReader{items: map[string]*model.AIPricing{"ai_chat_single": {Stones: 7}}}
			http.DefaultTransport = writingTransport(func(*http.Request) (*http.Response, error) {
				if tc.providerFails {
					return nil, errors.New("simulated provider unavailable")
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"说明\"}}]}\n\ndata: [DONE]\n\n")), Header: make(http.Header)}, nil
			})
			cfg := &config.Config{}
			cfg.AI.LaoZhangAPIKey = "unit-test-provider-key"
			router := gin.New()
			router.POST("/stream", func(c *gin.Context) {
				c.Set("code_session", &model.CodeSession{UserID: 123})
				handleChatStreamWithEntitlement(c, model.NewUserRedisModel(db, nil), pricing, nil, cfg, tc.included)
			})
			response := httptest.NewRecorder()
			// Client flags must never make the ordinary chat endpoint free.
			req := httptest.NewRequest(http.MethodPost, "/stream", strings.NewReader(`{"messages":[{"role":"user","content":"写一段说明"}],"included":true,"workbench_authorized":true}`))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(response, req)
			if response.Code != tc.expectedStatus || wallet.balance != tc.expectedBalance || wallet.writes != tc.expectedWrites {
				t.Fatalf("status=%d balance=%d writes=%d body=%s", response.Code, wallet.balance, wallet.writes, response.Body.String())
			}
			if tc.included && len(pricing.seen) != 0 {
				t.Fatal("included writing must not consult personal pricing")
			}
			if !tc.included && len(pricing.seen) != 1 {
				t.Fatal("general chat must retain personal pricing")
			}
		})
	}
}

func TestWorkbenchWritingRejectsUnsignedPrincipalAndClientFreeFlags(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	registerWorkbenchWritingRoute(router.Group("/api/v1"), nil, &model.UserModel{}, nil, nil, nil, &config.Config{}, "test")
	for _, token := range []string{"", "client-asserted-token"} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/miniprogram/workbench/writing/stream?user_id=1&organization_id=1", strings.NewReader(`{"messages":[{"role":"user","content":"hello"}],"included":true}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("token", token)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("unsigned request status=%d body=%s", response.Code, response.Body.String())
		}
	}
}

// Combine the real session/ban middleware source fixture with the real SQL grant
// reader. No test middleware supplies a principal or bypasses the signing chain.
type writingAuthorizationConnector struct {
	licensed bool
	failure  bool
}
type writingAuthorizationConn struct {
	state *writingAuthorizationConnector
}

func (c *writingAuthorizationConnector) Connect(context.Context) (driver.Conn, error) {
	return writingAuthorizationConn{c}, nil
}
func (c *writingAuthorizationConnector) Driver() driver.Driver         { return materialScopeDriver{} }
func (c writingAuthorizationConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (c writingAuthorizationConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (c writingAuthorizationConn) Close() error                        { return nil }
func (c writingAuthorizationConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(query, "workbench_organization_members") {
		if c.state.failure {
			return nil, errors.New("simulated authorization database failure")
		}
		if len(args) != 1 || args[0].Value != int64(41) {
			return nil, errors.New("authorization principal changed")
		}
		return workbenchAuthorizationFixtureRows("miniprogram", "active", c.state.licensed), nil
	}
	if strings.Contains(query, "tracking_access") {
		return &materialScopeRows{values: []string{"designer-41"}}, nil
	}
	return (profileGateAuthConnector{}).QueryContext(ctx, query, args)
}

func TestWorkbenchWritingSignedSessionRechecksRevocationBeforeProvider(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	if err := function.InitCrypto("", "", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))); err != nil {
		t.Fatal(err)
	}
	state := &writingAuthorizationConnector{licensed: true}
	db := sql.OpenDB(state)
	defer db.Close()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()
	session := model.CodeSession{SessionID: "workbench-writing-session", DeviceID: "writing-test-device", UserID: 41}
	raw, err := json.Marshal(session)
	if err != nil {
		t.Fatal(err)
	}
	if err = rdb.HSet(context.Background(), "code_session:session:"+session.SessionID, "data", raw).Err(); err != nil {
		t.Fatal(err)
	}
	token, err := function.GenerateToken(session.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	oldTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = oldTransport })
	providerCalls := 0
	http.DefaultTransport = writingTransport(func(*http.Request) (*http.Response, error) {
		providerCalls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("data: [DONE]\n\n")), Header: make(http.Header)}, nil
	})
	cfg := &config.Config{}
	cfg.AI.LaoZhangAPIKey = "unit-test-provider-key"
	router := gin.New()
	registerWorkbenchWritingRoute(router.Group("/api/v1"), model.NewCodeSessionRedisModel(db, rdb), model.NewUserModel(db), nil, nil, nil, cfg, "test")
	const path = "/api/v1/miniprogram/workbench/writing/stream"
	body := []byte(`{"messages":[{"role":"user","content":"写一段说明"}],"user_id":999,"organization_id":999,"included":true}`)
	for _, tc := range []struct {
		name              string
		licensed, failure bool
		want, calls       int
	}{
		{"licensed ordinary account", true, false, 200, 1},
		{"revoked on same signed session", false, false, 403, 1},
		{"database outage fails closed", true, true, 503, 1},
		{"re-enabled same WeChat account", true, false, 200, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state.licensed, state.failure = tc.licensed, tc.failure
			response := httptest.NewRecorder()
			router.ServeHTTP(response, signedProfileGateJSONRequest(t, path, token, session.DeviceID, body))
			if response.Code != tc.want || providerCalls != tc.calls {
				t.Fatalf("status=%d providerCalls=%d body=%s", response.Code, providerCalls, response.Body.String())
			}
		})
	}
}
