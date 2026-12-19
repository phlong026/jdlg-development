package route

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"service/config"
	"service/function"
	"service/internal/testmysql"
	"service/model"
	"service/processor"
)

// An invite code can outlive the account that created it. Binding must then
// say the code is unusable instead of failing, and must pay nobody.
func TestInviteBindTreatsACodeWithoutAnAccountAsInvalid(t *testing.T) {
	db := testmysql.Open(t, "JDLG_REWARD_TEST_MYSQL_DSN")
	if _, err := db.Exec(`CREATE TABLE users (
		id BIGINT UNSIGNED NOT NULL PRIMARY KEY,
		stones BIGINT UNSIGNED NOT NULL DEFAULT 0,
		user_type VARCHAR(32) NOT NULL DEFAULT 'miniprogram',
		status VARCHAR(32) NOT NULL DEFAULT 'active',
		banned_reason VARCHAR(255) NOT NULL DEFAULT '',
		merge_status VARCHAR(32) NOT NULL DEFAULT 'normal',
		merged_to_user_id BIGINT UNSIGNED NULL
	) ENGINE=InnoDB`); err != nil {
		t.Fatal(err)
	}
	codes := model.NewUserInviteCodeModel(db)
	relations := model.NewInviteRelationModel(db)
	for _, initTable := range []func() error{codes.InitTable, relations.InitTable, model.NewStoneRecordModel(db).InitTable} {
		if err := initTable(); err != nil {
			t.Fatal(err)
		}
	}
	const newcomer, gone, inviter = 81, 82, 83
	for _, id := range []int64{newcomer, gone, inviter} {
		if _, err := db.Exec("INSERT INTO users(id,stones) VALUES(?,0)", id); err != nil {
			t.Fatal(err)
		}
	}
	for code, id := range map[string]int64{"GONE82": gone, "LIVE83": inviter} {
		if err := codes.Create(id, code); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("DELETE FROM users WHERE id=?", gone); err != nil {
		t.Fatal(err)
	}

	if err := function.InitCrypto("", "", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))); err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { client.Close() })
	sessions := model.NewCodeSessionRedisModel(db, client)
	router := gin.New()
	RegisterUserDataRoutes(router.Group("/api/v1/miniprogram"), sessions, nil, nil, nil, nil, nil, nil, relations, nil, nil, nil, codes, nil, nil, nil, nil, &config.Config{})

	session := model.CodeSession{SessionID: "invite-bind-newcomer", DeviceID: "fixture-device", UserID: newcomer}
	raw, err := json.Marshal(session)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.HSet(context.Background(), "code_session:session:"+session.SessionID, "data", raw).Err(); err != nil {
		t.Fatal(err)
	}
	token, err := function.GenerateToken(session.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	bind := func(code string) (int, string) {
		t.Helper()
		body, err := json.Marshal(map[string]string{"invite_code": code})
		if err != nil {
			t.Fatal(err)
		}
		out := httptest.NewRecorder()
		router.ServeHTTP(out, signedProfileGateJSONRequest(t, "/api/v1/miniprogram/user/invite/bind", token, session.DeviceID, body))
		var reply struct {
			Msg string `json:"msg"`
		}
		if err := json.Unmarshal(out.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		return out.Code, reply.Msg
	}
	inviteState := func() string {
		t.Helper()
		var newcomerStones, inviterStones, written, records int64
		for _, row := range []struct {
			userID int64
			into   *int64
		}{{newcomer, &newcomerStones}, {inviter, &inviterStones}} {
			if err := db.QueryRow("SELECT stones FROM users WHERE id=?", row.userID).Scan(row.into); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM invite_relations").Scan(&written); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM stone_records").Scan(&records); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("balances=[%d %d] relations=%d records=%d", newcomerStones, inviterStones, written, records)
	}

	if status, msg := bind("GONE82"); status != http.StatusBadRequest || msg != "邀请码无效" {
		t.Fatalf("code without an account: status=%d msg=%q", status, msg)
	}
	if got := inviteState(); got != "balances=[0 0] relations=0 records=0" {
		t.Fatalf("unusable code changed something: %s", got)
	}

	if status, msg := bind("LIVE83"); status != http.StatusOK || !strings.Contains(msg, "绑定成功") {
		t.Fatalf("live code: status=%d msg=%q", status, msg)
	}
	if got := inviteState(); got != "balances=[50 50] relations=1 records=2" {
		t.Fatalf("live code settled wrong: %s", got)
	}

	if status, msg := bind("LIVE83"); status != http.StatusOK || !strings.Contains(msg, "已绑定") {
		t.Fatalf("repeat request: status=%d", status)
	}
	if got := inviteState(); got != "balances=[50 50] relations=1 records=2" {
		t.Fatalf("retry paid again: %s", got)
	}
}

type inviteLoginFixture struct{}

func (inviteLoginFixture) GetStrategyName() string { return "wechat" }
func (inviteLoginFixture) Login(context.Context, interface{}) (*processor.AuthResult, error) {
	return &processor.AuthResult{
		User:        &model.User{ID: 81, UserType: "miniprogram"},
		CodeSession: &model.CodeSession{SessionID: "invite-login-fixture"},
	}, nil
}

func TestInviteLoginDoesNotAcknowledgeStorageFailure(t *testing.T) {
	if err := function.InitCrypto("", "", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))); err != nil {
		t.Fatal(err)
	}
	// A failed lookup is different from an unrecognized code. A legacy request
	// without an invitation must still be able to sign in during this outage.
	db := sql.OpenDB(profileGateAuthConnector{})
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	auth := processor.NewAuthProcessor()
	auth.RegisterStrategy(inviteLoginFixture{})
	router := gin.New()
	router.Use(sessions.Sessions("test", cookie.NewStore([]byte("test-only-cookie-signing-key-32-bytes"))))
	RegisterMiniprogramRoutes(router.Group("/mini"), auth, nil, nil, nil, model.NewInviteRelationModel(db), nil, model.NewUserInviteCodeModel(db), nil, nil, nil)
	for _, tc := range []struct {
		name   string
		body   string
		status int
	}{
		{"old client", `{"code":"login-test"}`, http.StatusOK},
		{"blank invitation", `{"code":"login-test","invite_code":"  "}`, http.StatusOK},
		{"retry needed", `{"code":"login-test","invite_code":"AB23CD"}`, http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/mini/login", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			out := httptest.NewRecorder()
			router.ServeHTTP(out, req)
			if out.Code != tc.status {
				t.Fatalf("login HTTP %d, want %d", out.Code, tc.status)
			}
			if tc.status != http.StatusOK && (!strings.Contains(out.Body.String(), "重试") || strings.Contains(out.Body.String(), "token")) {
				t.Fatal("a transient error must invite retry without issuing credentials")
			}
		})
	}
}
