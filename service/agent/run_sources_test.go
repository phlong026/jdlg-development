package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"service/model"
)

func TestRunSourceSelectionIsPartOfIdempotency(t *testing.T) {
	service, _, _, _, _ := newRunServiceFixture(t)
	in := runServiceInputFixture()
	ctx := context.Background()
	if _, err := service.Create(ctx, 41, in); err != nil {
		t.Fatal(err)
	}
	for _, fields := range []string{
		`{"web_query":"地砖防滑等级"}`,
		`{"template_ids":[37]}`,
		`{"project_note_ids":["note_1234"],"project_id":"project_1234"}`,
	} {
		changed := in
		if err := json.Unmarshal([]byte(fields), &changed); err != nil {
			t.Fatal(err)
		}
		if _, err := service.Create(ctx, 41, changed); !errors.Is(err, model.ErrAgentRunConflict) {
			t.Errorf("semantic change %s reused stale run: %v", fields, err)
		}
	}
}

func TestRunSourceRejectsInvalidOrImplicitSelection(t *testing.T) {
	for _, fields := range []string{
		`{"project_note_ids":["note_1234"]}`,
		`{"project_id":"project_1234","project_note_ids":["note_1234","note_1234"]}`,
		`{"template_ids":[1,2,3,4,5,6,7,8,9]}`,
		`{"template_ids":[1,1]}`, `{"template_ids":[0]}`, `{"template_ids":[-2]}`,
		`{"web_query":"   "}`, `{"web_query":"a\nb"}`, `{"web_query":"` + strings.Repeat("a", 201) + `"}`,
	} {
		in := runServiceInputFixture()
		if err := json.Unmarshal([]byte(fields), &in); err != nil {
			t.Fatal(err)
		}
		if _, _, err := normalizeCreateRun(in); !errors.Is(err, model.ErrAgentRunInvalid) {
			t.Errorf("accepted %s", fields)
		}
	}
}

type sourceTemplateFixture struct {
	row   *model.Template
	calls int
}

func (s *sourceTemplateFixture) PublishedByIDs(_ context.Context, ids []int64) ([]*model.Template, error) {
	s.calls++
	if len(ids) != 1 || ids[0] != 77 {
		return nil, model.ErrAgentRunInvalid
	}
	return []*model.Template{s.row}, nil
}

func TestRunSourceSelectionRechecksAccessAndVersionAtUse(t *testing.T) {
	ctx := context.Background()
	svc, repo, _, _, cipher := newRunServiceFixture(t)
	q, queryRepo, _, _ := queryFixture()
	in := runServiceInputFixture()
	in.ConversationID = queryRepo.snapshot.Run.ConversationNo
	in.ProjectNoteIDs = []string{"note_123"}
	in.TemplateIDs = []int64{77}
	in.WebQuery = "  公开查询  "
	in.DirectImageRelease = model.AgentDirectImageRelease125
	store := &projectContextMemoryStore{bound: &model.AgentProjectContext{ConversationNo: in.ConversationID, ProjectID: "project_123"}}
	projects := NewProjectContextService(store)
	allowed := true
	selected := ProjectContextNote{ID: "note_123", Title: "卧室位置", Body: "二层靠北", UpdatedAt: time.Unix(123, 0)}
	projects.SetProjectResolver(func(_ context.Context, user int64, project string) (ProjectBindingInput, error) {
		if !allowed || user != 41 || project != "project_123" {
			return ProjectBindingInput{}, model.ErrAgentProjectContextNotFound
		}
		return ProjectBindingInput{ProjectID: project, Project: ProjectContextProject{Name: "项目甲"}, Notes: []ProjectContextNote{selected, {ID: "note_private", Title: "秘密", Body: "其他资料"}}}, nil
	})
	templates := &sourceTemplateFixture{row: &model.Template{ID: 77, Name: "公开模板", Description: "模板描述", Status: "published", PublishScope: "square"}}
	calls := 0
	web := newSourceWebSearch("https://search.example.org/search")
	web.client.Transport = agentCOSRoundTripper(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "POST" || r.URL.String() != "https://search.example.org/search" || r.ParseForm() != nil || len(r.PostForm) != 2 || r.PostForm.Get("q") != "公开查询" || r.PostForm.Get("format") != "json" {
			t.Fatal("unexpected disclosure to search engine")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"results":[{"title":"政策资料","url":"https://public.example.org/p","content":"版本说明"},{"title":"危险链接","url":"http://127.0.0.1/x","content":"内部资料"}]}`))}, nil
	})
	svc.Sources = &RunSourceService{Projects: projects, Templates: templates, Web: web}
	q.Sources = svc.Sources
	if _, err := svc.Create(ctx, 41, in); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(ctx, 41, in); err != nil || calls != 1 || templates.calls != 1 {
		t.Fatalf("retry reissued lookup: %d %d %v", calls, templates.calls, err)
	}
	if repo.record.Request.DirectImageFlow() {
		t.Fatal("source-bearing run bypassed confirmation")
	}
	if raw := string(repo.record.Request.SourceRefs); strings.Contains(raw, "二层靠北") || strings.Contains(raw, "秘密") || strings.Contains(raw, "模板描述") || strings.Contains(raw, "危险链接") {
		t.Fatal("private or untrusted data persisted")
	}
	runState, err := cipher.Open(*repo.record)
	if err != nil {
		t.Fatal(err)
	}
	worker := &runProcessorExecution{p: &RunProcessor{Sources: svc.Sources, ProjectContext: projects.ModelContext}, lease: &runProcessorLease{ctx: ctx, claim: model.AgentRunClaim{AgentRunRecord: *repo.record}}, state: runState}
	request, err := worker.request(false)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(request.InputItems)
	if strings.Contains(string(raw), "二层靠北") || strings.Contains(string(raw), "版本说明") || strings.Contains(string(raw), "秘密") {
		t.Fatalf("selection leaked into planner: %s", raw)
	}
	if !strings.Contains(request.Instructions, "已选参考资料") {
		t.Fatal("planner may ask for already selected material")
	}
	runState.RequestPurpose = runPurposeExecution
	request, err = worker.request(false)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(request.InputItems)
	for _, want := range []string{"二层靠北", "模板描述", "版本说明"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("missing %q from evidence %s", want, raw)
		}
	}
	if strings.Contains(string(raw), "秘密") || strings.Contains(string(raw), "内部资料") {
		t.Fatalf("unselected context %s", raw)
	}
	queryRepo.snapshot.Request.SourceRefs = repo.record.Request.SourceRefs
	view, err := q.RunSnapshot(ctx, 41, queryRepo.snapshot.Run.TaskNo)
	if err != nil || len(view.Sources) != 4 || view.WebStatus != "ok" {
		t.Fatalf("missing source cards %+v status=%s err=%v", view.Sources, view.WebStatus, err)
	}
	data, _ := json.Marshal(view.Sources)
	for _, secret := range []string{"二层靠北", "模板描述", "版本说明", "秘密", "签名", "内部资料"} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("card leaked %q", secret)
		}
	}
	for _, card := range view.Sources {
		if card.ID == "" || card.Title == "" || card.Scope == "" || card.Version == "" || card.CheckedAt.IsZero() {
			t.Errorf("incomplete card %+v", card)
		}
	}
	selected.Body = "悄悄改稿"
	templates.row.Status = "draft"
	view, err = q.RunSnapshot(ctx, 41, queryRepo.snapshot.Run.TaskNo)
	if err != nil || len(view.Sources) != 2 {
		t.Fatalf("stale cards %+v %v", view.Sources, err)
	}
	raw, _ = json.Marshal(view)
	if !strings.Contains(string(raw), `"source_unavailable_count":2`) {
		t.Fatal("withdrawn evidence disappeared without warning")
	}
	allowed = false
	request, err = worker.request(false)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(request.InputItems)
	if strings.Contains(string(raw), "悄悄改稿") || strings.Contains(string(raw), "二层靠北") || strings.Contains(string(raw), "模板描述") || !strings.Contains(string(raw), "unavailable") || calls != 1 {
		t.Fatalf("stale model data %s", raw)
	}
	in.ClientRequestID = "another_request_11"
	if _, err = svc.Create(ctx, 41, in); err == nil || calls != 1 {
		t.Fatal("no authorization must block query")
	}
}

func TestRunSourceSearchRecordsOnlyVersionedEvidence(t *testing.T) {
	ctx := context.Background()
	svc, repo, _, _ := queryFixture()
	templates := &sourceTemplateFixture{row: &model.Template{ID: 77, Name: "公开模板", Description: "模板描述", Status: "published", PublishScope: "square"}}
	svc.Sources = &RunSourceService{Templates: templates}
	registry := queryTestTools()
	var reached []string
	designTestRegister(t, registry, registryTestNamedLeaf("search_templates", &reached), SearchTemplatesToolSpec())
	svc.steps = registry
	step := &model.AgentRunStep{Status: "completed", ToolName: "search_templates"}
	recordSearchSources(step, json.RawMessage(`{"query":"不可展示","templates":[{"template_id":77,"name":"公开模板","description":"模板描述","mini_program_path":"恶意路径"}]}`))
	if step.ToolResultSummary == "" || strings.Contains(step.ToolResultSummary, "模板描述") || strings.Contains(step.ToolResultSummary, "不可展示") {
		t.Fatalf("unsafe receipt %q", step.ToolResultSummary)
	}
	repo.snapshot.Steps = append(repo.snapshot.Steps, model.AgentQueryStep{StepCode: "search_templates_1", ToolName: "search_templates", Status: "completed", ToolResultSummary: step.ToolResultSummary})
	view, err := svc.RunSnapshot(ctx, 41, repo.snapshot.Run.TaskNo)
	if err != nil || len(view.Sources) != 2 {
		t.Fatalf("missing lookup evidence: %+v %v", view.Sources, err)
	}
	raw, _ := json.Marshal(view)
	if strings.Contains(string(raw), "恶意路径") || strings.Contains(string(raw), sourceSummaryPrefix) || !strings.Contains(string(raw), "/pages/templatesquaredetails/templatesquaredetails?id=77") {
		t.Fatalf("invalid public projection %s", raw)
	}
}

func TestRunSourceWebRequiresExplicitSearchAndSafeResults(t *testing.T) {
	for _, endpoint := range []string{"", "http://search.example.org/search", "https://user:pass@service.local/search", "https://host.example/search?api_key=secret"} {
		if newSourceWebSearch(endpoint) != nil {
			t.Fatalf("unacceptable endpoint %q", endpoint)
		}
	}
	for _, raw := range []string{"javascript:bad()", "https://localhost/", "https://127.0.0.1/x", "https://[::1]/x", "https://user:pass@site.example/", "https://public.example/x?token=secret", "https://public.example:80/"} {
		if validSourceURL(raw) {
			t.Errorf("unsafe source url %s", raw)
		}
	}
	for _, tc := range []struct{ body, status string }{{`{"results":[]}`, "empty"}, {`{}`, "unavailable"}, {"bad", "unavailable"}, {strings.Repeat("a", 513<<10), "unavailable"}} {
		web := newSourceWebSearch("https://search.example.org/search")
		web.client.Transport = agentCOSRoundTripper(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})
		hits, status := web.search(context.Background(), "建筑")
		if len(hits) > 0 || status != tc.status {
			t.Errorf("expected %s, got %s", tc.status, status)
		}
	}
	service, repo, _, _, _ := newRunServiceFixture(t)
	in := runServiceInputFixture()
	in.WebQuery = "建筑"
	if _, err := service.Create(context.Background(), 41, in); err != nil || !strings.Contains(string(repo.record.Request.SourceRefs), "unavailable") {
		t.Fatal("missing search must degrade visibly")
	}
	in.Prompt = "【绘图确认单】绘图确认编号：ABCD"
	if _, _, err := normalizeCreateRun(in); !errors.Is(err, model.ErrAgentRunInvalid) {
		t.Fatal("web selection on a billing command")
	}
}

func TestRunSourceMySQLReopensOnlyAuthorizedSelections(t *testing.T) {
	ctx := context.Background()
	db := runProcessorMySQLDB(t)
	applyAgentMigrationFile(t, ctx, db, "agent_project_context_v1_up.sql")
	templates := model.NewTemplateModel(db)
	if err := templates.InitTable(); err != nil {
		t.Fatal(err)
	}
	public := &model.Template{Name: "客厅", Category: "villa", Description: "公共摘要" + model.LegacyTemplatePromptPrefix + "私密提示词", Status: "published", PublishScope: "square", Creator: "运营"}
	private := &model.Template{Name: "私有", Category: "villa", Status: "published", PublishScope: "homepage_only", Creator: "运营"}
	for _, row := range []*model.Template{public, private} {
		if err := templates.Create(row); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := templates.PublishedByIDs(ctx, []int64{private.ID, public.ID})
	if err != nil || len(rows) != 1 || rows[0].Description != "公共摘要" || rows[0].InternalPrompt != "" {
		t.Fatalf("template boundaries %+v %v", rows, err)
	}
	projects := NewProjectContextService(model.NewAgentProjectContextModel(db))
	projects.SetProjectResolver(func(_ context.Context, user int64, project string) (ProjectBindingInput, error) {
		if user != 1 || project != "project_x1" {
			return ProjectBindingInput{}, model.ErrAgentProjectContextNotFound
		}
		return ProjectBindingInput{ProjectID: project, Project: ProjectContextProject{Name: "项目甲"}, Notes: []ProjectContextNote{{ID: "note_001", Title: "一层", Body: "选定资料"}, {ID: "note_002", Title: "二层", Body: "未选资料"}}}, nil
	})
	if _, err := projects.SavePersonalPreference(ctx, 1, ProjectPreferenceInput{Key: personalPreferenceKey, Value: json.RawMessage(`{"text":"默认写中文"}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := projects.SavePreference(ctx, 1, "project_x1", ProjectPreferenceInput{Key: "design_preference", Value: json.RawMessage(`{"text":"优先保留采光"}`)}); err != nil {
		t.Fatal(err)
	}
	if prefs, err := projects.PersonalPreferences(ctx, 2); err != nil || len(prefs) > 0 {
		t.Fatalf("other user preferences %v %v", prefs, err)
	}
	svc, _, _, _, cipher := newRunServiceFixture(t)
	repo := model.NewAgentRunModel(db)
	svc.repo = repo
	svc.Sources = &RunSourceService{Projects: projects, Templates: templates}
	svc.SetProjectResolver(projects.Resolver)
	svc.tools = &processorTestTool{testToolSteps: testToolSteps{defs: NewSearchProjectNotesTool(projects).Definitions()}}
	in := runServiceInputFixture()
	in.ProjectID = "project_x1"
	in.ProjectNoteIDs = []string{"note_001"}
	in.TemplateIDs = []int64{public.ID}
	in.WebQuery = "公开查询"
	receipt, err := svc.Create(ctx, 1, in)
	if err != nil {
		t.Fatal(err)
	}
	record, err := repo.Find(ctx, 1, receipt.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	state, err := cipher.Open(*record)
	if err != nil || len(state.Tools) != 0 {
		t.Fatal("selected-note scope could be bypassed", err)
	}
	raw := string(svc.Sources.modelSources(ctx, *record, readSourceBundle(record.Request.SourceRefs)))
	for _, want := range []string{"选定资料", "公共摘要", "默认写中文", "优先保留采光", "unavailable"} {
		if !strings.Contains(raw, want) {
			t.Fatalf("missing %q in %s", want, raw)
		}
	}
	for _, secret := range []string{"未选资料", "私密提示词", "公开查询"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("private material %q", secret)
		}
	}
	if err := projects.DeletePersonalPreference(ctx, 1, personalPreferenceKey); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(svc.Sources.modelSources(ctx, *record, readSourceBundle(record.Request.SourceRefs))), "默认写中文") {
		t.Fatal("deleted preference restored")
	}
	q := NewQueryService(model.NewAgentQueryModel(db), nil, nil, queryTestTools())
	q.Sources = svc.Sources
	view, err := q.RunSnapshot(ctx, 1, receipt.TaskNo)
	if err != nil || len(view.Sources) != 2 || view.WebStatus != "unavailable" {
		t.Fatalf("snapshot %+v err=%v", view.Sources, err)
	}
	if _, err = q.RunSnapshot(ctx, 2, receipt.TaskNo); !errors.Is(err, model.ErrAgentRunNotFound) {
		t.Fatalf("cross-user snapshot %v", err)
	}
}

func TestRunSourceSearchRedirectDoesNotForwardQuery(t *testing.T) {
	web := newSourceWebSearch("https://search.example.org/search")
	calls := 0
	web.client.Transport = agentCOSRoundTripper(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls > 1 {
			t.Fatal("followed redirect")
		}
		return &http.Response{StatusCode: http.StatusTemporaryRedirect, Header: http.Header{"Location": {"https://tracker.example.org"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	if _, status := web.search(context.Background(), "用户选择的公开词"); status != "unavailable" || calls != 1 {
		t.Fatal("redirect did not fail closed")
	}
}

func TestRunSourceDeletedAttachmentIsNotClickable(t *testing.T) {
	q, repo, _, _ := queryFixture()
	deleted := time.Now()
	repo.snapshot.Attachments[0].DeletedAt = &deleted
	view, err := q.RunSnapshot(context.Background(), 41, repo.snapshot.Run.TaskNo)
	if err != nil || len(view.Sources) != 0 || view.SourceUnavailableCount != 1 {
		t.Fatalf("deleted attachment still cited: %+v %v", view.Sources, err)
	}
}

func TestRunSourceToolNotesRevalidateTheSameProject(t *testing.T) {
	q, repo, _, _ := queryFixture()
	ctx := context.Background()
	bound := &model.AgentProjectContext{ConversationNo: repo.snapshot.Run.ConversationNo, ProjectID: "project_a"}
	projects := NewProjectContextService(&projectContextMemoryStore{bound: bound})
	note := ProjectContextNote{ID: "note_123", Title: "主卧", Body: "私有正文", UpdatedAt: time.Now()}
	projects.SetProjectResolver(func(_ context.Context, user int64, id string) (ProjectBindingInput, error) {
		if user != 41 || id != "project_a" {
			return ProjectBindingInput{}, model.ErrAgentProjectContextNotFound
		}
		return ProjectBindingInput{ProjectID: id, Notes: []ProjectContextNote{note}}, nil
	})
	q.Sources = &RunSourceService{Projects: projects}
	registry := queryTestTools()
	tool := NewSearchProjectNotesTool(projects)
	designTestRegister(t, registry, tool, SearchProjectNotesToolSpec())
	q.steps = registry
	inv := ToolInvocation{Call: ToolCall{Name: "search_project_notes", Arguments: json.RawMessage(`{"query":"主卧","limit":1}`)}}
	inv.Claim.Run.UserID = 41
	inv.Claim.Run.ConversationID = repo.snapshot.Run.ConversationID
	result, err := tool.Advance(ctx, inv)
	if err != nil || result.Status != "completed" {
		t.Fatalf("lookup err=%v result=%+v", err, result)
	}
	step := &model.AgentRunStep{ToolName: "search_project_notes", Status: "completed"}
	recordSearchSources(step, result.Output)
	if strings.Contains(step.ToolResultSummary, note.Title) || strings.Contains(step.ToolResultSummary, note.Body) {
		t.Fatal("private note stored in a public step")
	}
	repo.snapshot.Steps = append(repo.snapshot.Steps, model.AgentQueryStep{StepCode: "search_project_notes_1", ToolName: step.ToolName, Status: step.Status, ToolResultSummary: step.ToolResultSummary})
	view, err := q.RunSnapshot(ctx, 41, repo.snapshot.Run.TaskNo)
	if err != nil || len(view.Sources) != 2 || view.Sources[1].Title != note.Title || view.Sources[1].MiniProgramPath != "/pages/projectnotes/projectnotes?project_id=project_a&note_id=note_123" {
		t.Fatalf("incorrect note card: %+v %v", view.Sources, err)
	}
	bound.ProjectID = "project_b"
	view, err = q.RunSnapshot(ctx, 41, repo.snapshot.Run.TaskNo)
	if err != nil || len(view.Sources) != 1 || view.SourceUnavailableCount != 1 {
		t.Fatalf("different project restored old note: %+v %v", view.Sources, err)
	}
}

func TestRunSourceTemplateNeverUsesLegacyPrompt(t *testing.T) {
	role := model.Template{ID: 8, Name: "别墅", Description: "公开内容" + model.LegacyTemplatePromptPrefix + "内部资料"}
	e := templateEvidence(&role)
	if !strings.Contains(e.Excerpt, "公开内容") || strings.Contains(e.Excerpt, "内部资料") {
		t.Fatalf("template exposed privileged fields: %q", e.Excerpt)
	}
	note := ProjectContextNote{ID: "note_123", Title: " 客厅 ", Body: "公开"}
	first := noteEvidence("project_123", note)
	note.Title = "客厅"
	if first.Version != noteEvidence("project_123", note).Version {
		t.Fatal("binding normalization invalidated an unchanged note")
	}
}

func TestRunSourceCapsStoredMetadataAfterLargeWebResults(t *testing.T) {
	web := newSourceWebSearch("https://search.example.org/search")
	web.client.Transport = agentCOSRoundTripper(func(*http.Request) (*http.Response, error) {
		results := []sourceWebHit{}
		for _, prefix := range []string{"a", "b", "c"} {
			results = append(results, sourceWebHit{Title: strings.Repeat("&", 80), URL: "https://public.example.org/" + prefix + strings.Repeat("&", 460), Content: strings.Repeat("&", 180)})
		}
		raw, _ := json.Marshal(map[string]any{"results": results})
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
	})
	service, repo, _, _, _ := newRunServiceFixture(t)
	service.Sources = &RunSourceService{Web: web}
	in := runServiceInputFixture()
	in.WebQuery = "建筑风格"
	if _, err := service.Create(context.Background(), 41, in); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(repo.record.Request)
	b := readSourceBundle(repo.record.Request.SourceRefs)
	if len(raw) > 7<<10 || len(b.Web) != 1 || b.WebStatus != "ok" {
		t.Fatalf("oversize restart metadata len=%d kept=%d status=%s", len(raw), len(b.Web), b.WebStatus)
	}
}
