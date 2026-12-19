package tracking

import (
	"context"
	"slices"
	"strconv"
	"testing"
)

func TestMyCollectionStatsCountDirectoryAndFixedChildrenOncePerVisitor(t *testing.T) {
	t.Run("current level", func(t *testing.T) { checkMyCollectionStatsByPublication(t, false) })
	t.Run("chapter book", func(t *testing.T) { checkMyCollectionStatsByPublication(t, true) })
}

func checkMyCollectionStatsByPublication(t *testing.T, chapters bool) {
	t.Helper()
	s, scope, first, second, _, v1 := publishedCollectionFixture(t)
	s.ResolveCollectionDiscoveryOrganization = func(context.Context, int64) (int64, error) { return 1, nil }
	scope.OrganizationID = 1
	ctx := context.Background()
	var v2 PublishedProjectCollection
	if chapters {
		a := createCollectionChapter(t, s, scope, v1.ID, "外立面", "collection-stats-chapter-a", first)
		b := createCollectionChapter(t, s, scope, a.ID, "客厅", "collection-stats-chapter-b", second)
		preview, err := s.PreviewProjectCollectionChapters(ctx, scope, v1.ID, v1.Revision, []string{a.ID, b.ID})
		if err != nil {
			t.Fatal(err)
		}
		v2, err = s.PublishProjectCollectionChapters(ctx, scope, v1.ID, v1.Revision, preview.PreviewToken, "collection-stats-book-publish")
		if err != nil {
			t.Fatal(err)
		}
	} else {
		draft := collectionInput(scope.Owners[0], "", first, second)
		draft.ExpectedRevision = v1.Revision
		draft.Title = "两套乡墅案例"
		updated, err := s.SaveProjectCollection(ctx, scope, v1.ID, draft)
		if err != nil {
			t.Fatal(err)
		}
		v2 = publishCollectionLevel(t, s, scope, updated, "collection-stats-publish")
	}
	shareToken := func(actor int64, version int) string {
		t.Helper()
		suffix := strconv.FormatInt(actor, 10) + "-" + strconv.Itoa(version)
		entered, err := s.Enter(ctx, EntryInput{
			Route: projectCollectionReaderRoute, Content: v1.ID, Version: version,
			Client: "collection-stat-sharer-" + suffix, Consent: s.Config.ConsentVersion,
		}, actor)
		if err != nil {
			t.Fatal(err)
		}
		share, err := s.CreateShare(ctx, ShareInput{
			Route: projectCollectionReaderRoute, Content: v1.ID, Version: version,
			Channel: "app_message", Key: "collection-stat-share-" + suffix,
		}, entered.Token, actor)
		if err != nil {
			t.Fatal(err)
		}
		return share["share_token"].(string)
	}
	view := func(input EntryInput, visitor int64, key string) {
		t.Helper()
		input.Client, input.Consent = "collection-stat-visitor-"+key, s.Config.ConsentVersion
		entered, err := s.Enter(ctx, input, visitor)
		if err != nil || entered.Attribution != "share" {
			t.Fatalf("entry=%+v err=%v", entered, err)
		}
		pageView := ev(s, entered, "collection-stat-view-"+key, "page_view", s.Now())
		pageView.View = "collection-stat-page-" + key
		if got := accept(t, s, entered, pageView); got[0].Status != "accepted" {
			t.Fatalf("page view rejected: %+v", got)
		}
	}
	shareToken(scope.Actor, v1.Version) // The first version has been shared but has no recorded visits.
	ownToken := shareToken(scope.Actor, v2.Version)
	view(EntryInput{Route: projectCollectionReaderRoute, Content: v2.ID, Version: v2.Version, ShareToken: ownToken}, 101, "directory")
	for i, child := range []Content{first, second} {
		view(EntryInput{Route: publishedReaderRoute, Content: child.ID, Version: child.Version,
			CollectionID: v2.ID, CollectionVersion: v2.Version, ShareToken: ownToken}, 101, "child-"+strconv.Itoa(i))
	}
	colleague := scope
	colleague.Actor++
	// 机构内容：同事只是分享过，不是他的内容。他的工作台只看得到自己分享带来的访问。
	colleague.ContentOwners = []string{}
	view(EntryInput{Route: projectCollectionReaderRoute, Content: v2.ID, Version: v2.Version,
		ShareToken: shareToken(colleague.Actor, v2.Version)}, 102, "colleague")

	filter := Filter{Route: projectCollectionReaderRoute, Content: v2.ID, ContentVersion: v2.Version}
	stats, err := s.MyContentStats(ctx, scope, scope.Actor, filter)
	if err != nil {
		t.Fatal(err)
	}
	rows := stats.Items.([]MyContentStat)
	// 这是我的合集：同事分享带来的那次访问也计入（2 位访客、4 次浏览）。
	if len(rows) != 1 || rows[0].ContentID != v2.ID || rows[0].Version != v2.Version ||
		rows[0].Visitors != 2 || rows[0].Views != 4 || rows[0].DirectoryViews != 2 || rows[0].ContentViews != 2 || rows[0].Last == nil {
		t.Fatalf("collection stats = %+v, want the scoped version with four views from two visitors", rows)
	}
	if !slices.Equal(stats.CollectionVersions, []int{v2.Version, v1.Version}) {
		t.Fatalf("version choices = %v, want both shared versions newest first", stats.CollectionVersions)
	}
	drill, err := s.MyVisitors(ctx, scope, scope.Actor, filter)
	if err != nil {
		t.Fatal(err)
	}
	visitors := myVisitorItems(t, drill)
	own, _ := findMyVisitor(visitors, "u:101")
	viaColleague, _ := findMyVisitor(visitors, "u:102")
	if len(visitors) != 2 || own.Views != 3 || viaColleague.Views != 1 {
		t.Fatalf("collection visitors = %+v", visitors)
	}

	filter.ContentVersion = v1.Version
	before, err := s.MyContentStats(ctx, scope, scope.Actor, filter)
	if err != nil {
		t.Fatal(err)
	}
	old := before.Items.([]MyContentStat)
	if len(old) != 1 || old[0].Version != v1.Version || old[0].Visitors != 0 || old[0].Views != 0 || old[0].Last != nil {
		t.Fatalf("unvisited version = %+v", old)
	}

	filter.ContentVersion = v2.Version
	colleagueStats, err := s.MyContentStats(ctx, colleague, colleague.Actor, filter)
	if err != nil {
		t.Fatal(err)
	}
	other := colleagueStats.Items.([]MyContentStat)
	if len(other) != 1 || other[0].Visitors != 1 || other[0].Views != 1 || other[0].ContentViews != 0 ||
		!slices.Equal(colleagueStats.CollectionVersions, []int{v2.Version}) {
		t.Fatalf("colleague received traffic or version choices from another actor: %+v", colleagueStats)
	}
	colleague.Actor++
	empty, err := s.MyContentStats(ctx, colleague, colleague.Actor, filter)
	if err != nil || len(empty.Items.([]MyContentStat)) != 0 || len(empty.CollectionVersions) != 0 {
		t.Fatalf("an actor without a share received collection data: %+v err=%v", empty, err)
	}
	// 同一内容的另一位所有者：即使没有分享记录，也看得到内容的全部客户访问。
	coOwner := colleague
	coOwner.Actor++
	coOwner.ContentOwners = scope.Owners
	shared, err := s.MyContentStats(ctx, coOwner, coOwner.Actor, filter)
	if err != nil {
		t.Fatal(err)
	}
	if rows := shared.Items.([]MyContentStat); len(rows) != 1 || rows[0].Visitors != 2 || rows[0].Views != 4 {
		t.Fatalf("co-owner collection stats = %+v, want the content's four views from two visitors", rows)
	}
	if _, err := s.RevokeProjectCollection(ctx, scope, v2.ID, v2.Revision, "合集访问验收", "revoke-stat-collection"); err != nil {
		t.Fatal(err)
	}
	revoked, err := s.MyContentStats(ctx, scope, scope.Actor, filter)
	if err != nil {
		t.Fatal(err)
	}
	after := revoked.Items.([]MyContentStat)
	if len(after) != 1 || after[0].Status != "已撤回" || after[0].Cover != nil || after[0].Views != 4 {
		t.Fatalf("revoked collection stats = %+v", after)
	}
}
