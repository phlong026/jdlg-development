package tracking

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestWorkbenchContentOriginIsServerOwnedAndProtectsHistoricalVersions(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()

	legacy, err := s.SaveContent(ctx, scope, "", Draft{
		Title: "旧公开笔记", Body: "第一版", BodyFormat: "plain", Rights: "own", Owner: "owner-a",
	})
	if err != nil {
		t.Fatal(err)
	}
	if legacy.ContentOrigin != ContentOriginPlatform || legacy.RequiresLogin {
		t.Fatalf("direct service content did not default to platform: %#v", legacy)
	}
	preview, err := s.Preview(ctx, scope, legacy.ID, legacy.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := s.Publish(ctx, scope, legacy.ID, legacy.Revision, preview["preview_token"].(string), "legacy-origin-v1")
	if err != nil {
		t.Fatal(err)
	}
	v1 := published["content"].(Content)
	// Simulate a pre-origin production row while retaining the immutable server
	// save audit that proves it was a native workbench asset.
	if err = s.transaction(ctx, func(r Repository) error {
		master, loadErr := decode[Content](r, "content", legacy.ID)
		if loadErr != nil {
			return loadErr
		}
		version, loadErr := decode[Content](r, "version", contentKey(legacy.ID, v1.Version))
		if loadErr != nil {
			return loadErr
		}
		master.ContentOrigin, master.RequiresLogin = "", false
		version.ContentOrigin, version.RequiresLogin = "", false
		if putErr := r.Put(record("content", master.ID, master.Owner, s.Now(), persistedContent(master))); putErr != nil {
			return putErr
		}
		return r.Put(record("version", contentKey(version.ID, version.Version), version.Owner, s.Now(), persistedContent(version)))
	}); err != nil {
		t.Fatal(err)
	}
	oldCard, err := s.ReadContent(ctx, legacy.ID, v1.Version)
	if err != nil {
		t.Fatal(err)
	}
	if !ContentRequiresLogin(oldCard) || !oldCard.RequiresLogin {
		t.Fatalf("legacy editable content did not use save audit provenance: %#v", oldCard)
	}

	marked, err := s.SaveContent(ctx, scope, legacy.ID, Draft{
		Title: "旧公开笔记", Body: "第二版", BodyFormat: "plain", Rights: "own", Owner: "owner-a",
		Revision: v1.Revision, ContentOrigin: ContentOriginWorkbench,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !ContentRequiresLogin(marked) || !marked.RequiresLogin {
		t.Fatalf("marked current content did not derive access policy: %#v", marked)
	}

	oldCard, err = s.ReadContent(ctx, legacy.ID, v1.Version)
	if err != nil {
		t.Fatal(err)
	}
	if !ContentRequiresLogin(oldCard) || !oldCard.RequiresLogin {
		t.Fatalf("historical version did not inherit master provenance: %#v", oldCard)
	}

	if err = s.readTransaction(ctx, func(r Repository) error {
		master, loadErr := r.Get("content", legacy.ID)
		if loadErr != nil {
			return loadErr
		}
		version, loadErr := r.Get("version", contentKey(legacy.ID, v1.Version))
		if loadErr != nil {
			return loadErr
		}
		if !strings.Contains(string(master.Payload), `"content_origin":"workbench"`) {
			t.Fatalf("master provenance missing: %s", master.Payload)
		}
		if strings.Contains(string(version.Payload), `"content_origin"`) {
			t.Fatalf("historical snapshot was unexpectedly rewritten: %s", version.Payload)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestWorkbenchOriginUpgradeCannotBeDowngraded(t *testing.T) {
	s, scope := fixture(t)
	created, err := s.SaveContent(t.Context(), scope, "", Draft{Title: "平台稿", Body: "正文", Rights: "own", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	upgraded, err := s.SaveContent(t.Context(), scope, created.ID, Draft{
		Title: "进入工作台", Body: "正文", Rights: "own", Owner: "owner-a", Revision: created.Revision,
		ContentOrigin: ContentOriginWorkbench,
	})
	if err != nil {
		t.Fatal(err)
	}
	downgrade, err := s.SaveContent(t.Context(), scope, upgraded.ID, Draft{
		Title: "再次编辑", Body: "正文", Rights: "own", Owner: "owner-a", Revision: upgraded.Revision,
		ContentOrigin: ContentOriginPlatform,
	})
	if err != nil {
		t.Fatal(err)
	}
	if downgrade.ContentOrigin != ContentOriginWorkbench || !downgrade.RequiresLogin {
		t.Fatalf("workbench access policy was downgraded: %#v", downgrade)
	}
}

func TestExplicitPlatformContentStaysPublic(t *testing.T) {
	s, _ := fixture(t)
	now := s.Now()
	content := Content{
		ID: "platform-content", Version: 1, Revision: 1, Title: "平台内容", Type: "article",
		Status: "published", Body: "公开正文", BodyFormat: "plain", Rights: "own", Owner: "owner-a",
		CreatedAt: &now, PublishedAt: &now, ContentOrigin: ContentOriginPlatform,
	}
	if err := s.transaction(context.Background(), func(r Repository) error {
		if err := r.Insert(record("content", content.ID, content.Owner, now, persistedContent(content))); err != nil {
			return err
		}
		return r.Insert(record("version", contentKey(content.ID, content.Version), content.Owner, now, persistedContent(content)))
	}); err != nil {
		t.Fatal(err)
	}
	read, err := s.ReadContent(context.Background(), content.ID, content.Version)
	if err != nil {
		t.Fatal(err)
	}
	if ContentRequiresLogin(read) || read.RequiresLogin {
		t.Fatalf("platform content without a workbench fact was marked: %#v", read)
	}
}

func TestContentOriginCannotBeInjectedThroughDraftJSON(t *testing.T) {
	var draft Draft
	if err := json.Unmarshal([]byte(`{"title":"伪造","content_origin":"workbench","requires_login":true}`), &draft); err != nil {
		t.Fatal(err)
	}
	if draft.ContentOrigin != "" {
		t.Fatalf("client injected content origin %q", draft.ContentOrigin)
	}
}

func TestSharedMediaPolicyUsesOnlyActivePublicationsByTheMediaOwner(t *testing.T) {
	s, _ := fixture(t)
	now := s.Now()
	mediaID := strings.Repeat("m", 32)
	asset := Asset{ID: mediaID, Kind: "image", MIME: "image/png"}
	content := func(id, owner, origin, status, kind string) Content {
		return Content{ID: id, Version: 1, Revision: 1, Status: status, Type: kind, Owner: owner, ContentOrigin: origin, Media: []Asset{asset}, CreatedAt: &now, PublishedAt: &now}
	}
	workbench := content("shared-workbench", "owner-a", ContentOriginWorkbench, "published", "article")
	platform := content("shared-platform", "owner-a", ContentOriginPlatform, "published", "article")
	otherOwner := content("shared-other-owner", "owner-b", ContentOriginPlatform, "published", "article")
	draft := content("shared-draft", "owner-a", ContentOriginPlatform, "draft", "article")
	document := content("shared-document", "owner-a", ContentOriginPlatform, "published", "document")
	if err := s.transaction(context.Background(), func(r Repository) error {
		if err := r.Put(record("media", mediaID, "owner-a", now, asset)); err != nil {
			return err
		}
		for _, item := range []Content{workbench, platform, otherOwner, draft, document} {
			if err := r.Put(record("content", item.ID, item.Owner, now, persistedContent(item))); err != nil {
				return err
			}
			if err := r.Put(record("version", contentKey(item.ID, item.Version), item.Owner, now, persistedContent(item))); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if required, err := s.PublicMediaRequiresLogin(context.Background(), mediaID); err != nil || required {
		t.Fatalf("active platform publication did not keep shared bytes public: required=%v err=%v", required, err)
	}
	if err := s.transaction(context.Background(), func(r Repository) error {
		return r.Put(record("content_revoked", platform.ID, platform.Owner, now, map[string]bool{"revoked": true}))
	}); err != nil {
		t.Fatal(err)
	}
	if required, err := s.PublicMediaRequiresLogin(context.Background(), mediaID); err != nil || !required {
		t.Fatalf("draft, document and other-owner references bypassed the workbench gate: required=%v err=%v", required, err)
	}
}

type legacyLookupCountingRepo struct {
	Repository
	lookups, lists int
}

func (r *legacyLookupCountingRepo) LegacyWorkbenchContent(id, owner string) (bool, error) {
	r.lookups++
	return id == "legacy-content-one", nil
}
func (r *legacyLookupCountingRepo) List(kind string) ([]Record, error) {
	r.lists++
	return nil, nil
}

// 读事务里的仓储都套着一层带查询预算的包装。早期内容的「是否需要登录」判断必须穿过包装
// 用到按索引查的那个实现；断言落在包装上时永远不成立，每次都退回去读整张审计表——
// 线上审计表约 2.8 万行，素材列表第一页就撞上 3 万行的预算返回 422。
func TestContentRequiresLoginReachesTheIndexedLegacyLookupThroughTheBoundedWrapper(t *testing.T) {
	root := &legacyLookupCountingRepo{Repository: &memoryRepo{data: map[string]Record{}}}
	legacy := Content{ID: "legacy-content-one", Owner: "owner-a"}
	for name, repo := range map[string]Repository{"unwrapped": root, "bounded": boundedQueryRepository(root), "read query": func() Repository {
		var wrapped Repository
		boundedTransaction(func(_ context.Context, fn func(Repository) error) error {
			return fn(root)
		}, context.Background(), func(r Repository) error { wrapped = r; return nil })
		return wrapped
	}()} {
		required, err := contentRequiresLoginIn(repo, legacy)
		if err != nil || !required {
			t.Fatalf("%s: required=%v err=%v", name, required, err)
		}
	}
	if root.lookups != 3 || root.lists != 0 {
		t.Fatalf("indexed lookups=%d audit lists=%d", root.lookups, root.lists)
	}
}
