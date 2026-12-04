package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
)

// Each member has a separate content owner, as in the mini-program workbench.
func collectionTeamFixture(t *testing.T) (*Service, Scope, Scope, Scope, map[int64]int64) {
	t.Helper()
	s, owner := fixture(t)
	peer, outsider := owner, owner
	peer.Actor, peer.Owners = 12, []string{"owner-peer"}
	outsider.Actor, outsider.Owners = 19, []string{"owner-other"}
	orgs := map[int64]int64{owner.Actor: 4, peer.Actor: 4, outsider.Actor: 8}
	s.ResolveCollectionDiscoveryOrganization = func(_ context.Context, id int64) (int64, error) { return orgs[id], nil }
	s.ResolveCollectionDiscoveryMembers = func(_ context.Context, viewer, member, _ int64, _ int) ([]ProjectCollectionDiscoveryMember, error) {
		if viewer != member && orgs[viewer] > 0 && orgs[viewer] == orgs[member] {
			return []ProjectCollectionDiscoveryMember{{MemberID: strconv.FormatInt(member, 10), DisplayName: "设计师"}}, nil
		}
		return nil, nil
	}
	return s, owner, peer, outsider, orgs
}

func TestTeamProjectCollectionInheritsLiveTreeAndCountsReadableNotes(t *testing.T) {
	s, owner, peer, outsider, _ := collectionTeamFixture(t)
	ctx := context.Background()
	fixed := publishNativeReferenceContent(t, s, owner, "作品", "team-note-published")
	other := publishNativeReferenceContent(t, s, owner, "另一篇作品", "team-note-published-other")
	root := createCollectionChapter(t, s, owner, "", "母合集", "team-root", fixed)
	child := createCollectionChapter(t, s, owner, root.ID, "子合集", "team-child", fixed, other)
	empty := createCollectionChapter(t, s, owner, child.ID, "空目录", "team-empty")
	draft, err := s.SaveContent(ctx, owner, "", Draft{Title: "仅归档草稿", Body: "草稿正文", BodyFormat: "plain", Rights: "own", Owner: root.Owner})
	if err != nil {
		t.Fatal(err)
	}
	asset := Asset{ID: "team-pdf-asset", Kind: "document", MIME: "application/pdf", URL: "/api/v1/miniprogram/tracking/media/team-pdf-asset"}
	if err = s.AddMedia(ctx, owner, asset, root.Owner); err != nil {
		t.Fatal(err)
	}
	doc, err := s.SaveContent(ctx, owner, "", Draft{Title: "私有PDF", Body: `{"schema":1,"media_id":"team-pdf-asset"}`, BodyFormat: "document_v1", Owner: root.Owner, Rights: "own", MediaIDs: []string{asset.ID}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.OrganizeProjectCollections(ctx, owner, ProjectCollectionOrganizeRequest{
		Items:   []ProjectCollectionItemInput{{ContentID: draft.ID}, {ContentID: doc.ID}},
		Changes: []ProjectCollectionChange{{CollectionID: child.ID, ExpectedRevision: child.Revision, Operation: "add"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err = s.TeamProjectCollection(ctx, peer, root.ID); err == nil {
		t.Fatal("legacy root shared without opt-in")
	}
	if _, err = s.SetProjectCollectionTeamSharing(ctx, owner, child.ID, child.Revision, true); err == nil {
		t.Fatal("independent child switch")
	}
	if _, err = s.SetProjectCollectionTeamSharing(ctx, peer, root.ID, root.Revision, true); err == nil {
		t.Fatal("peer changed owner switch")
	}
	root, err = s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, true)
	if err != nil || !root.TeamShared || root.Status != "draft" || root.Version != 0 {
		t.Fatalf("toggle=%+v err=%v", root, err)
	}
	check := func(total, childCount int) {
		t.Helper()
		tree, err := s.TeamProjectCollection(ctx, peer, root.ID)
		if err != nil || tree.ItemCount != total || len(tree.Folders) != 3 {
			t.Fatalf("tree=%+v err=%v", tree, err)
		}
		for _, folder := range tree.Folders {
			switch folder.ID {
			case root.ID:
				if folder.ParentID != "" || len(folder.Items) != 1 {
					t.Fatalf("root=%+v", folder)
				}
			case child.ID:
				if folder.ParentID != root.ID || len(folder.Items) != childCount {
					t.Fatalf("child=%+v", folder)
				}
			case empty.ID:
				if folder.ParentID != child.ID || folder.Items == nil || len(folder.Items) != 0 {
					t.Fatalf("empty=%+v", folder)
				}
			default:
				t.Fatalf("unknown folder=%+v", folder)
			}
		}
		data, _ := json.Marshal(tree)
		if strings.Contains(string(data), doc.ID) || strings.Contains(string(data), "team-pdf-asset") {
			t.Fatalf("private PDF in response: %s", data)
		}
		page, err := s.TeamProjectCollections(ctx, peer, "", 10, owner.Actor)
		if err != nil || len(page.Items) != 1 || page.Items[0].ID != root.ID || page.Items[0].ItemCount != total || page.Items[0].AuthorName != "设计师" {
			t.Fatalf("page=%+v err=%v", page, err)
		}
	}
	check(3, 3)
	if _, err = s.DeleteCreatedContent(ctx, owner, draft.ID, draft.Revision); err != nil {
		t.Fatal(err)
	}
	check(2, 2)
	if _, err = s.DeleteCreatedContent(ctx, owner, other.ID, other.Revision); err != nil {
		t.Fatal(err)
	}
	check(1, 1)
	if _, err = s.TeamProjectCollection(ctx, outsider, root.ID); err == nil {
		t.Fatal("other organization read team")
	}
	if _, err = s.TeamProjectCollection(ctx, peer, child.ID); err == nil {
		t.Fatal("child ID used as standalone root")
	}
	if _, err = s.ReadPublishedProjectCollection(ctx, root.ID, 1); err == nil {
		t.Fatal("team toggle published a public version")
	}
	root, err = s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, false)
	if err != nil || root.TeamShared {
		t.Fatalf("disable=%+v err=%v", root, err)
	}
	if _, err = s.TeamProjectCollection(ctx, peer, root.ID); err == nil {
		t.Fatal("old team link survived switch off")
	}
}

func TestTeamProjectCollectionScopeMoveAndManagementState(t *testing.T) {
	s, owner, peer, outsider, orgs := collectionTeamFixture(t)
	ctx := context.Background()
	public := publishNativeReferenceContent(t, s, owner, "固定作品", "team-public-note")
	root := createCollectionChapter(t, s, owner, "", "已有公开链接", "team-public-root", public)
	snapshot := publishCollectionLevel(t, s, owner, root, "team-public-snapshot")
	root, _ = s.ProjectCollection(ctx, owner, root.ID)
	if _, err := s.TeamProjectCollection(ctx, peer, root.ID); err == nil {
		t.Fatal("public version implicitly enabled team sharing")
	}
	root, err := s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision-1, false); err == nil {
		t.Fatal("stale write")
	}
	orgs[owner.Actor] = orgs[outsider.Actor]
	for _, viewer := range []Scope{peer, outsider} {
		if _, err = s.TeamProjectCollection(ctx, viewer, root.ID); err == nil {
			t.Fatal("shared into old or new organization after transfer")
		}
		if page, e := s.TeamProjectCollections(ctx, viewer, "", 10, 0); e != nil || len(page.Items) != 0 {
			t.Fatalf("transferred root listed %+v %v", page, e)
		}
	}
	if got, e := s.ProjectCollection(ctx, owner, root.ID); e != nil || got.TeamShared {
		t.Fatalf("old organization switch appeared enabled: %+v %v", got, e)
	}
	if page, e := s.ProjectCollections(ctx, owner, "", 20); e != nil || len(page.Items) != 1 || page.Items[0].TeamShared {
		t.Fatalf("owner list=%+v err=%v", page, e)
	}
	root, err = s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.TeamProjectCollection(ctx, outsider, root.ID); err != nil {
		t.Fatal(err)
	}
	destination := createCollectionChapter(t, s, owner, "", "另一个合集", "team-destination")
	move := collectionInput(root.Owner, "", public)
	move.ExpectedRevision, move.ParentID = root.Revision, &destination.ID
	root, err = s.SaveProjectCollection(ctx, owner, root.ID, move)
	if err != nil || root.TeamShared || root.DirectCount != 1 || root.TotalCount != 1 {
		t.Fatalf("move=%+v err=%v", root, err)
	}
	move.ExpectedRevision, move.ParentID = root.Revision, collectionParent("")
	root, err = s.SaveProjectCollection(ctx, owner, root.ID, move)
	if err != nil || root.TeamShared {
		t.Fatalf("moved back root=%+v err=%v", root, err)
	}
	if _, err = s.TeamProjectCollection(ctx, outsider, root.ID); err == nil {
		t.Fatal("move restored old switch")
	}
	if _, err = s.ReadPublishedProjectCollection(ctx, root.ID, snapshot.Version); err != nil {
		t.Fatalf("public snapshot affected by team actions: %v", err)
	}
}

// A shared collection must not fall back to team_shared=false when the author's
// organization cannot be read. Only a lapsed membership is a legitimate
// unshared answer; database and server failures reach the management caller.
func TestProjectCollectionManagementReadsSurfaceOrganizationFailures(t *testing.T) {
	s, owner, _, _, _ := collectionTeamFixture(t)
	ctx := context.Background()
	public := publishNativeReferenceContent(t, s, owner, "固定作品", "team-read-org-fault-note")
	root := createCollectionChapter(t, s, owner, "", "公开并共享", "team-read-org-fault-root", public)
	publishCollectionLevel(t, s, owner, root, "team-read-org-fault-snapshot")
	root, err := s.ProjectCollection(ctx, owner, root.ID)
	if err != nil {
		t.Fatal(err)
	}
	root, err = s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, true)
	if err != nil || !root.TeamShared {
		t.Fatalf("share=%+v err=%v", root, err)
	}

	dbErr := errors.New("organization query failed")
	s.ResolveCollectionDiscoveryOrganization = func(context.Context, int64) (int64, error) { return 0, dbErr }
	if _, err = s.ProjectCollections(ctx, owner, "", 20); !errors.Is(err, dbErr) {
		t.Fatalf("list hid organization failure: %v", err)
	}
	if _, err = s.ProjectCollection(ctx, owner, root.ID); !errors.Is(err, dbErr) {
		t.Fatalf("detail hid organization failure: %v", err)
	}

	serverErr := fail(500, "组织查询失败")
	s.ResolveCollectionDiscoveryOrganization = func(context.Context, int64) (int64, error) { return 0, serverErr }
	if _, err = s.ProjectCollections(ctx, owner, "", 20); !errors.Is(err, serverErr) {
		t.Fatalf("list hid server failure: %v", err)
	}
	if _, err = s.ProjectCollection(ctx, owner, root.ID); !errors.Is(err, serverErr) {
		t.Fatalf("detail hid server failure: %v", err)
	}

	// A missing or expired membership keeps management usable, without claiming
	// the stored grant is effective.
	s.ResolveCollectionDiscoveryOrganization = func(context.Context, int64) (int64, error) { return 0, nil }
	page, err := s.ProjectCollections(ctx, owner, "", 20)
	if err != nil || len(page.Items) != 1 || page.Items[0].TeamShared {
		t.Fatalf("list without organization=%+v err=%v", page, err)
	}
	detail, err := s.ProjectCollection(ctx, owner, root.ID)
	if err != nil || detail.TeamShared {
		t.Fatalf("detail without organization=%+v err=%v", detail, err)
	}
}

// An unshared collection never consults the author's organization, so a
// management read stays available even while that lookup is broken.
func TestUnsharedProjectCollectionManagementNeverResolvesOrganization(t *testing.T) {
	s, owner := fixture(t)
	ctx := context.Background()
	public := publishNativeReferenceContent(t, s, owner, "固定作品", "team-unshared-org-fault-note")
	root := createCollectionChapter(t, s, owner, "", "未共享", "team-unshared-org-fault-root", public)
	resolved := false
	s.ResolveCollectionDiscoveryOrganization = func(context.Context, int64) (int64, error) {
		resolved = true
		return 0, errors.New("unshared management must not resolve an organization")
	}
	page, err := s.ProjectCollections(ctx, owner, "", 20)
	if err != nil || len(page.Items) != 1 || page.Items[0].TeamShared {
		t.Fatalf("unshared list=%+v err=%v", page, err)
	}
	detail, err := s.ProjectCollection(ctx, owner, root.ID)
	if err != nil || detail.TeamShared {
		t.Fatalf("unshared detail=%+v err=%v", detail, err)
	}
	if resolved {
		t.Fatal("unshared management resolved an organization")
	}
}

// The team reader hides a real identity/eligibility answer as a 404, but must
// not turn a database or server failure into a stale "not found" link.
func TestTeamProjectCollectionReaderOnlyHidesMissingOrganization(t *testing.T) {
	s, owner, peer, _, orgs := collectionTeamFixture(t)
	ctx := context.Background()
	public := publishNativeReferenceContent(t, s, owner, "固定作品", "team-reader-org-fault-note")
	root := createCollectionChapter(t, s, owner, "", "共享母级", "team-reader-org-fault-root", public)
	root, err := s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, true)
	if err != nil {
		t.Fatal(err)
	}

	serverErr := fail(503, "组织查询失败")
	s.ResolveCollectionDiscoveryOrganization = func(context.Context, int64) (int64, error) { return 0, serverErr }
	if _, err = s.TeamProjectCollection(ctx, peer, root.ID); !errors.Is(err, serverErr) {
		t.Fatalf("creator lookup hid server failure: %v", err)
	}

	dbErr := errors.New("organization query failed")
	s.ResolveCollectionDiscoveryOrganization = func(_ context.Context, actor int64) (int64, error) {
		if actor == owner.Actor {
			return orgs[owner.Actor], nil
		}
		return 0, dbErr
	}
	if _, err = s.TeamProjectCollection(ctx, peer, root.ID); !errors.Is(err, dbErr) {
		t.Fatalf("viewer lookup hid database failure: %v", err)
	}

	s.ResolveCollectionDiscoveryOrganization = func(context.Context, int64) (int64, error) {
		return 0, fail(403, "当前账号不在有效组织中")
	}
	_, err = s.TeamProjectCollection(ctx, peer, root.ID)
	var known *Error
	if !errors.As(err, &known) || known.Status != 404 {
		t.Fatalf("ineligible reader should stay hidden: %v", err)
	}
}

// The colleague directory shares the reader's rule: a lapsed membership hides
// the author from the list, while an organization lookup failure must not turn
// into an empty success page.
func TestTeamProjectCollectionsSurfacesOrganizationFailures(t *testing.T) {
	s, owner, peer, _, orgs := collectionTeamFixture(t)
	ctx := context.Background()
	public := publishNativeReferenceContent(t, s, owner, "固定作品", "team-list-org-fault-note")
	root := createCollectionChapter(t, s, owner, "", "共享母级", "team-list-org-fault-root", public)
	if _, err := s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, true); err != nil {
		t.Fatal(err)
	}
	page, err := s.TeamProjectCollections(ctx, peer, "", 10, 0)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != root.ID {
		t.Fatalf("baseline list=%+v err=%v", page, err)
	}

	serverErr := fail(503, "组织查询失败")
	s.ResolveCollectionDiscoveryOrganization = func(_ context.Context, actor int64) (int64, error) {
		if actor == owner.Actor {
			return 0, serverErr
		}
		return orgs[actor], nil
	}
	if _, err = s.TeamProjectCollections(ctx, peer, "", 10, 0); !errors.Is(err, serverErr) {
		t.Fatalf("list hid author organization failure: %v", err)
	}

	s.ResolveCollectionDiscoveryOrganization = func(_ context.Context, actor int64) (int64, error) {
		if actor == owner.Actor {
			return 0, fail(403, "当前账号不在有效组织中")
		}
		return orgs[actor], nil
	}
	page, err = s.TeamProjectCollections(ctx, peer, "", 10, 0)
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("ineligible author should be excluded: %+v err=%v", page, err)
	}
}
