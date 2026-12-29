package route

import (
	"context"
	"net/http"
	"testing"
)

func TestEightPublicBrowseDoesNotGrantPrivateActions(t *testing.T) {
	calls := 0
	router := profileGateTestRouter(t, func(context.Context, int64) (miniprogramProfile, error) {
		calls++
		return miniprogramProfile{}, nil
	})
	const root = "/api/v1/miniprogram/"
	for _, tc := range []struct {
		method, path, token string
		status, loads       int
	}{
		{"GET", "templates/9", "", http.StatusOK, 0},
		{"POST", "templates/9/like", "", http.StatusUnauthorized, 0},
		{"GET", "project-notes/projects", "", http.StatusUnauthorized, 0},
		{"GET", "templates/9", "valid", http.StatusOK, 0},
		{"POST", "templates/9/like", "valid", http.StatusPreconditionRequired, 1},
		{"GET", "project-notes/projects", "valid", http.StatusPreconditionRequired, 2},
		{"GET", "templates/9", "", http.StatusOK, 2},
	} {
		w := profileGateRequest(router, tc.method, root+tc.path, tc.token)
		if w.Code != tc.status || calls != tc.loads {
			t.Fatalf("%s %s: status=%d loads=%d want=%d/%d", tc.method, tc.path, w.Code, calls, tc.status, tc.loads)
		}
	}
}
