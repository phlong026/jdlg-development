package tracking

import (
	"context"
	"net/http"
	"testing"
)

func miniprogramBoundaryFixture(t *testing.T) *Service {
	t.Helper()
	service, _ := fixture(t)
	for _, route := range []string{"pages/index/index", "pages/template/template", "pages/templatesquaredetails/templatesquaredetails", "pages/distribution/distribution", "pages/contentreader/contentreader", "pages/collectionreader/collectionreader", "pages/designerhome/designerhome", "pages/inspirationdetail/inspirationdetail", "pages/report/landing", "pages/projectnoteview/projectnoteview", "pages/aitools/aitools", "pages/aitooldetail/aitooldetail", "pages/aitoolworkbench/aitoolworkbench", "pages/aigenerate/aigenerate", "pages/aivideo/aivideo", "pages/aicost/aicost", "pages/newminnantool/newminnantool", "pages/allrounddesign/allrounddesign"} {
		service.Config.Routes[route] = Route{Title: route, Public: true}
	}
	return service
}

func TestEnterMiniprogramRestrictsOnlyAnonymousRoutes(t *testing.T) {
	service := miniprogramBoundaryFixture(t)
	service.ResolveLegacy = func(route string, id int64) (LegacyMetadata, error) {
		if route != "pages/templatesquaredetails/templatesquaredetails" || id != 9 {
			return LegacyMetadata{}, fail(http.StatusNotFound, "原内容不可访问")
		}
		return LegacyMetadata{Title: "公开模板", Type: "template", VersionSeed: "published-template-9"}, nil
	}
	input := func(route, client string) EntryInput {
		content := ""
		if route == "pages/templatesquaredetails/templatesquaredetails" {
			content = LegacyID(route, 9)
		}
		return EntryInput{Route: route, Content: content, Client: client, Anonymous: "anonymous-boundary", Consent: "v1"}
	}
	publicRoutes := []string{"pages/index/index", "pages/template/template", "pages/templatesquaredetails/templatesquaredetails", "pages/distribution/distribution"}
	publicClients := []string{"client-public-0001", "client-public-0002", "client-public-0003", "client-public-0004"}
	for index, route := range publicRoutes {
		entry, err := service.EnterMiniprogram(context.Background(), input(route, publicClients[index]), 0)
		if err != nil || entry.Account != 0 || entry.Route != route || entry.Token == "" {
			t.Fatalf("anonymous public entry route=%s entry=%+v err=%v", route, entry, err)
		}
	}
	if _, err := service.EnterMiniprogram(context.Background(), input("pages/report/landing", "client-protected-anon"), 0); trackingErrorStatus(err) != http.StatusUnauthorized {
		t.Fatalf("anonymous protected entry status=%d err=%v", trackingErrorStatus(err), err)
	}
	if _, err := service.EnterMiniprogram(context.Background(), input("pages/report/landing", "client-protected-incomplete"), 42, MiniprogramProfileAccess{}); trackingErrorStatus(err) != http.StatusPreconditionRequired {
		t.Fatalf("incomplete authenticated entry status=%d err=%v", trackingErrorStatus(err), err)
	}
	if _, err := service.EnterMiniprogram(context.Background(), input("pages/projectnoteview/projectnoteview", "client-note-missing-avatar"), 42, MiniprogramProfileAccess{}); trackingErrorStatus(err) != http.StatusPreconditionRequired {
		t.Fatalf("note missing avatar status=%d err=%v", trackingErrorStatus(err), err)
	}
	if entry, err := service.EnterMiniprogram(context.Background(), input("pages/report/landing", "client-protected-user"), 42, MiniprogramProfileAccess{Complete: true}); err != nil || entry.Account != 42 {
		t.Fatalf("authenticated entry=%+v err=%v", entry, err)
	}
}

func TestPublishedReadersAreMiniprogramPublicRoutes(t *testing.T) {
	for _, route := range []string{"pages/contentreader/contentreader", "pages/collectionreader/collectionreader", "pages/designerhome/designerhome", "pages/inspirationdetail/inspirationdetail"} {
		if !MiniprogramPublicRoute(route) {
			t.Fatalf("published reader %s requires a profile gate", route)
		}
	}
	if MiniprogramPublicRoute("pages/projectnoteview/projectnoteview") {
		t.Fatal("directed project-note reader became public")
	}
}

func TestWorkbenchVisitNeedsConfirmedAccountIncludingEarlierAnonymousEntries(t *testing.T) {
	ctx := context.Background()
	s, owner := fixture(t)
	note := publishMaterial(t, s, owner, "公开发布的图文笔记")
	in := EntryInput{Route: publishedReaderRoute, Content: note.ID, Version: note.Version, Client: "workbench-visitor", Consent: "v1"}
	old, err := s.EnterMiniprogram(ctx, in, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.SaveContent(ctx, owner, note.ID, Draft{Title: note.Title, Body: "保留旧版分享", Rights: "own", Owner: note.Owner, Revision: note.Revision, ContentOrigin: ContentOriginWorkbench})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.EnterMiniprogram(ctx, in, 0); trackingErrorStatus(err) != http.StatusUnauthorized {
		t.Errorf("new anonymous entry after workbench mark: %v", err)
	}
	if _, err = s.EnterMiniprogram(ctx, in, 81); trackingErrorStatus(err) != http.StatusPreconditionRequired {
		t.Errorf("entry before profile confirmation: %v", err)
	}
	event := ev(s, old, "workbench-old-open", "page_view", s.Now())
	results, err := s.AcceptMiniprogram(ctx, old.Token, []Event{event}, 0)
	if err == nil && (len(results) != 1 || results[0].Status != "rejected") {
		t.Errorf("queued anonymous page view accepted after workbench mark: %#v", results)
	}
	complete := MiniprogramProfileAccess{Complete: true}
	reader, err := s.EnterMiniprogram(ctx, in, 81, complete)
	if err != nil || reader.Visitor != actorVisitorKey(81) || reader.Version != note.Version {
		t.Fatalf("named reader of fixed version: %#v %v", reader, err)
	}
	event = ev(s, reader, "workbench-confirmed-open", "page_view", s.Now())
	results, err = s.AcceptMiniprogram(ctx, reader.Token, []Event{event}, 81, complete)
	if err != nil || len(results) != 1 || results[0].Status != "accepted" {
		t.Fatalf("confirmed read not accepted: %#v %v", results, err)
	}
}

func TestConfirmedWorkbenchViewIsOneNamedOpenWithOptionalAnalysisOff(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	note := publishMaterial(t, s, scope, "客户确认查看的笔记")
	if _, err := s.SaveContent(ctx, scope, note.ID, Draft{Title: note.Title, Body: "工作台笔记", Rights: "own", Owner: note.Owner, Revision: note.Revision, ContentOrigin: ContentOriginWorkbench}); err != nil {
		t.Fatal(err)
	}
	sender, err := s.CreateConsoleShare(ctx, ShareInput{Route: publishedReaderRoute, Content: note.ID, Version: note.Version, Key: "confirmed-only-share"}, scope.Actor)
	if err != nil {
		t.Fatal(err)
	}
	profile := MiniprogramProfileAccess{Complete: true}
	in := EntryInput{Route: publishedReaderRoute, Content: note.ID, Version: note.Version, Client: "confirmed-card-open-0001", Consent: "workbench_view_v1", ShareToken: sender["share_token"].(string)}
	en, err := s.EnterMiniprogram(ctx, in, 84, profile)
	if err != nil || en.Visitor != actorVisitorKey(84) || en.Share != sender["share_id"] {
		t.Fatalf("confirmed single open should retain its reader and share: %#v %v", en, err)
	}
	event := ev(s, en, in.Client, "page_view", s.Now())
	event.View = in.Client
	result, err := s.AcceptMiniprogram(ctx, en.Token, []Event{event, event}, 84, profile)
	if err != nil || len(result) != 2 || result[0].Status != "accepted" || result[1].Status != "duplicate" {
		t.Fatalf("expected exactly one named open across retries: %#v %v", result, err)
	}
	for _, kind := range []string{"page_view", "visible_segment", "video_progress"} {
		extra := ev(s, en, "additional-workbench-event", kind, s.Now())
		extra.View = in.Client
		got, e := s.AcceptMiniprogram(ctx, en.Token, []Event{extra}, 84, profile)
		if e == nil && (len(got) != 1 || got[0].Status != "rejected") {
			t.Fatalf("limited consent accepted another %s: %#v", kind, got)
		}
	}
	if _, err = s.CreateMiniprogramShare(ctx, ShareInput{Route: en.Route, Content: note.ID, Version: note.Version, Key: "basic-open-no-tracking-share"}, en.Token, 84, profile); trackingErrorStatus(err) != http.StatusForbidden {
		t.Fatalf("one-open consent also allowed a tracking share: %v", err)
	}
	homepage := EntryInput{Route: "pages/home/home", Client: in.Client, Consent: in.Consent}
	if _, err = s.EnterMiniprogram(ctx, homepage, 84, profile); trackingErrorStatus(err) != http.StatusForbidden {
		t.Fatalf("one-open consent applied to an unrelated page: %v", err)
	}
	s.ResolveVisitorProfiles = func(context.Context, []int64) (map[int64]VisitorProfile, error) {
		return map[int64]VisitorProfile{84: {Nickname: "测试客户", AvatarURL: "https://cdn.example.com/avatar.png"}}, nil
	}
	feed, err := s.MyVisitFeed(ctx, scope, scope.Actor, Filter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	rows := myVisitFeedItems(t, feed)
	if len(rows) != 1 || rows[0].Visitor.Nickname != "测试客户" || rows[0].Visitor.AvatarURL == "" || rows[0].Visitor.Key != actorVisitorKey(84) ||
		rows[0].Content != note.ID || rows[0].Version != note.Version || rows[0].View != in.Client || rows[0].ContentPageViews != 1 {
		t.Fatalf("designer should see exactly the confirmed open: %#v", rows)
	}
}

func TestAcceptMiniprogramKeepsAnonymousTokenBoundToPublicAnonymousEntry(t *testing.T) {
	service := miniprogramBoundaryFixture(t)
	public, err := service.EnterMiniprogram(context.Background(), EntryInput{Route: "pages/index/index", Client: "client-public-events", Consent: "v1"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	event := ev(service, public, "anonymous-public-event", "page_view", service.Now())
	results, err := service.AcceptMiniprogram(context.Background(), public.Token, []Event{event}, 0)
	if err != nil || len(results) != 1 || results[0].Status != "accepted" {
		t.Fatalf("anonymous results=%+v err=%v", results, err)
	}
	loggedPublic, err := service.EnterMiniprogram(context.Background(), EntryInput{Route: "pages/index/index", Client: "client-account-public-events", Consent: "v1"}, 42, MiniprogramProfileAccess{})
	if err != nil {
		t.Fatal(err)
	}
	publicAccountEvent := ev(service, loggedPublic, "incomplete-account-public-event", "page_view", service.Now())
	publicAccountEvent.View = "pageview-account-public"
	if results, err = service.AcceptMiniprogram(context.Background(), loggedPublic.Token, []Event{publicAccountEvent}, 42, MiniprogramProfileAccess{}); err != nil || len(results) != 1 || results[0].Status != "accepted" {
		t.Fatalf("incomplete account public results=%+v err=%v", results, err)
	}

	logged, err := service.EnterMiniprogram(context.Background(), EntryInput{Route: "pages/report/landing", Client: "client-account-events", Consent: "v1"}, 42, MiniprogramProfileAccess{Complete: true})
	if err != nil {
		t.Fatal(err)
	}
	loggedEvent := ev(service, logged, "anonymous-cannot-use-account-event", "page_view", service.Now())
	loggedEvent.View = "pageview-account-bound"
	if _, err = service.AcceptMiniprogram(context.Background(), logged.Token, []Event{loggedEvent}, 0); trackingErrorStatus(err) != http.StatusForbidden {
		t.Fatalf("anonymous account token status=%d err=%v", trackingErrorStatus(err), err)
	}
	if _, err = service.AcceptMiniprogram(context.Background(), logged.Token, []Event{loggedEvent}, 42, MiniprogramProfileAccess{}); trackingErrorStatus(err) != http.StatusPreconditionRequired {
		t.Fatalf("incomplete account event status=%d err=%v", trackingErrorStatus(err), err)
	}
	if results, err = service.AcceptMiniprogram(context.Background(), logged.Token, []Event{loggedEvent}, 42, MiniprogramProfileAccess{Complete: true}); err != nil || len(results) != 1 || results[0].Status != "accepted" {
		t.Fatalf("account results=%+v err=%v", results, err)
	}

	legacyAnonymous, err := service.Enter(context.Background(), EntryInput{Route: "pages/report/landing", Client: "client-old-protected-anon", Consent: "v1"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	legacyEvent := ev(service, legacyAnonymous, "old-protected-anonymous-event", "page_view", service.Now())
	legacyEvent.View = "pageview-old-protected-anon"
	if _, err = service.AcceptMiniprogram(context.Background(), legacyAnonymous.Token, []Event{legacyEvent}, 0); trackingErrorStatus(err) != http.StatusForbidden {
		t.Fatalf("protected anonymous token status=%d err=%v", trackingErrorStatus(err), err)
	}
}

func TestCreateMiniprogramShareRestrictsOnlyAnonymousRoutes(t *testing.T) {
	service := miniprogramBoundaryFixture(t)
	public, err := service.EnterMiniprogram(context.Background(), EntryInput{Route: "pages/index/index", Client: "client-public-share", Consent: "v1"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.CreateMiniprogramShare(context.Background(), ShareInput{Route: public.Route, Key: "anonymous-public-share"}, public.Token, 0); err != nil {
		t.Fatalf("anonymous public share: %v", err)
	}

	protected, err := service.EnterMiniprogram(context.Background(), EntryInput{Route: "pages/report/landing", Client: "client-account-share", Consent: "v1"}, 42, MiniprogramProfileAccess{Complete: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.CreateMiniprogramShare(context.Background(), ShareInput{Route: protected.Route, Key: "anonymous-protected-share"}, protected.Token, 0); trackingErrorStatus(err) != http.StatusUnauthorized {
		t.Fatalf("anonymous protected share status=%d err=%v", trackingErrorStatus(err), err)
	}
	if _, err = service.CreateMiniprogramShare(context.Background(), ShareInput{Route: protected.Route, Key: "incomplete-account-share"}, protected.Token, 42, MiniprogramProfileAccess{}); trackingErrorStatus(err) != http.StatusPreconditionRequired {
		t.Fatalf("incomplete protected share status=%d err=%v", trackingErrorStatus(err), err)
	}
	if _, err = service.CreateMiniprogramShare(context.Background(), ShareInput{Route: protected.Route, Key: "account-protected-share"}, protected.Token, 42, MiniprogramProfileAccess{Complete: true}); err != nil {
		t.Fatalf("authenticated protected share: %v", err)
	}

	loggedPublic, err := service.EnterMiniprogram(context.Background(), EntryInput{Route: "pages/index/index", Client: "client-account-public-share", Consent: "v1"}, 42, MiniprogramProfileAccess{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.CreateMiniprogramShare(context.Background(), ShareInput{Route: loggedPublic.Route, Key: "incomplete-account-public-share"}, loggedPublic.Token, 42, MiniprogramProfileAccess{}); err != nil {
		t.Fatalf("incomplete account public share: %v", err)
	}
	if _, err = service.CreateMiniprogramShare(context.Background(), ShareInput{Route: loggedPublic.Route, Key: "anonymous-account-token-share"}, loggedPublic.Token, 0); trackingErrorStatus(err) != http.StatusForbidden {
		t.Fatalf("anonymous account token share status=%d err=%v", trackingErrorStatus(err), err)
	}
}

// AI form visits remain observable without converting personal input into events.
// This catches a new form accidentally inheriting the complete-profile gate.
func TestMiniprogramAIFormsTrackBeforeAndAfterAccountLogin(t *testing.T) {
	for _, route := range []string{"pages/aitools/aitools", "pages/aitooldetail/aitooldetail", "pages/aitoolworkbench/aitoolworkbench", "pages/aigenerate/aigenerate", "pages/aivideo/aivideo", "pages/aicost/aicost", "pages/newminnantool/newminnantool", "pages/allrounddesign/allrounddesign"} {
		t.Run(route, func(t *testing.T) {
			svc := miniprogramBoundaryFixture(t)
			content := ""
			if route == "pages/aitooldetail/aitooldetail" || route == "pages/aitoolworkbench/aitoolworkbench" {
				content = LegacyID(route, 7)
				svc.ResolveLegacy = func(actualRoute string, id int64) (LegacyMetadata, error) {
					if actualRoute != route || id != 7 {
						return LegacyMetadata{}, fail(404, "tool unavailable")
					}
					return LegacyMetadata{Title: "公开生图工具", Type: "tool", VersionSeed: "published-tool-7"}, nil
				}
			}
			anon, err := svc.EnterMiniprogram(context.Background(), EntryInput{Route: route, Content: content, Client: "ai-preview-client", Anonymous: "ai-preview-anonymous", Consent: "v1"}, 0)
			if err != nil || anon.Account != 0 || anon.Token == "" {
				t.Fatalf("anonymous AI preview entry=%+v err=%v", anon, err)
			}
			event := ev(svc, anon, "ai-preview-page-event", "page_view", svc.Now())
			results, err := svc.AcceptMiniprogram(context.Background(), anon.Token, []Event{event}, 0)
			if err != nil || len(results) != 1 || results[0].Status != "accepted" {
				t.Fatalf("AI preview events=%+v err=%v", results, err)
			}
			account, err := svc.EnterMiniprogram(context.Background(), EntryInput{Route: route, Content: content, Client: "ai-preview-client", Anonymous: "ai-preview-anonymous", Consent: "v1", Previous: anon.Token}, 42, MiniprogramProfileAccess{})
			if err != nil || account.Account != 42 || account.Session != anon.Session || account.OriginalVisitor != "a:ai-preview-anonymous" {
				t.Fatalf("AI account without avatar/nickname entry=%+v err=%v", account, err)
			}
			accountEvent := ev(svc, account, "ai-account-page-event", "page_view", svc.Now())
			accountEvent.View = "ai-account-page-view"
			results, err = svc.AcceptMiniprogram(context.Background(), account.Token, []Event{accountEvent}, 42, MiniprogramProfileAccess{})
			if err != nil || len(results) != 1 || results[0].Status != "accepted" {
				t.Fatalf("AI account events=%+v err=%v", results, err)
			}
			if _, err = svc.AcceptMiniprogram(context.Background(), account.Token, []Event{accountEvent}, 0); trackingErrorStatus(err) != http.StatusForbidden {
				t.Fatalf("account credential accepted anonymously: %v", err)
			}
		})
	}
}
