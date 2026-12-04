package tracking

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"
)

// teamMixedScope keeps the fixture permissions but switches the reader identity.
func teamMixedScope(base Scope, actor int64, owner string) Scope {
	base.Actor, base.Owners = actor, []string{owner}
	return base
}

// A live tree and its immutable card are the same directory. The live row wins,
// and the current draft count (published 4 + one more saved reference) is shown.
func TestTeamProjectCollectionsIncludePublishedDoesNotDuplicateLiveTree(t *testing.T) {
	s, owner, peer, _, _ := collectionTeamFixture(t)
	ctx := context.Background()
	works := make([]Content, 0, 5)
	for index := 0; index < 5; index++ {
		works = append(works, publishNativeReferenceContent(t, s, owner,
			"作品"+strconv.Itoa(index), "mixed-live-source-"+strconv.Itoa(index)))
	}
	root := createCollectionChapter(t, s, owner, "", "母合集", "mixed-live-root", works[:4]...)
	published := publishCollectionLevel(t, s, owner, root, "mixed-live-publish")

	discovered, err := s.DiscoverProjectCollections(ctx, peer, "", 10)
	if err != nil || len(discovered.Items) != 1 || discovered.Items[0].ID != root.ID || discovered.Items[0].ItemCount != 4 {
		t.Fatalf("snapshot fixture=%#v err=%v", discovered, err)
	}

	edit := collectionInput(owner.Owners[0], "", works...)
	edit.Title = root.Title
	edit.ExpectedRevision = published.Revision
	root, err = s.SaveProjectCollection(ctx, owner, root.ID, edit)
	if err != nil {
		t.Fatal(err)
	}
	root, err = s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, true)
	if err != nil {
		t.Fatal(err)
	}

	page, err := s.TeamProjectCollectionsIncludingPublished(ctx, peer, "", 10, owner.Actor)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("live tree duplicated by its snapshot: %#v", page.Items)
	}
	item := page.Items[0]
	if item.ID != root.ID || !item.TeamShared || item.EntryKind != "" || item.ItemCount != 5 ||
		item.Version != published.Version || item.AuthorID != strconv.FormatInt(owner.Actor, 10) {
		t.Fatalf("live item=%#v", item)
	}

	legacy, err := s.TeamProjectCollections(ctx, peer, "", 10, owner.Actor)
	if err != nil || len(legacy.Items) != 1 || legacy.Items[0].ItemCount != 5 || !legacy.Items[0].TeamShared {
		t.Fatalf("legacy page=%#v err=%v", legacy, err)
	}
}

// Published cards are a colleague feature: the author's current organization
// must contain both sides. Without the opt-in nothing changes.
func TestTeamProjectCollectionsIncludePublishedScopesPublishedCardsToOrganization(t *testing.T) {
	s, owner, peer, outsider, _ := collectionTeamFixture(t)
	ctx := context.Background()
	work := publishNativeReferenceContent(t, s, owner, "公开作品", "mixed-org-source")
	root := createCollectionChapter(t, s, owner, "", "公开合集", "mixed-org-root", work)
	published := publishCollectionLevel(t, s, owner, root, "mixed-org-publish")

	page, err := s.TeamProjectCollectionsIncludingPublished(ctx, peer, "", 10, 0)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("same organization page=%#v err=%v", page, err)
	}
	item := page.Items[0]
	if item.ID != root.ID || item.Version != published.Version ||
		item.EntryKind != projectCollectionEntryPublishedSnapshot || item.TeamShared ||
		item.ItemCount != 1 || item.AuthorID != strconv.FormatInt(owner.Actor, 10) ||
		page.Scope != "organization" || page.OrganizationID != "4" {
		t.Fatalf("published item=%#v page=%#v", item, page)
	}
	if outsiderPage, err := s.TeamProjectCollectionsIncludingPublished(ctx, outsider, "", 10, 0); err != nil || len(outsiderPage.Items) != 0 {
		t.Fatalf("external organization page=%#v err=%v", outsiderPage, err)
	}
	legacy, err := s.TeamProjectCollections(ctx, peer, "", 10, 0)
	if err != nil || len(legacy.Items) != 0 {
		t.Fatalf("legacy list leaked a published card: %#v err=%v", legacy, err)
	}
}

// A draft root has no immutable card, but the live switch still lists it.
func TestTeamProjectCollectionsIncludePublishedKeepsDraftOnlyLiveRoot(t *testing.T) {
	s, owner, peer, _, _ := collectionTeamFixture(t)
	ctx := context.Background()
	work := publishNativeReferenceContent(t, s, owner, "草稿作品", "mixed-draft-source")
	root := createCollectionChapter(t, s, owner, "", "仅草稿", "mixed-draft-root", work)
	root, err := s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	createCollectionChapter(t, s, owner, "", "未共享草稿", "mixed-draft-private", work)
	page, err := s.TeamProjectCollectionsIncludingPublished(ctx, peer, "", 10, 0)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("page=%#v err=%v", page, err)
	}
	item := page.Items[0]
	if item.ID != root.ID || !item.TeamShared || item.EntryKind != "" || item.Version != 0 || item.ItemCount != 1 {
		t.Fatalf("draft-only live item=%#v", item)
	}
}

// A child can be published while its parent stays a draft. The child keeps its
// own identifier and fixed version, and the unpublished parent adds nothing.
func TestTeamProjectCollectionsIncludePublishedShowsIndependentlyPublishedChild(t *testing.T) {
	s, owner, peer, _, _ := collectionTeamFixture(t)
	ctx := context.Background()
	work := publishNativeReferenceContent(t, s, owner, "子集作品", "mixed-child-source")
	parent := createCollectionChapter(t, s, owner, "", "父草稿", "mixed-child-parent")
	child := createCollectionChapter(t, s, owner, parent.ID, "子合集", "mixed-child-child", work)
	published := publishCollectionLevel(t, s, owner, child, "mixed-child-publish")

	page, err := s.TeamProjectCollectionsIncludingPublished(ctx, peer, "", 10, 0)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("page=%#v err=%v", page, err)
	}
	item := page.Items[0]
	if item.ID != child.ID || item.Version != published.Version ||
		item.EntryKind != projectCollectionEntryPublishedSnapshot || item.TeamShared ||
		item.ItemCount != 1 || item.AuthorName != "设计师" {
		t.Fatalf("child card=%#v", item)
	}
}

// A chapter publication is the current fixed card and replaces the older flat
// version in the mixed list.
func TestTeamProjectCollectionsIncludePublishedShowsChapterPublication(t *testing.T) {
	s, owner, peer, _, _ := collectionTeamFixture(t)
	ctx := context.Background()
	rootWork := publishNativeReferenceContent(t, s, owner, "册首作品", "mixed-chapter-root-source")
	work := publishNativeReferenceContent(t, s, owner, "章节作品", "mixed-chapter-source")
	root := createCollectionChapter(t, s, owner, "", "总册", "mixed-chapter-root", rootWork)
	chapter := createCollectionChapter(t, s, owner, root.ID, "甲章", "mixed-chapter-first", work)
	flat := publishCollectionLevel(t, s, owner, root, "mixed-chapter-flat")
	preview, err := s.PreviewProjectCollectionChapters(ctx, owner, root.ID, flat.Revision, []string{chapter.ID})
	if err != nil {
		t.Fatal(err)
	}
	book, err := s.PublishProjectCollectionChapters(ctx, owner, root.ID, flat.Revision, preview.PreviewToken, "mixed-chapter-book")
	if err != nil {
		t.Fatal(err)
	}

	page, err := s.TeamProjectCollectionsIncludingPublished(ctx, peer, "", 10, 0)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("page=%#v err=%v", page, err)
	}
	item := page.Items[0]
	if item.ID != root.ID || item.Version != book.Version ||
		item.EntryKind != projectCollectionEntryPublishedSnapshot || item.TeamShared ||
		item.ItemCount != len(book.Items) {
		t.Fatalf("chapter card=%#v book=%#v", item, book)
	}
}

// Withdrawing the root also withdraws the tree's published cards, while a
// colleague's unrelated fixed card stays visible.
func TestTeamProjectCollectionsIncludePublishedHidesWithdrawnTreeAndKeepsFriendCards(t *testing.T) {
	s, owner, peer, _, orgs := collectionTeamFixture(t)
	orgs[21] = orgs[owner.Actor]
	reader := teamMixedScope(owner, 21, "owner-reader")
	ctx := context.Background()
	work := publishNativeReferenceContent(t, s, owner, "撤回作品", "mixed-revoke-source")
	root := createCollectionChapter(t, s, owner, "", "将被撤回", "mixed-revoke-root", work)
	child := createCollectionChapter(t, s, owner, root.ID, "子集", "mixed-revoke-child", work)
	rootPublished := publishCollectionLevel(t, s, owner, root, "mixed-revoke-publish")
	childPublished := publishCollectionLevel(t, s, owner, child, "mixed-revoke-child-publish")
	root, err := s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, rootPublished.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.RevokeProjectCollection(ctx, owner, root.ID, root.Revision, "验收撤回", "mixed-revoke-request"); err != nil {
		t.Fatal(err)
	}
	friendWork := publishNativeReferenceContent(t, s, peer, "好友作品", "mixed-revoke-friend-source")
	friend := createCollectionChapter(t, s, peer, "", "好友合集", "mixed-revoke-friend-root", friendWork)
	publishCollectionLevel(t, s, peer, friend, "mixed-revoke-friend-publish")

	page, err := s.TeamProjectCollectionsIncludingPublished(ctx, reader, "", 10, 0)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != friend.ID {
		t.Fatalf("withdrawn tree mixed page=%#v err=%v", page, err)
	}
	// The child's own fixed link stays independent of the ancestor directory.
	if _, err = s.ReadPublishedProjectCollection(ctx, child.ID, childPublished.Version); err != nil {
		t.Fatalf("independent child fixed link: %v", err)
	}
}

// An explicit off hides the root and the original tree's cards. An ordinary
// save writes team_shared=false too, so the audit event must be the deciding
// fact. The immutable share link keeps working on its own.
func TestTeamProjectCollectionsIncludePublishedHidesExplicitlyClosedTree(t *testing.T) {
	s, owner, peer, _, orgs := collectionTeamFixture(t)
	orgs[21] = orgs[owner.Actor]
	reader := teamMixedScope(owner, 21, "owner-reader")
	now := s.Now()
	s.Now = func() time.Time { return now }
	ctx := context.Background()
	work := publishNativeReferenceContent(t, s, owner, "关闭作品", "mixed-close-source")
	root := createCollectionChapter(t, s, owner, "", "关闭合集", "mixed-close-root", work)
	child := createCollectionChapter(t, s, owner, root.ID, "子集", "mixed-close-child", work)
	rootPublished := publishCollectionLevel(t, s, owner, root, "mixed-close-publish")
	publishCollectionLevel(t, s, owner, child, "mixed-close-child-publish")
	root, err := s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, rootPublished.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if root, err = s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, false); err != nil {
		t.Fatal(err)
	}
	edit := collectionInput(owner.Owners[0], "", work)
	edit.Title, edit.ExpectedRevision = "关闭后改名", root.Revision
	now = now.Add(time.Minute)
	if _, err = s.SaveProjectCollection(ctx, owner, root.ID, edit); err != nil {
		t.Fatal(err)
	}

	friendWork := publishNativeReferenceContent(t, s, peer, "好友作品", "mixed-close-friend-source")
	friend := createCollectionChapter(t, s, peer, "", "好友合集", "mixed-close-friend-root", friendWork)
	publishCollectionLevel(t, s, peer, friend, "mixed-close-friend-publish")

	page, err := s.TeamProjectCollectionsIncludingPublished(ctx, reader, "", 10, 0)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != friend.ID {
		t.Fatalf("closed tree mixed page=%#v err=%v", page, err)
	}
	if _, err = s.ReadPublishedProjectCollection(ctx, root.ID, rootPublished.Version); err != nil {
		t.Fatalf("fixed share link depended on the team switch: %v", err)
	}
}

// A stored grant belongs to the organization that opened it. After a transfer
// neither the old nor the new organization may fall back to the published card.
func TestTeamProjectCollectionsIncludePublishedNeverFallsBackAcrossOrganizationTransfer(t *testing.T) {
	s, owner, peer, outsider, orgs := collectionTeamFixture(t)
	orgs[22], orgs[23] = 8, 4
	newFriend := teamMixedScope(owner, 22, "owner-new-friend")
	oldFriend := teamMixedScope(owner, 23, "owner-old-friend")
	ctx := context.Background()
	work := publishNativeReferenceContent(t, s, owner, "换绑作品", "mixed-transfer-source")
	root := createCollectionChapter(t, s, owner, "", "换绑合集", "mixed-transfer-root", work)
	published := publishCollectionLevel(t, s, owner, root, "mixed-transfer-publish")
	if _, err := s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, published.Revision, true); err != nil {
		t.Fatal(err)
	}

	oldWork := publishNativeReferenceContent(t, s, oldFriend, "旧组织好友", "mixed-transfer-old-source")
	oldCard := createCollectionChapter(t, s, oldFriend, "", "旧组织好友合集", "mixed-transfer-old-root", oldWork)
	publishCollectionLevel(t, s, oldFriend, oldCard, "mixed-transfer-old-publish")

	orgs[owner.Actor] = 8
	newWork := publishNativeReferenceContent(t, s, newFriend, "新组织好友", "mixed-transfer-new-source")
	newCard := createCollectionChapter(t, s, newFriend, "", "新组织好友合集", "mixed-transfer-new-root", newWork)
	publishCollectionLevel(t, s, newFriend, newCard, "mixed-transfer-new-publish")

	oldPage, err := s.TeamProjectCollectionsIncludingPublished(ctx, peer, "", 10, 0)
	if err != nil || len(oldPage.Items) != 1 || oldPage.Items[0].ID != oldCard.ID {
		t.Fatalf("old organization page=%#v err=%v", oldPage, err)
	}
	newPage, err := s.TeamProjectCollectionsIncludingPublished(ctx, outsider, "", 10, 0)
	if err != nil || len(newPage.Items) != 1 || newPage.Items[0].ID != newCard.ID {
		t.Fatalf("new organization page=%#v err=%v", newPage, err)
	}
	if _, err = s.TeamProjectCollection(ctx, peer, root.ID); err == nil {
		t.Fatal("old organization read the live root after transfer")
	}
	if _, err = s.TeamProjectCollection(ctx, outsider, root.ID); err == nil {
		t.Fatal("new organization read the old team grant after transfer")
	}
}

// A newer eligible card must not sit behind older ineligible cards. The old
// implementation paged each stream before filtering, so a page that already
// held an older live root skipped this card forever.
func TestTeamProjectCollectionsIncludePublishedKeepsNewerSnapshotBeforeOlderLiveRoot(t *testing.T) {
	s, owner, peer, _, _ := collectionTeamFixture(t)
	ctx := context.Background()
	base := s.Now().UTC().Truncate(time.Second)
	tick := 0
	s.Now = func() time.Time { return base.Add(time.Duration(tick) * time.Second) }
	item := publishNativeReferenceContent(t, s, owner, "合成笔记", "watermark-source")
	makeRoot := func(key string) ProjectCollection {
		return createCollectionChapter(t, s, owner, "", key, key, item)
	}
	tick = 1
	live := makeRoot("watermark-live")
	if _, err := s.SetProjectCollectionTeamSharing(ctx, owner, live.ID, live.Revision, true); err != nil {
		t.Fatal(err)
	}
	tick = 2
	hidden := makeRoot("watermark-hidden")
	hidden, err := s.SetProjectCollectionTeamSharing(ctx, owner, hidden.ID, hidden.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetProjectCollectionTeamSharing(ctx, owner, hidden.ID, hidden.Revision, false); err != nil {
		t.Fatal(err)
	}
	tick = 20
	keep := makeRoot("watermark-keep")
	publishCollectionLevel(t, s, owner, keep, "watermark-keep-publish")
	for index, key := range []string{"watermark-hidden-a", "watermark-hidden-b"} {
		tick = 30 + index
		child := createCollectionChapter(t, s, owner, hidden.ID, key, key, item)
		publishCollectionLevel(t, s, owner, child, key+"-publish")
	}
	first, err := s.TeamProjectCollectionsIncludingPublished(ctx, peer, "", 1, owner.Actor)
	if err != nil || len(first.Items) != 1 || first.Items[0].ID != keep.ID {
		t.Fatalf("page 1 lost the newer eligible card: %#v err=%v", first, err)
	}
	if first.NextCursor == "" {
		t.Fatal("older live root was not pageable")
	}
	second, err := s.TeamProjectCollectionsIncludingPublished(ctx, peer, first.NextCursor, 1, owner.Actor)
	if err != nil || len(second.Items) != 1 || second.Items[0].ID != live.ID || second.NextCursor != "" {
		t.Fatalf("page 2=%#v err=%v", second, err)
	}
}

// Same ordering regression at limit=2: three hidden published rows are newer
// than the eligible card and older live roots, and may not consume a page slot.
func TestTeamProjectCollectionsIncludePublishedPagesPastHiddenSnapshots(t *testing.T) {
	s, owner, peer, _, _ := collectionTeamFixture(t)
	ctx := context.Background()
	base := s.Now().UTC().Truncate(time.Second)
	tick := 0
	s.Now = func() time.Time { return base.Add(time.Duration(tick) * time.Second) }
	item := publishNativeReferenceContent(t, s, owner, "排序笔记", "front-source")
	lives := make([]ProjectCollection, 0, 3)
	for index := 0; index < 3; index++ {
		tick = index + 1
		key := "front-live-" + strconv.Itoa(index)
		root := createCollectionChapter(t, s, owner, "", key, key, item)
		root, err := s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, true)
		if err != nil {
			t.Fatal(err)
		}
		lives = append(lives, root)
	}
	tick = 5
	hidden := createCollectionChapter(t, s, owner, "", "隐藏树", "front-hidden")
	hidden, err := s.SetProjectCollectionTeamSharing(ctx, owner, hidden.ID, hidden.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetProjectCollectionTeamSharing(ctx, owner, hidden.ID, hidden.Revision, false); err != nil {
		t.Fatal(err)
	}
	tick = 20
	keep := createCollectionChapter(t, s, owner, "", "有效固定版", "front-keep", item)
	publishCollectionLevel(t, s, owner, keep, "front-keep-publish")
	for index := 0; index < 3; index++ {
		tick = 30 + index
		key := "front-mask-" + strconv.Itoa(index)
		child := createCollectionChapter(t, s, owner, hidden.ID, key, key, item)
		publishCollectionLevel(t, s, owner, child, key+"-publish")
	}
	want := []string{keep.ID, lives[2].ID, lives[1].ID, lives[0].ID}
	got := make([]string, 0, len(want))
	cursor := ""
	for turn := 0; turn < 4; turn++ {
		page, err := s.TeamProjectCollectionsIncludingPublished(ctx, peer, cursor, 2, owner.Actor)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range page.Items {
			got = append(got, item.ID)
		}
		cursor = page.NextCursor
		if cursor == "" {
			break
		}
	}
	if len(got) != len(want) {
		t.Fatalf("page order=%v want=%v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("page order=%v want=%v", got, want)
		}
	}
}

// Legacy 8.0.80 data persisted team_shared=false on the root and kept the only
// on/off evidence in the audit rows. That shape must stay closed, while a
// merely default-false root with no switch audit keeps its published card.
func TestTeamProjectCollectionsIncludePublishedReadsLegacySwitchAudit(t *testing.T) {
	s, owner, peer, _, _ := collectionTeamFixture(t)
	ctx := context.Background()
	now := s.Now().UTC()
	insertPublished := func(id, title string) {
		t.Helper()
		if err := s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
			collection := ProjectCollection{
				ID: id, Title: title, Owner: owner.Owners[0], Status: "published",
				Version: 1, Revision: 1, CreatorActor: owner.Actor, CreatedAt: now, UpdatedAt: now,
			}
			collection.TeamShared = false
			if err := r.Insert(projectCollectionRecord(projectCollectionKind, collection, now)); err != nil {
				return err
			}
			version := publishedProjectCollectionStored{
				PublishedProjectCollection: PublishedProjectCollection{
					ID: id, Title: title, Status: "published", Version: 1,
					Revision: 1, PublishedAt: now, Owner: owner.Owners[0],
				},
				Owner: owner.Owners[0],
			}
			row := Record{
				Kind: projectCollectionVersionKind, ID: projectCollectionVersionKey(id, 1),
				Owner: owner.Owners[0], Content: id, At: now, Payload: marshal(version),
			}
			return r.Insert(row)
		}); err != nil {
			t.Fatal(err)
		}
	}
	insertPublished("legacy-closed-root", "旧关闭合集")
	insertPublished("legacy-open-root", "旧默认合集")
	if err := s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		if err := audit(r, owner.Owners[0], "set_project_collection_team_sharing", owner.Actor, "legacy-closed-root", now, map[string]any{"revision": 1, "enabled": true}); err != nil {
			return err
		}
		return audit(r, owner.Owners[0], "set_project_collection_team_sharing", owner.Actor, "legacy-closed-root", now.Add(time.Second), map[string]any{"revision": 2, "enabled": false})
	}); err != nil {
		t.Fatal(err)
	}

	page, err := s.TeamProjectCollectionsIncludingPublished(ctx, peer, "", 10, 0)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != "legacy-open-root" {
		t.Fatalf("legacy audit shape page=%#v err=%v", page, err)
	}
}

// An ordinary save persists team_shared=false without any switch audit. That
// default must not be mistaken for an explicit close.
func TestTeamProjectCollectionsIncludePublishedKeepsOrdinarySaveDefaultFalse(t *testing.T) {
	s, owner, peer, _, _ := collectionTeamFixture(t)
	ctx := context.Background()
	work := publishNativeReferenceContent(t, s, owner, "默认保存作品", "default-false-source")
	root := createCollectionChapter(t, s, owner, "", "默认保存合集", "default-false-root", work)
	published := publishCollectionLevel(t, s, owner, root, "default-false-publish")
	edit := collectionInput(owner.Owners[0], "", work)
	edit.Title, edit.ExpectedRevision = "默认保存改名", published.Revision
	if _, err := s.SaveProjectCollection(ctx, owner, root.ID, edit); err != nil {
		t.Fatal(err)
	}
	page, err := s.TeamProjectCollectionsIncludingPublished(ctx, peer, "", 10, 0)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != root.ID {
		t.Fatalf("ordinary save hid the published card: %#v err=%v", page, err)
	}
}

// Closing a historical published root that is already team_shared=false has to
// remember the author's explicit intent; otherwise the default false looks
// like an ordinary save and the card reappears.
func TestTeamProjectCollectionsIncludePublishedRecordsExplicitCloseOnHistoricalCard(t *testing.T) {
	s, owner, peer, _, _ := collectionTeamFixture(t)
	ctx := context.Background()
	work := publishNativeReferenceContent(t, s, owner, "显式关闭作品", "explicit-off-source")
	root := createCollectionChapter(t, s, owner, "", "显式关闭合集", "explicit-off-root", work)
	published := publishCollectionLevel(t, s, owner, root, "explicit-off-publish")
	if _, err := s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, published.Revision, false); err != nil {
		t.Fatal(err)
	}
	page, err := s.TeamProjectCollectionsIncludingPublished(ctx, peer, "", 10, 0)
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("explicit off on historical card was ignored: %#v err=%v", page, err)
	}
	if _, err = s.ReadPublishedProjectCollection(ctx, root.ID, published.Version); err != nil {
		t.Fatalf("fixed share link depended on the team switch: %v", err)
	}
}

func countTeamSwitchAudits(t *testing.T, s *Service, owner, target string) int {
	t.Helper()
	count := 0
	if err := s.Store.Transaction(context.Background(), s.Config.Tenant, func(r Repository) error {
		rows, err := r.List("audit")
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.Owner != owner {
				continue
			}
			var event struct {
				Action string `json:"action"`
				Target string `json:"target"`
			}
			if json.Unmarshal(row.Payload, &event) != nil {
				return ErrUnavailable
			}
			if event.Action == "set_project_collection_team_sharing" && event.Target == target {
				count++
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return count
}

// A version-zero mother has no card of its own, but its independently published
// child is visible. The first explicit off must bump the mother's revision,
// persist the choice, hide the child and make a repeated off a no-op.
func TestTeamProjectCollectionsIncludePublishedInitialOffOnVersionZeroMother(t *testing.T) {
	s, owner, peer, _, _ := collectionTeamFixture(t)
	ctx := context.Background()
	work := publishNativeReferenceContent(t, s, owner, "独发子作品", "initial-off-source")
	mother := createCollectionChapter(t, s, owner, "", "未发布母", "initial-off-mother")
	child := createCollectionChapter(t, s, owner, mother.ID, "已发子", "initial-off-child", work)
	publishedChild := publishCollectionLevel(t, s, owner, child, "initial-off-child-publish")

	before, err := s.TeamProjectCollectionsIncludingPublished(ctx, peer, "", 10, 0)
	if err != nil || len(before.Items) != 1 || before.Items[0].ID != child.ID {
		t.Fatalf("published child before explicit off=%#v err=%v", before, err)
	}
	turned, err := s.SetProjectCollectionTeamSharing(ctx, owner, mother.ID, mother.Revision, false)
	if err != nil || turned.Revision != mother.Revision+1 || turned.TeamShared {
		t.Fatalf("first explicit off=%+v err=%v", turned, err)
	}
	if got := countTeamSwitchAudits(t, s, owner.Owners[0], mother.ID); got != 1 {
		t.Fatalf("first explicit off audits=%d", got)
	}
	hidden, err := s.TeamProjectCollectionsIncludingPublished(ctx, peer, "", 10, 0)
	if err != nil || len(hidden.Items) != 0 {
		t.Fatalf("version-zero mother did not close its published child: %#v err=%v", hidden, err)
	}

	repeated, err := s.SetProjectCollectionTeamSharing(ctx, owner, mother.ID, turned.Revision, false)
	if err != nil || repeated.Revision != turned.Revision {
		t.Fatalf("repeated explicit off=%+v err=%v", repeated, err)
	}
	if got := countTeamSwitchAudits(t, s, owner.Owners[0], mother.ID); got != 1 {
		t.Fatalf("repeated explicit off duplicated the audit: %d", got)
	}
	// The child's own fixed link remains independent of the mother's switch.
	if _, err = s.ReadPublishedProjectCollection(ctx, child.ID, publishedChild.Version); err != nil {
		t.Fatalf("independent child fixed link: %v", err)
	}
}

// The same first-choice semantics apply to a published mother: the first
// explicit off bumps the revision and writes one audit, the repeat is a no-op.
func TestTeamProjectCollectionsIncludePublishedInitialOffOnPublishedMother(t *testing.T) {
	s, owner, peer, _, _ := collectionTeamFixture(t)
	ctx := context.Background()
	work := publishNativeReferenceContent(t, s, owner, "已发母作品", "initial-on-source")
	mother := createCollectionChapter(t, s, owner, "", "已发母", "initial-on-mother", work)
	published := publishCollectionLevel(t, s, owner, mother, "initial-on-publish")

	turned, err := s.SetProjectCollectionTeamSharing(ctx, owner, mother.ID, published.Revision, false)
	if err != nil || turned.Revision != published.Revision+1 || turned.TeamShared {
		t.Fatalf("first explicit off=%+v err=%v", turned, err)
	}
	if got := countTeamSwitchAudits(t, s, owner.Owners[0], mother.ID); got != 1 {
		t.Fatalf("first explicit off audits=%d", got)
	}
	if page, err := s.TeamProjectCollectionsIncludingPublished(ctx, peer, "", 10, 0); err != nil || len(page.Items) != 0 {
		t.Fatalf("explicit off left the published card visible: %#v err=%v", page, err)
	}
	repeated, err := s.SetProjectCollectionTeamSharing(ctx, owner, mother.ID, turned.Revision, false)
	if err != nil || repeated.Revision != turned.Revision {
		t.Fatalf("repeated explicit off=%+v err=%v", repeated, err)
	}
	if got := countTeamSwitchAudits(t, s, owner.Owners[0], mother.ID); got != 1 {
		t.Fatalf("repeated explicit off duplicated the audit: %d", got)
	}
}

// Live roots and fixed cards share one keyset cursor. Equal timestamps must
// neither skip nor repeat entries, including with a member filter.
func TestTeamProjectCollectionsIncludePublishedPaginatesTiedCardsWithOneCursor(t *testing.T) {
	s, owner, peer, _, _ := collectionTeamFixture(t)
	ctx := context.Background()
	now := s.Now()
	s.Now = func() time.Time { return now }
	makePublished := func(key string) ProjectCollection {
		work := publishNativeReferenceContent(t, s, owner, "并列作品", key+"-source")
		root := createCollectionChapter(t, s, owner, "", "并列合集", key+"-root", work)
		published := publishCollectionLevel(t, s, owner, root, key+"-publish")
		// Publishing increments the master revision; the shared switch uses the
		// current revision, not the pre-publish value.
		root.Revision = published.Revision
		return root
	}
	first, second, third := makePublished("mixed-tied-a"), makePublished("mixed-tied-b"), makePublished("mixed-tied-c")
	if _, err := s.SetProjectCollectionTeamSharing(ctx, owner, third.ID, third.Revision, true); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{first.ID: true, second.ID: true, third.ID: true}
	seen := map[string]int{}
	entryKinds := map[string]string{}
	cursor := ""
	for pageIndex := 0; pageIndex < 8; pageIndex++ {
		page, err := s.TeamProjectCollectionsIncludingPublished(ctx, peer, cursor, 1, owner.Actor)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range page.Items {
			seen[item.ID]++
			entryKinds[item.ID] = item.EntryKind
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if len(seen) != len(want) {
		t.Fatalf("tied pages lost entries: seen=%v want=%v", seen, want)
	}
	for id := range want {
		if seen[id] != 1 {
			t.Fatalf("tied page repeated %s: %v", id, seen)
		}
	}
	if entryKinds[third.ID] != "" || entryKinds[first.ID] != projectCollectionEntryPublishedSnapshot || entryKinds[second.ID] != projectCollectionEntryPublishedSnapshot {
		t.Fatalf("tied entry kinds=%v", entryKinds)
	}
}
