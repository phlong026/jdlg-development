package tracking

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestProjectNoteMemberSearchPagesAcrossScopedBatches(t *testing.T) {
	svc, scope, _ := projectNoteFixture(t)
	ctx := context.Background()
	project, err := svc.ProjectNoteCreateProject(ctx, scope, ProjectNoteProjectInput{Name: "成员搜索", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	now := svc.Now()
	for index := 1; index <= 125; index++ {
		now = now.Add(time.Second)
		svc.Now = func() time.Time { return now }
		if _, err := svc.ProjectNoteInviteMember(ctx, scope, project.ID, int64(index+100)); err != nil {
			t.Fatal(err)
		}
	}
	batches := 0
	lookup := func(_ context.Context, ids []int64) (map[int64]string, error) {
		batches++
		if len(ids) > 50 {
			t.Fatalf("unbounded profile batch: %d", len(ids))
		}
		out := map[int64]string{}
		for _, id := range ids {
			out[id] = "其他成员"
			if id%5 == 0 {
				out[id] = "  Lin 林女士  "
			}
		}
		return out, nil
	}
	seen := map[int64]bool{}
	cursor := ""
	for {
		page, err := svc.ProjectNoteListMembers(ctx, scope, project.ID, 7, cursor, " LIN 林 ", lookup)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) > 7 {
			t.Fatal("page exceeded limit")
		}
		for _, member := range page.Items {
			if member.ActorID%5 != 0 || seen[member.ActorID] {
				t.Fatalf("wrong or repeated search member: %#v", member)
			}
			seen[member.ActorID] = true
		}
		cursor = page.NextCursor
		if cursor == "" {
			break
		}
	}
	if len(seen) != 25 || batches < 4 {
		t.Fatalf("search truncated: members=%d batches=%d", len(seen), batches)
	}
	first, err := svc.ProjectNoteListMembers(ctx, scope, project.ID, 1, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	decoded, _ := base64.RawURLEncoding.DecodeString(first.NextCursor)
	var foreign projectNoteMemberCursor
	if json.Unmarshal(decoded, &foreign) != nil {
		t.Fatal("cursor is malformed")
	}
	foreign.ActorID++
	changed, _ := json.Marshal(foreign)
	if _, err := svc.ProjectNoteListMembers(ctx, scope, project.ID, 1, base64.RawURLEncoding.EncodeToString(changed), "", nil); err == nil {
		t.Fatal("accepted cursor from another manager")
	}
}

type memberQueryFailureStore struct{ *memoryStore }
type memberQueryFailureRepo struct {
	Repository
	reads int
}

func (s *memberQueryFailureStore) ReadTransaction(ctx context.Context, tenant string, fn func(Repository) error) error {
	return s.memoryStore.ReadTransaction(ctx, tenant, func(r Repository) error { return fn(&memberQueryFailureRepo{Repository: r}) })
}

func (r *memberQueryFailureRepo) ListScoped(kind string, query RecordQuery) ([]Record, error) {
	r.reads++
	if r.reads > 1 {
		return nil, ErrQueryTooLarge
	}
	return scopedRecords(r.Repository, kind, query)
}

func TestProjectNoteMemberSearchReadBudgetFailureDoesNotReturnPartialPage(t *testing.T) {
	svc, scope, _ := projectNoteFixture(t)
	ctx := context.Background()
	project, err := svc.ProjectNoteCreateProject(ctx, scope, ProjectNoteProjectInput{Name: "有界搜索", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	for actor := int64(101); actor <= 160; actor++ {
		if _, err := svc.ProjectNoteInviteMember(ctx, scope, project.ID, actor); err != nil {
			t.Fatal(err)
		}
	}
	svc.Store = &memberQueryFailureStore{svc.Store.(*memoryStore)}
	page, err := svc.ProjectNoteListMembers(ctx, scope, project.ID, 30, "", "match", func(_ context.Context, ids []int64) (map[int64]string, error) {
		return map[int64]string{ids[0]: "match"}, nil
	})
	if !errors.Is(err, ErrQueryTooLarge) || len(page.Items) != 0 || page.NextCursor != "" {
		t.Fatalf("budget failure became partial success: page=%#v err=%v", page, err)
	}
}

func TestProjectNoteActiveMemberSQLPredicatePrecedesPaging(t *testing.T) {
	query, args := buildScopedQuery("tenant-one", projectNoteMemberKind, RecordQuery{Owners: []string{"owner-a"}, Sessions: []string{"project-one"}, ProjectNoteActiveMembers: true, Descending: true, Limit: 31}, 31)
	for _, expected := range []string{"r.tenant_id=?", "r.kind=?", "r.owner_id IN (?)", "r.session_id IN (?)", "JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.active'))='true'"} {
		if !strings.Contains(query, expected) {
			t.Fatalf("missing active project scope %s: %s", expected, query)
		}
	}
	if strings.Index(query, "$.active") > strings.LastIndex(query, "LIMIT") || fmt.Sprint(args[len(args)-1]) != "31" {
		t.Fatalf("active predicate is after page: %s %#v", query, args)
	}
}
