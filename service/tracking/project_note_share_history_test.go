package tracking

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestProjectNoteVersionShareHistoryPagesOldVersionsAndEveryStatusWithoutCredentials(t *testing.T) {
	s, scope, _ := projectNoteFixture(t)
	project, note, version, first := seedProjectNote(t, s, scope, 101)
	base := s.Now()
	shares := []ProjectNoteShare{first}
	for i := 0; i < 60; i++ {
		expiry := base.Add(4 * time.Hour)
		if i < 2 {
			expiry = base.Add(time.Minute)
		}
		share, err := s.ProjectNoteCreateLiveShare(t.Context(), scope, version.ID, expiry, fmt.Sprintf("share-history-%03d", i))
		if err != nil {
			t.Fatal(err)
		}
		shares = append(shares, share)
	}
	if err := s.ProjectNoteRevokeShare(t.Context(), scope, shares[2].ID); err != nil {
		t.Fatal(err)
	}
	s.Now = func() time.Time { return base.Add(2 * time.Minute) }
	updated, err := s.ProjectNoteSaveNote(t.Context(), scope, note.ID, ProjectNoteDraft{Title: "更新后的草稿", Body: "第二版", BodyFormat: "plain"}, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	latest, err := s.ProjectNoteFreezeVersion(t.Context(), scope, note.ID, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}
	otherShare, err := s.ProjectNoteCreateLiveShare(t.Context(), scope, latest.ID, base.Add(4*time.Hour), "latest-version-share")
	if err != nil {
		t.Fatal(err)
	}
	seen, cursor := map[string]string{}, ""
	for pageIndex := 0; ; pageIndex++ {
		page, err := s.ProjectNoteListVersionShares(t.Context(), scope, project.ID, version.ID, 7, cursor)
		if err != nil || len(page.Items) > 7 {
			t.Fatalf("page %d = %#v %v", pageIndex, page, err)
		}
		for _, item := range page.Items {
			if seen[item.ID] != "" || item.ProjectID != project.ID || item.VersionID != version.ID {
				t.Fatalf("duplicate or foreign share: %#v", item)
			}
			seen[item.ID] = item.Status
		}
		wire := string(marshal(page))
		decoded, _ := base64.RawURLEncoding.DecodeString(page.NextCursor)
		for _, secret := range []string{"share_token", "token_hash", "replayed", "share_record_id"} {
			if strings.Contains(wire, secret) || strings.Contains(string(decoded), secret) {
				t.Fatalf("credential-related field leaked: %s", secret)
			}
		}
		for _, share := range shares {
			if strings.Contains(wire, share.Token) || strings.Contains(string(decoded), hash(share.Token)) {
				t.Fatal("raw credential or internal hash appeared in history")
			}
		}
		if page.NextCursor == "" {
			break
		}
		parsed, err := decodeProjectNoteHistoryCursor(page.NextCursor, project.ID, "shares", version.ID)
		if err != nil || parsed.BeforeID != page.Items[len(page.Items)-1].ID {
			t.Fatalf("cursor must use the public share ID: %#v %v", parsed, err)
		}
		cursor = page.NextCursor
		if pageIndex > 10 {
			t.Fatal("pagination did not terminate")
		}
	}
	if len(seen) != 61 || seen[shares[0].ID] != "active" || seen[shares[1].ID] != "expired" || seen[shares[2].ID] != "revoked" || seen[otherShare.ID] != "" {
		t.Fatalf("wrong history scope/status counts: %d / %v", len(seen), seen)
	}
	page, err := s.ProjectNoteListVersionShares(t.Context(), scope, project.ID, version.ID, 1000, "")
	if err != nil || len(page.Items) != 50 || page.NextCursor == "" {
		t.Fatalf("history upper bound = %d %v", len(page.Items), err)
	}
}

func TestProjectNoteVersionShareHistoryEnforcesScopeAndVersionBoundCursor(t *testing.T) {
	s, scope, otherManager := projectNoteFixture(t)
	project, _, version, _ := seedProjectNote(t, s, scope, 101)
	if _, err := s.ProjectNoteCreateLiveShare(t.Context(), scope, version.ID, s.Now().Add(time.Hour), "extra-share-history"); err != nil {
		t.Fatal(err)
	}
	otherProject, _, otherVersion, foreignShare := seedProjectNote(t, s, scope, 102)
	first, err := s.ProjectNoteListVersionShares(t.Context(), scope, project.ID, version.ID, 1, "")
	if err != nil || first.NextCursor == "" {
		t.Fatalf("first = %#v %v", first, err)
	}
	for _, changed := range []Scope{otherManager, {Tenant: "another-tenant", Actor: scope.Actor, Owners: scope.Owners, Manage: true}, {Tenant: scope.Tenant, Actor: scope.Actor, Owners: []string{"other-owner"}, Manage: true}, {Tenant: scope.Tenant, Actor: 101, Owners: scope.Owners}} {
		if _, err = s.ProjectNoteListVersionShares(t.Context(), changed, project.ID, version.ID, 1, ""); err == nil {
			t.Fatal("unauthorized caller read share history")
		}
	}
	if _, err = s.ProjectNoteListVersionShares(t.Context(), scope, project.ID, otherVersion.ID, 1, ""); err == nil {
		t.Fatal("cross-project version was accepted")
	}
	_, err = s.ProjectNoteListVersionShares(t.Context(), scope, otherProject.ID, otherVersion.ID, 1, first.NextCursor)
	requireCreationStatus(t, err, 400)
	parsed, err := decodeProjectNoteHistoryCursor(first.NextCursor, project.ID, "shares", version.ID)
	if err != nil {
		t.Fatal(err)
	}
	parsed.BeforeID = foreignShare.ID
	tampered, _ := encodeProjectNoteHistoryCursor(parsed)
	_, err = s.ProjectNoteListVersionShares(t.Context(), scope, project.ID, version.ID, 1, tampered)
	requireCreationStatus(t, err, 400)
	for _, cursor := range []string{"bad", strings.Repeat("a", 2049)} {
		_, err = s.ProjectNoteListVersionShares(t.Context(), scope, project.ID, version.ID, 1, cursor)
		requireCreationStatus(t, err, 400)
	}
	s.IsContentOperator = func(context.Context, int64, string) (bool, error) { return false, nil }
	if _, err = s.ProjectNoteListVersionShares(t.Context(), scope, project.ID, version.ID, 1, first.NextCursor); err == nil {
		t.Fatal("pagination ignored revoked current designer grant")
	}
}

func TestProjectNoteVersionShareHistoryCanContinueAfterRevokingCursorAnchor(t *testing.T) {
	s, scope, _ := projectNoteFixture(t)
	project, _, version, _ := seedProjectNote(t, s, scope, 101)
	for i := 0; i < 3; i++ {
		if _, err := s.ProjectNoteCreateLiveShare(t.Context(), scope, version.ID, s.Now().Add(time.Hour), fmt.Sprintf("anchor-history-%02d", i)); err != nil {
			t.Fatal(err)
		}
	}
	first, err := s.ProjectNoteListVersionShares(t.Context(), scope, project.ID, version.ID, 2, "")
	if err != nil || first.NextCursor == "" {
		t.Fatal(first, err)
	}
	then := s.Now().Add(time.Second)
	s.Now = func() time.Time { return then }
	if err = s.ProjectNoteRevokeShare(t.Context(), scope, first.Items[1].ID); err != nil {
		t.Fatal(err)
	}
	second, err := s.ProjectNoteListVersionShares(t.Context(), scope, project.ID, version.ID, 2, first.NextCursor)
	if err != nil || len(second.Items) != 2 || second.NextCursor != "" {
		t.Fatalf("revoked anchor broke pagination: %#v %v", second, err)
	}
	for _, item := range second.Items {
		if item.ID == first.Items[0].ID || item.ID == first.Items[1].ID {
			t.Fatal("anchor resolution duplicated an earlier row")
		}
	}
}

func TestProjectNoteVersionShareHistorySeparatesMembershipAndIndividualLinkRevocation(t *testing.T) {
	s, scope, _ := projectNoteFixture(t)
	project, _, version, first := seedProjectNote(t, s, scope, 101)
	second, err := s.ProjectNoteCreateLiveShare(t.Context(), scope, version.ID, s.Now().Add(time.Hour), "independent-second-link")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ProjectNoteRevokeMember(t.Context(), scope, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteReadShare(t.Context(), first.Token, 101); err != nil {
		t.Fatal("removing membership incorrectly revoked a bearer link", err)
	}
	if err = s.ProjectNoteRevokeShare(t.Context(), scope, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteReadShare(t.Context(), first.Token, 101); err == nil {
		t.Fatal("revoked link still readable")
	}
	if _, err = s.ProjectNoteReadShare(t.Context(), second.Token, 101); err != nil {
		t.Fatal("revoking one link changed another", err)
	}
	page, err := s.ProjectNoteListVersionShares(t.Context(), scope, project.ID, version.ID, 30, "")
	if err != nil || len(page.Items) != 2 {
		t.Fatal(page, err)
	}
	statuses := map[string]string{}
	for _, item := range page.Items {
		statuses[item.ID] = item.Status
	}
	if statuses[first.ID] != "revoked" || statuses[second.ID] != "active" {
		t.Fatalf("incorrect history statuses after single revoke: %#v", statuses)
	}
}

type versionShareScopeStore struct {
	*memoryStore
	queries []RecordQuery
}
type versionShareScopeRepo struct {
	Repository
	store *versionShareScopeStore
}

func (s *versionShareScopeStore) ReadTransaction(ctx context.Context, tenant string, fn func(Repository) error) error {
	return s.memoryStore.ReadTransaction(ctx, tenant, func(r Repository) error { return fn(versionShareScopeRepo{Repository: r, store: s}) })
}
func (r versionShareScopeRepo) ListScoped(kind string, query RecordQuery) ([]Record, error) {
	if kind == projectNoteShareKind {
		r.store.queries = append(r.store.queries, query)
	}
	return scopedRecords(r.Repository, kind, query)
}

func TestProjectNoteVersionShareHistoryQueriesExactVersionBeforeLimit(t *testing.T) {
	s, scope, _ := projectNoteFixture(t)
	project, _, version, _ := seedProjectNote(t, s, scope, 101)
	probe := &versionShareScopeStore{memoryStore: s.Store.(*memoryStore)}
	s.Store = probe
	if _, err := s.ProjectNoteListVersionShares(t.Context(), scope, project.ID, version.ID, 7, ""); err != nil {
		t.Fatal(err)
	}
	if len(probe.queries) != 1 {
		t.Fatalf("unexpected share reads: %#v", probe.queries)
	}
	query := probe.queries[0]
	if len(query.Owners) != 1 || query.Owners[0] != project.Owner || len(query.Sessions) != 1 || query.Sessions[0] != project.ID || query.Content != version.ID || query.Limit != 8 || !query.Descending {
		t.Fatalf("history scanned outside its project/version page: %#v", query)
	}
	querySQL, args := buildScopedQuery(scope.Tenant, projectNoteShareKind, query, maxQueryRecords+1)
	for _, predicate := range []string{"r.tenant_id=?", "r.owner_id IN (?)", "r.session_id IN (?)", "r.content_id=?", "ORDER BY r.occurred_at DESC", "LIMIT ?"} {
		if !strings.Contains(querySQL, predicate) {
			t.Fatalf("SQL lost scoped pagination: %s", querySQL)
		}
	}
	if args[len(args)-1] != 8 {
		t.Fatal("SQL page was not bounded")
	}
	encoded, _ := json.Marshal(query)
	if strings.Contains(string(encoded), "token_hash") {
		t.Fatal("query metadata unexpectedly contained a token hash")
	}
}
