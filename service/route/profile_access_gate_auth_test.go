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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/tjfoc/gmsm/sm4"
	"service/function"
	"service/model"
	"service/tracking"
)

type profileGateAuthConnector struct {
	profile miniprogramProfile
	err     error
}

func (c profileGateAuthConnector) Connect(context.Context) (driver.Conn, error) { return c, nil }
func (c profileGateAuthConnector) Driver() driver.Driver                        { return c }
func (c profileGateAuthConnector) Open(string) (driver.Conn, error)             { return c, nil }
func (c profileGateAuthConnector) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("prepare is not supported")
}
func (c profileGateAuthConnector) Close() error { return nil }
func (c profileGateAuthConnector) Begin() (driver.Tx, error) {
	return nil, errors.New("transactions are not supported")
}
func (c profileGateAuthConnector) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	switch {
	case strings.Contains(query, "SELECT 1 FROM users"):
		return &profileGateAuthRows{columns: []string{"1"}, values: [][]driver.Value{{int64(1)}}}, nil
	case strings.Contains(query, "COALESCE(status, 'active')"):
		return &profileGateAuthRows{columns: []string{"status", "banned_reason"}, values: [][]driver.Value{{"active", ""}}}, nil
	case strings.Contains(query, "FROM users"):
		// No merge record means CodeSessionRedisModel keeps the session user ID.
		return &profileGateAuthRows{columns: []string{"user_type", "merge_status", "merged_to_user_id"}}, nil
	case strings.Contains(query, "FROM user_profiles"):
		if c.err != nil {
			return nil, c.err
		}
		return &profileGateAuthRows{
			columns: []string{"nickname", "avatar"},
			values:  [][]driver.Value{{c.profile.Nickname, c.profile.Avatar}},
		}, nil
	default:
		return nil, errors.New("unexpected query")
	}
}

func TestVerifyProjectPlaybackActorAppliesProfileRuleByShareKind(t *testing.T) {
	db := sql.OpenDB(profileGateAuthConnector{profile: miniprogramProfile{Nickname: "用户"}})
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var trackingError *tracking.Error
	err := verifyProjectPlaybackActor(ctx, db, 101, sharedVideoNote)
	if !errors.As(err, &trackingError) || trackingError.Status != http.StatusPreconditionRequired {
		t.Fatalf("note missing avatar error = %T %v", err, err)
	}
	err = verifyProjectPlaybackActor(ctx, db, 101, sharedVideoPackage)
	if !errors.As(err, &trackingError) || trackingError.Status != http.StatusPreconditionRequired {
		t.Fatalf("package missing avatar error = %T %v", err, err)
	}

	db = sql.OpenDB(profileGateAuthConnector{profile: miniprogramProfile{Avatar: "https://cdn.example.com/avatar.png"}})
	defer db.Close()
	err = verifyProjectPlaybackActor(ctx, db, 101, sharedVideoNote)
	if !errors.As(err, &trackingError) || trackingError.Status != http.StatusPreconditionRequired {
		t.Fatalf("missing nickname error = %T %v", err, err)
	}

	db = sql.OpenDB(profileGateAuthConnector{profile: miniprogramProfile{Nickname: "用户", Avatar: "https://cdn.example.com/avatar.png"}})
	defer db.Close()
	for _, kind := range []sharedVideoKind{sharedVideoNote, sharedVideoPackage} {
		if err = verifyProjectPlaybackActor(ctx, db, 101, kind); err != nil {
			t.Fatalf("complete profile kind=%s rejected: %v", kind, err)
		}
	}
}

type profileGateAuthRows struct {
	columns []string
	values  [][]driver.Value
	index   int
}

func (r *profileGateAuthRows) Columns() []string { return r.columns }
func (r *profileGateAuthRows) Close() error      { return nil }
func (r *profileGateAuthRows) Next(dest []driver.Value) error {
	if r.index >= len(r.values) {
		return io.EOF
	}
	copy(dest, r.values[r.index])
	r.index++
	return nil
}

func signedProfileGateRequest(t *testing.T, path, token, deviceID string) *http.Request {
	t.Helper()
	signature := function.GenerateTokenSignature(token)
	sin, err := function.GenerateSin(nil)
	if err != nil {
		t.Fatal(err)
	}
	md5Signature, err := function.GenerateMD5Signature(sin, signature, path)
	if err != nil {
		t.Fatal(err)
	}
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	pass, err := function.GeneratePass(sin, md5Signature, deviceID, timestamp)
	if err != nil {
		t.Fatal(err)
	}
	tm, err := sm4.Sm4Ecb([]byte("0123456789abcdef"), []byte(timestamp+base64.StdEncoding.EncodeToString([]byte(path))), true)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, path, nil)
	for key, value := range map[string]string{
		"token": token, "token-signature": signature, "sin": sin, "md5-signature": md5Signature,
		"pass": pass, "tm": base64.StdEncoding.EncodeToString(tm),
	} {
		request.Header.Set(key, value)
	}
	return request
}

func signedProfileGateJSONRequest(t *testing.T, path, token, deviceID string, body []byte) *http.Request {
	t.Helper()
	signature := function.GenerateTokenSignature(token)
	sin, err := function.GenerateSin(body)
	if err != nil {
		t.Fatal(err)
	}
	md5Signature, err := function.GenerateMD5Signature(sin, signature, path)
	if err != nil {
		t.Fatal(err)
	}
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	pass, err := function.GeneratePass(sin, md5Signature, deviceID, timestamp)
	if err != nil {
		t.Fatal(err)
	}
	tm, err := sm4.Sm4Ecb([]byte("0123456789abcdef"), []byte(timestamp+base64.StdEncoding.EncodeToString([]byte(path))), true)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(body)))
	for key, value := range map[string]string{
		"token": token, "token-signature": signature, "sin": sin, "md5-signature": md5Signature,
		"pass": pass, "tm": base64.StdEncoding.EncodeToString(tm),
	} {
		request.Header.Set(key, value)
	}
	request.Header.Set("Content-Type", "application/json")
	return request
}

func TestMiniprogramProfileGateUsesRealTokenAuthenticationChain(t *testing.T) {
	if err := function.InitCrypto("", "", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))); err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/miniprogram/project-notes/projects"
	tests := []struct {
		name             string
		profile          miniprogramProfile
		profileErr       error
		mutateRedis      func(*miniredis.Miniredis, string)
		mutateRequest    func(*http.Request)
		wantStatus       int
		wantHandlerCalls int
	}{
		{name: "complete profile", profile: miniprogramProfile{Nickname: "用户", Avatar: "https://cdn.example.com/avatar.png"}, wantStatus: http.StatusOK, wantHandlerCalls: 1},
		{name: "invalid signature", profile: miniprogramProfile{Nickname: "用户", Avatar: "https://cdn.example.com/avatar.png"}, mutateRequest: func(r *http.Request) { r.Header.Set("token-signature", "invalid") }, wantStatus: http.StatusUnauthorized},
		{name: "expired session", profile: miniprogramProfile{Nickname: "用户", Avatar: "https://cdn.example.com/avatar.png"}, mutateRedis: func(mr *miniredis.Miniredis, sessionID string) {
			mr.SetTTL("code_session:session:"+sessionID, time.Second)
			mr.FastForward(2 * time.Second)
		}, wantStatus: http.StatusUnauthorized},
		{name: "missing avatar", profile: miniprogramProfile{Nickname: "用户"}, wantStatus: http.StatusPreconditionRequired},
		{name: "profile query failure", profileErr: errors.New("profile database unavailable"), wantStatus: http.StatusServiceUnavailable},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			db := sql.OpenDB(profileGateAuthConnector{profile: test.profile, err: test.profileErr})
			defer db.Close()
			mr := miniredis.RunT(t)
			redisClient := redis.NewClient(&redis.Options{Addr: mr.Addr()})
			defer redisClient.Close()

			session := model.CodeSession{SessionID: "profile-gate-auth-session", DeviceID: "profile-gate-device", UserID: 41}
			rawSession, err := json.Marshal(session)
			if err != nil {
				t.Fatal(err)
			}
			if err := redisClient.HSet(context.Background(), "code_session:session:"+session.SessionID, "data", rawSession).Err(); err != nil {
				t.Fatal(err)
			}
			if test.mutateRedis != nil {
				test.mutateRedis(mr, session.SessionID)
			}
			token, err := function.GenerateToken(session.SessionID)
			if err != nil {
				t.Fatal(err)
			}

			handlerCalls := 0
			router := gin.New()
			v1 := router.Group("/api/v1")
			v1.Use(
				miniprogramProfileAuthentication(TokenAuthRequired(model.NewCodeSessionRedisModel(db, redisClient))),
				miniprogramProfileCompleteness(miniprogramProfileLoaderFromModel(model.NewUserProfileModel(db))),
			)
			v1.GET("/miniprogram/project-notes/projects", func(c *gin.Context) {
				handlerCalls++
				c.JSON(http.StatusOK, gin.H{"code": 0})
			})
			request := signedProfileGateRequest(t, path, token, session.DeviceID)
			if test.mutateRequest != nil {
				test.mutateRequest(request)
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)

			if response.Code != test.wantStatus || handlerCalls != test.wantHandlerCalls {
				t.Fatalf("status=%d handler_calls=%d body=%s", response.Code, handlerCalls, response.Body.String())
			}
			if got := response.Header().Get("Cache-Control"); got != "private,no-store" {
				t.Fatalf("cache control = %q", got)
			}
		})
	}
}

func TestProjectNotePrivateRoutesKeepCompleteProfileRequirementWhenGlobalGateIsOff(t *testing.T) {
	if err := function.InitCrypto("", "", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MINIPROGRAM_PROFILE_GATE", "off")
	t.Setenv("PROJECT_NOTES_ENABLED", "true")
	requests := []struct {
		method string
		path   string
	}{
		{method: http.MethodGet, path: "/api/v1/miniprogram/project-notes/shared/note-token"},
		{method: http.MethodPost, path: "/api/v1/miniprogram/project-notes/shared/note-token/views"},
		{method: http.MethodGet, path: "/api/v1/miniprogram/project-packages/shared/package-token"},
		{method: http.MethodPost, path: "/api/v1/miniprogram/project-packages/shared/package-token/views"},
		{method: http.MethodPost, path: "/api/v1/miniprogram/project-packages/shared/package-token/versions/version-one/views"},
		{method: http.MethodGet, path: "/api/v1/miniprogram/project-notes/projects"},
	}
	profiles := []struct {
		name       string
		profile    miniprogramProfile
		wantStatus int
	}{
		{name: "missing avatar", profile: miniprogramProfile{Nickname: "客户"}, wantStatus: http.StatusPreconditionRequired},
		{name: "missing nickname", profile: miniprogramProfile{Avatar: "https://cdn.example.com/avatar.png"}, wantStatus: http.StatusPreconditionRequired},
		{name: "complete profile", profile: miniprogramProfile{Nickname: "客户", Avatar: "https://cdn.example.com/avatar.png"}, wantStatus: http.StatusOK},
	}
	for _, request := range requests {
		for _, test := range profiles {
			t.Run(request.method+" "+request.path+" "+test.name, func(t *testing.T) {
				db := sql.OpenDB(profileGateAuthConnector{profile: test.profile})
				defer db.Close()
				mr := miniredis.RunT(t)
				redisClient := redis.NewClient(&redis.Options{Addr: mr.Addr()})
				defer redisClient.Close()

				session := model.CodeSession{SessionID: "private-note-profile-session", DeviceID: "private-note-profile-device", UserID: 41}
				rawSession, err := json.Marshal(session)
				if err != nil {
					t.Fatal(err)
				}
				if err = redisClient.HSet(context.Background(), "code_session:session:"+session.SessionID, "data", rawSession).Err(); err != nil {
					t.Fatal(err)
				}
				token, err := function.GenerateToken(session.SessionID)
				if err != nil {
					t.Fatal(err)
				}

				handlerCalls := 0
				router := gin.New()
				v1 := router.Group("/api/v1")
				v1.Use(miniprogramProfileGateMiddlewares(
					TokenAuthRequired(model.NewCodeSessionRedisModel(db, redisClient)),
					miniprogramProfileLoaderFromModel(model.NewUserProfileModel(db)),
				)...)
				privateMiddlewares := projectNotePrivateMiddlewares(model.NewUserModel(db), model.NewCodeSessionRedisModel(db, redisClient))
				privateNotes := v1.Group("/miniprogram/project-notes", privateMiddlewares...)
				privatePackages := v1.Group("/miniprogram/project-packages", privateMiddlewares...)
				handle := func(c *gin.Context) {
					handlerCalls++
					c.JSON(http.StatusOK, gin.H{"code": 0})
				}
				privateNotes.GET("/shared/:token", handle)
				privateNotes.POST("/shared/:token/views", handle)
				privatePackages.GET("/shared/:token", handle)
				privatePackages.POST("/shared/:token/views", handle)
				privatePackages.POST("/shared/:token/versions/:version/views", handle)
				privateNotes.GET("/projects", handle)

				response := httptest.NewRecorder()
				var signedRequest *http.Request
				if request.method == http.MethodPost {
					signedRequest = signedProfileGateJSONRequest(t, request.path, token, session.DeviceID, []byte("{}"))
				} else {
					signedRequest = signedProfileGateRequest(t, request.path, token, session.DeviceID)
				}
				router.ServeHTTP(response, signedRequest)
				wantStatus := test.wantStatus
				if request.path == "/api/v1/miniprogram/project-notes/projects" {
					wantStatus = http.StatusOK
				}
				wantCalls := 0
				if wantStatus == http.StatusOK {
					wantCalls = 1
				}
				if response.Code != wantStatus || handlerCalls != wantCalls {
					t.Fatalf("status=%d handler_calls=%d body=%s", response.Code, handlerCalls, response.Body.String())
				}
			})
		}
	}
}

func TestMiniprogramProfileGateAIAccountOperationUsesRealAuthWithoutProfileCompletion(t *testing.T) {
	if err := function.InitCrypto("", "", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))); err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/miniprogram/user/stones"
	db := sql.OpenDB(profileGateAuthConnector{err: errors.New("AI account operation must not query profile")})
	defer db.Close()
	mr := miniredis.RunT(t)
	redisClient := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer redisClient.Close()

	session := model.CodeSession{SessionID: "ai-profile-gate-auth-session", DeviceID: "ai-profile-gate-device", UserID: 41}
	rawSession, err := json.Marshal(session)
	if err != nil {
		t.Fatal(err)
	}
	if err = redisClient.HSet(context.Background(), "code_session:session:"+session.SessionID, "data", rawSession).Err(); err != nil {
		t.Fatal(err)
	}
	token, err := function.GenerateToken(session.SessionID)
	if err != nil {
		t.Fatal(err)
	}

	handlerCalls := 0
	router := gin.New()
	v1 := router.Group("/api/v1")
	v1.Use(miniprogramProfileGateMiddlewares(
		TokenAuthRequired(model.NewCodeSessionRedisModel(db, redisClient)),
		miniprogramProfileLoaderFromModel(model.NewUserProfileModel(db)),
	)...)
	v1.GET("/miniprogram/user/stones", func(c *gin.Context) {
		handlerCalls++
		if GetTokenUserID(c) != 41 {
			t.Fatalf("authenticated user id = %d", GetTokenUserID(c))
		}
		c.JSON(http.StatusOK, gin.H{"code": 0})
	})

	valid := signedProfileGateRequest(t, path, token, session.DeviceID)
	validResponse := httptest.NewRecorder()
	router.ServeHTTP(validResponse, valid)
	if validResponse.Code != http.StatusOK || handlerCalls != 1 {
		t.Fatalf("valid incomplete-profile AI account request status=%d handler_calls=%d body=%s", validResponse.Code, handlerCalls, validResponse.Body.String())
	}
	if got := validResponse.Header().Get("Cache-Control"); got != "private,no-store" {
		t.Fatalf("AI account response cache control = %q", got)
	}

	invalid := signedProfileGateRequest(t, path, token, session.DeviceID)
	invalid.Header.Set("token-signature", "invalid")
	invalidResponse := httptest.NewRecorder()
	router.ServeHTTP(invalidResponse, invalid)
	if invalidResponse.Code != http.StatusUnauthorized || handlerCalls != 1 {
		t.Fatalf("invalid AI account request status=%d handler_calls=%d body=%s", invalidResponse.Code, handlerCalls, invalidResponse.Body.String())
	}

	missingResponse := httptest.NewRecorder()
	router.ServeHTTP(missingResponse, httptest.NewRequest(http.MethodGet, path, nil))
	if missingResponse.Code != http.StatusUnauthorized || handlerCalls != 1 {
		t.Fatalf("missing-token AI account request status=%d handler_calls=%d body=%s", missingResponse.Code, handlerCalls, missingResponse.Body.String())
	}
}

func TestTrackingEntryRealTokenRestoresProtectedProfileBoundary(t *testing.T) {
	if err := function.InitCrypto("", "", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))); err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/miniprogram/tracking/entry"
	for _, test := range []struct {
		name    string
		profile miniprogramProfile
		route   string
		want    int
	}{
		{name: "public route permits incomplete profile", route: "pages/index/index", want: http.StatusOK},
		{name: "AI browse route permits incomplete profile", route: "pages/aitools/aitools", want: http.StatusOK},
		{name: "protected route rejects incomplete profile", route: "pages/projectnoteview/projectnoteview", want: http.StatusPreconditionRequired},
		{name: "protected route permits complete profile", profile: miniprogramProfile{Nickname: "用户", Avatar: "https://cdn.example.com/avatar.png"}, route: "pages/projectnoteview/projectnoteview", want: http.StatusOK},
	} {
		t.Run(test.name, func(t *testing.T) {
			db := sql.OpenDB(profileGateAuthConnector{profile: test.profile})
			defer db.Close()
			mr := miniredis.RunT(t)
			redisClient := redis.NewClient(&redis.Options{Addr: mr.Addr()})
			defer redisClient.Close()

			session := model.CodeSession{SessionID: "tracking-profile-session", DeviceID: "tracking-profile-device", UserID: 41}
			rawSession, err := json.Marshal(session)
			if err != nil {
				t.Fatal(err)
			}
			if err = redisClient.HSet(context.Background(), "code_session:session:"+session.SessionID, "data", rawSession).Err(); err != nil {
				t.Fatal(err)
			}
			token, err := function.GenerateToken(session.SessionID)
			if err != nil {
				t.Fatal(err)
			}

			codes := model.NewCodeSessionRedisModel(db, redisClient)
			users := &model.UserModel{DB: db}
			load := miniprogramProfileLoaderFromModel(model.NewUserProfileModel(db))
			svc := tracking.New(&governanceTestStore{records: map[string]tracking.Record{}}, tracking.Config{
				Tenant: "profile-boundary", Enabled: true, DefaultOwner: "owner", ConsentVersion: "v1",
				Routes: map[string]tracking.Route{
					"pages/index/index":                     {Public: true},
					"pages/aitools/aitools":                 {Public: true},
					"pages/projectnoteview/projectnoteview": {Public: true},
				},
			})

			router := gin.New()
			v1 := router.Group("/api/v1")
			v1.Use(miniprogramProfileGateMiddlewares(TokenAuthRequired(codes), load)...)
			v1.POST("/miniprogram/tracking/entry", miniprogramOptionalAuth(codes), MiniprogramBannedBlock(users), func(c *gin.Context) {
				var input tracking.EntryInput
				if !trackingBind(c, &input) {
					return
				}
				account := GetTokenUserID(c)
				access, profileErr := miniprogramTrackingProfileAccess(c.Request.Context(), load, account, input.Route)
				if profileErr != nil {
					trackingResponse(c, nil, profileErr)
					return
				}
				entry, enterErr := svc.EnterMiniprogram(c.Request.Context(), input, account, access)
				trackingResponse(c, entry, enterErr)
			})

			body := []byte(`{"route_key":"` + test.route + `","client_instance":"tracking-profile-client","consent_version":"v1"}`)
			request := signedProfileGateJSONRequest(t, path, token, session.DeviceID, body)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != test.want {
				t.Fatalf("status=%d want=%d body=%s", response.Code, test.want, response.Body.String())
			}
			if test.want == http.StatusOK && !strings.Contains(response.Body.String(), `"account":41`) {
				t.Fatalf("account was not bound: %s", response.Body.String())
			}
		})
	}
}
