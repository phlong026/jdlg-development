package route

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"service/function"
	"service/model"
	"service/tracking"
)

// Exercise the new reuse route and collection metadata through their production
// middleware, including the signed WeChat session and live institution lookup.
func TestWorkbenchContentRoutesRecheckInstitutionAuthorization(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	t.Setenv("SHARE_WEB_ENABLED", "true")
	t.Setenv("PUBLIC_SHARE_ORIGIN", "https://www.jiadilingguang.com")
	if err := function.InitCrypto("", "", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	state := &writingAuthorizationConnector{licensed: true}
	db := sql.OpenDB(state)
	defer db.Close()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()
	session := model.CodeSession{SessionID: "workbench-content-session", DeviceID: "content-auth-test", UserID: 41}
	raw, err := json.Marshal(session)
	if err != nil {
		t.Fatal(err)
	}
	if err = rdb.HSet(ctx, "code_session:session:"+session.SessionID, "data", raw).Err(); err != nil {
		t.Fatal(err)
	}
	token, err := function.GenerateToken(session.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	store := &governanceTestStore{records: map[string]tracking.Record{}}
	svc := tracking.New(store, tracking.Config{Tenant: "workbench", Enabled: true, ContentEnabled: true, ConsentVersion: "v1", Routes: map[string]tracking.Route{trackingReaderRoute: {Public: true}}})
	router := gin.New()
	registerContentWorkbenchRoutes(router.Group("/api/v1"), svc, model.NewUserModel(db), model.NewCodeSessionRedisModel(db, rdb))
	registerPublicProjectCollectionHandlers(router.Group("/public"), svc, nil, completeTestContentIdentityPolicy())
	owner := tracking.Scope{Tenant: "workbench", Actor: 41, Owners: []string{"designer-41"}, Manage: true}
	other := tracking.Scope{Tenant: "workbench", Actor: 42, Owners: []string{"designer-42"}, Manage: true}
	ownedContent := publishCollectionRouteContent(t, svc, owner, "本人作品", "content-auth-own-publish")
	foreignContent := publishCollectionRouteContent(t, svc, other, "他人作品", "content-auth-other-publish")
	shareURL := func(content tracking.Content, actor int64) string {
		profile := tracking.MiniprogramProfileAccess{Complete: true}
		entry, err := svc.EnterMiniprogram(ctx, tracking.EntryInput{Route: trackingReaderRoute, Content: content.ID, Version: content.Version, Client: fmt.Sprintf("content-auth-%d", actor), Consent: "v1"}, actor, profile)
		if err != nil {
			t.Fatal(err)
		}
		share, err := svc.CreateMiniprogramShare(ctx, tracking.ShareInput{Route: entry.Route, Content: entry.Content, Version: entry.Version, Channel: "app_message", Key: fmt.Sprintf("content-auth-share-%d", actor)}, entry.Token, actor, profile)
		if err != nil {
			t.Fatal(err)
		}
		return "https://www.jiadilingguang.com/share/s/" + share["share_token"].(string)
	}
	ownedURL, foreignURL := shareURL(ownedContent, owner.Actor), shareURL(foreignContent, other.Actor)
	collection, err := svc.SaveProjectCollection(ctx, owner, "", tracking.ProjectCollectionDraft{Title: "已交付合集", Owner: owner.Owners[0], IdempotencyKey: "content-auth-collection", Items: []tracking.ProjectCollectionItemInput{{ContentID: ownedContent.ID, ContentVersion: ownedContent.Version}}})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.PreviewProjectCollection(ctx, owner, collection.ID, collection.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.PublishProjectCollection(ctx, owner, collection.ID, collection.Revision, preview.PreviewToken, "content-auth-collection-publish")
	if err != nil {
		t.Fatal(err)
	}
	request := func(path string, input any) *httptest.ResponseRecorder {
		t.Helper()
		var req *http.Request
		if input == nil {
			req = signedProfileGateRequest(t, path, token, session.DeviceID)
		} else {
			body, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			req = signedProfileGateJSONRequest(t, path, token, session.DeviceID, body)
		}
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, req)
		return recorder
	}
	const workbench = "/api/v1/miniprogram/workbench"
	copyInput := func(source string) map[string]string {
		return map[string]string{"source_url": source, "owner_id": owner.Owners[0], "rights": "own", "idempotency_key": "content-auth-copy"}
	}
	for _, phase := range []struct {
		name              string
		licensed, failure bool
		status            int
	}{
		{"authorized ordinary WeChat user", true, false, http.StatusOK},
		{"revoked same signed session", false, false, http.StatusForbidden},
		{"authorization outage fails closed", true, true, http.StatusServiceUnavailable},
		{"same account reauthorized", true, false, http.StatusOK},
	} {
		t.Run(phase.name, func(t *testing.T) {
			state.licensed, state.failure = phase.licensed, phase.failure
			before := store.snapshot()
			for _, target := range []struct {
				path  string
				input any
			}{
				{workbench + "/reuse-content", copyInput(ownedURL)},
				{workbench + "/contents", nil},
				{workbench + "/project-collections", nil},
				{workbench + "/project-collections/candidates", nil},
				{workbench + "/project-collections/" + collection.ID, nil},
			} {
				response := request(target.path, target.input)
				if response.Code != phase.status {
					t.Fatalf("%s: status=%d body=%s", target.path, response.Code, response.Body.String())
				}
			}
			if phase.status != http.StatusOK && !reflect.DeepEqual(before, store.snapshot()) {
				t.Fatal("denied request mutated stored works or tracking records")
			}
			if phase.status == http.StatusOK {
				before = store.snapshot()
				if response := request(workbench+"/reuse-content", copyInput(foreignURL)); response.Code != http.StatusNotFound {
					t.Fatalf("publicly readable foreign share became copyable: %d %s", response.Code, response.Body.String())
				}
				if !reflect.DeepEqual(before, store.snapshot()) {
					t.Fatal("cross-owner reuse changed stored records")
				}
			}
			// Revoking creator access must not revoke already delivered public works.
			public := workbenchRequest(t, router, http.MethodGet, fmt.Sprintf("/public/project-collections/%s/versions/%d", published.ID, published.Version), nil)
			if public.Code != http.StatusOK {
				t.Fatalf("delivered collection denied: %d %s", public.Code, public.Body.String())
			}
			out := projectCollectionRouteData[tracking.PublishedProjectCollection](t, public.Body.Bytes())
			if len(out.Items) != 1 || !out.Items[0].Available || out.Items[0].ContentID != ownedContent.ID {
				t.Fatalf("delivered source changed after creator authorization update: %#v", out.Items)
			}
		})
	}
}
