package agent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"service/model"
)

type runServiceRepositoryFixture struct {
	model.AgentRunRepository
	lookupCalls, createCalls, cancelCalls int
	lookupErr, createErr, cancelErr       error
	record                                *model.AgentRunRecord
	spec                                  model.AgentRunCreateSpec
	seed                                  func(*model.AgentRunSeed)
	createResult                          *model.AgentRunRecord
	lastUser                              int64
	lastKey                               string
}

func (f *runServiceRepositoryFixture) ByIdempotency(_ context.Context, userID int64, key string) (*model.AgentRunRecord, error) {
	f.lookupCalls++
	f.lastUser = userID
	f.lastKey = key
	if f.lookupErr != nil {
		return nil, f.lookupErr
	}
	if f.record != nil && f.record.Run.UserID == userID && f.record.Run.IdempotencyKey == key {
		copy := *f.record
		return &copy, nil
	}
	return nil, model.ErrAgentRunNotFound
}

func (f *runServiceRepositoryFixture) Create(_ context.Context, spec model.AgentRunCreateSpec, seal func(model.AgentRunSeed) (string, error)) (*model.AgentRunRecord, error) {
	f.createCalls++
	f.spec = spec
	if f.createErr != nil {
		return nil, f.createErr
	}
	if f.createResult != nil {
		copy := *f.createResult
		return &copy, nil
	}
	r := model.AgentRunRecord{Run: spec.Run, ConversationNo: spec.NewConversationNo, Request: spec.Request}
	r.Run.ID = 73
	r.Run.ConversationID = 19
	if spec.Request.RequestedConversationNo != "" {
		r.ConversationNo = spec.Request.RequestedConversationNo
	}
	seed := model.AgentRunSeed{Record: r}
	for _, id := range spec.Request.AttachmentIDs {
		seed.Attachments = append(seed.Attachments, model.AgentAttachment{AttachmentNo: id, UserID: r.Run.UserID, RunID: &r.Run.ID, ConversationID: &r.Run.ConversationID,
			FileName: "需求.txt", MIMEType: "text/plain; charset=utf-8", FileKind: "text", FileSize: 12, SHA256: strings.Repeat("a", 64), ParseStatus: "ready"})
	}
	if spec.Request.SourceArtifactID != "" {
		seed.SourceArtifact = &model.AgentArtifact{ArtifactNo: spec.Request.SourceArtifactID, UserID: r.Run.UserID, ConversationID: r.Run.ConversationID, RunID: 12, Status: "ready", ArtifactType: "image", Description: "原有现代中式方案"}
	}
	if f.seed != nil {
		f.seed(&seed)
	}
	ciphertext, err := seal(seed)
	if err != nil {
		return nil, err
	}
	r.Run.ContextCiphertext = ciphertext
	f.record = &r
	return &r, nil
}

func (f *runServiceRepositoryFixture) Cancel(_ context.Context, userID int64, task string) (*model.AgentRunRecord, error) {
	f.cancelCalls++
	f.lastUser = userID
	f.lastKey = task
	if f.cancelErr != nil {
		return nil, f.cancelErr
	}
	if f.record == nil || f.record.Run.UserID != userID || f.record.Run.TaskNo != task {
		return nil, model.ErrAgentRunNotFound
	}
	copy := *f.record
	copy.Run.Status = model.AgentRunStatusCancelRequested
	copy.Run.CancelRequested = true
	return &copy, nil
}

type runServiceCatalogFixture struct {
	base     RunModelCatalog
	calls    int
	code     string
	required []string
	err      error
}

func (f *runServiceCatalogFixture) Resolve(ctx context.Context, code string, required []string) (ModelSelection, error) {
	f.calls++
	f.code = code
	f.required = append([]string(nil), required...)
	if f.err != nil {
		return ModelSelection{}, f.err
	}
	return f.base.Resolve(ctx, code, required)
}
func (*runServiceCatalogFixture) Connection(context.Context, ModelSelection) (ResponsesConnection, error) {
	panic("create must not open a model connection")
}

type runServiceToolFixture struct {
	testToolSteps
	calls int
}

func (f *runServiceToolFixture) Definitions() []ToolDefinition {
	f.calls++
	return []ToolDefinition{{Name: "generate_image", Description: "生成建筑效果图", Parameters: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)}}
}
func (*runServiceToolFixture) Advance(context.Context, ToolInvocation) (ToolOutcome, error) {
	panic("create must not execute a tool")
}

func newRunServiceFixture(t *testing.T) (*RunService, *runServiceRepositoryFixture, *runServiceCatalogFixture, *agentCatalogFixture, *RunContextCipher) {
	t.Helper()
	base, data := agentCatalogTestService()
	catalog := &runServiceCatalogFixture{base: base}
	repo := &runServiceRepositoryFixture{}
	cipher, err := NewRunContextCipher("fixture", map[string][]byte{"fixture": []byte(strings.Repeat("k", 32))})
	if err != nil {
		t.Fatal(err)
	}
	return NewRunService(repo, catalog, cipher, nil), repo, catalog, data, cipher
}

func runServiceInputFixture() CreateRunInput {
	return CreateRunInput{ClientRequestID: "request_fixture_0001", Prompt: "分析这份建筑资料。", ModelCode: "design_pro"}
}

func TestAgentRunServiceCreatesValidEncryptedSeedAndSafeReceipt(t *testing.T) {
	s, repo, catalog, _, cipher := newRunServiceFixture(t)
	tools := &runServiceToolFixture{}
	s.tools = tools
	in := runServiceInputFixture()
	in.Prompt = "  " + strings.Repeat("甲地建筑", 15) + "\n设计说明。  "
	in.ConversationID = "conv_" + strings.Repeat("c", 32)
	in.SourceArtifactID = "art_" + strings.Repeat("d", 32)
	in.AttachmentIDs = []string{"att_" + strings.Repeat("b", 32), "att_" + strings.Repeat("a", 32)}
	repo.seed = func(seed *model.AgentRunSeed) {
		seed.Attachments[0].FileKind = "pdf"
		seed.Attachments[0].MIMEType = "application/pdf"
		seed.Attachments[1].FileKind = "image"
		seed.Attachments[1].MIMEType = "image/png"
		seed.History = []model.AgentMessage{{Role: "user", ContentText: "已有需求", ContentJSON: `{"private_reasoning":"must not enter history"}`}, {Role: "assistant", ContentText: "之前的可见答复"}}
		seed.SummaryJSON = `{"style":"现代中式"}`
	}
	receipt, err := s.Create(context.Background(), 41, in)
	if err != nil {
		t.Fatal(err)
	}
	if repo.lookupCalls != 1 || repo.createCalls != 1 || catalog.calls != 1 || catalog.code != "" || !reflect.DeepEqual(catalog.required, []string{"text"}) || tools.calls != 1 {
		t.Fatal("creation bypassed expected admission path")
	}
	if repo.spec.Run.UserID != 41 || !runTaskID.MatchString(repo.spec.Run.TaskNo) || !runConversationID.MatchString(repo.spec.NewConversationNo) || repo.spec.MaxActivePerUser != 2 || repo.spec.MaxRunsPerUserDay != 20 {
		t.Fatalf("wrong Run admission spec: %+v", repo.spec)
	}
	if repo.spec.Run.ModelID != "actual-model-id" || repo.spec.Run.ProviderCode != "primary" || repo.spec.Run.UserPrompt != strings.TrimSpace(in.Prompt) || !reflect.DeepEqual(repo.spec.Request.AttachmentIDs, in.AttachmentIDs) {
		t.Fatal("model snapshot or semantic input changed")
	}
	state, err := cipher.Open(*repo.record)
	if err != nil {
		t.Fatalf("new seed cannot decrypt/validate: %v", err)
	}
	if state.Phase != RunPhaseReady || state.Prompt != strings.TrimSpace(in.Prompt) || state.SourceArtifactID != in.SourceArtifactID || len(state.History) != 2 || len(state.Tools) != 1 || len(state.Attachments) != 2 || state.Attachments[0].ID != in.AttachmentIDs[0] || state.Selection.Catalog.APIConfigID == nil {
		t.Fatalf("incomplete encrypted seed: %+v", state)
	}
	for _, forbidden := range []string{strings.TrimSpace(in.Prompt), "actual-model-id", "env:AGENT_PROVIDER_KEY_PRIMARY", "private_reasoning"} {
		if strings.Contains(repo.record.Run.ContextCiphertext, forbidden) {
			t.Fatalf("plaintext persisted: %s", forbidden)
		}
	}
	encoded, _ := json.Marshal(receipt)
	var fields map[string]any
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 5 || receipt.Reused || receipt.ConversationID != in.ConversationID || receipt.TaskNo != repo.record.Run.TaskNo || !utf8.ValidString(receipt.Title) || utf8.RuneCountInString(receipt.Title) != 41 {
		t.Fatalf("invalid receipt: %s", encoded)
	}
	for _, secret := range []string{"actual-model-id", "primary", "context_ciphertext", "lease_owner", "api_key", "request_digest"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("receipt leaked %s", secret)
		}
	}
}

func TestAgentRunServiceBindsExplicitProjectInNewConversationAndMakesItIdempotent(t *testing.T) {
	s, repo, _, _, _ := newRunServiceFixture(t)
	var resolveCalls int
	s.SetProjectResolver(func(_ context.Context, userID int64, projectID string) (ProjectBindingInput, error) {
		resolveCalls++
		if userID != 41 || projectID != "project_0123456789abcdef" {
			t.Fatalf("unexpected resolver scope: user=%d project=%s", userID, projectID)
		}
		return ProjectBindingInput{ProjectID: projectID, Project: ProjectContextProject{Name: "张宅"}, Notes: []ProjectContextNote{{ID: "note_0123456789abcdef", Title: "客厅", Body: "保留挑空"}}}, nil
	})
	in := runServiceInputFixture()
	in.ProjectID = "project_0123456789abcdef"
	first, err := s.Create(context.Background(), 41, in)
	if err != nil {
		t.Fatal(err)
	}
	if resolveCalls != 1 || repo.spec.ProjectContext == nil || repo.spec.ProjectContext.ProjectID != in.ProjectID || repo.spec.ProjectContext.Source != "project_notes" || !json.Valid(repo.spec.ProjectContext.Project) || !json.Valid(repo.spec.ProjectContext.Notes) {
		t.Fatalf("project binding was not prepared from live resolver: %+v", repo.spec.ProjectContext)
	}
	if !strings.Contains(string(repo.spec.ProjectContext.Notes), "保留挑空") {
		t.Fatal("trusted note snapshot was not preserved for transactional binding")
	}
	if replay, err := s.Create(context.Background(), 41, in); err != nil || !replay.Reused || replay.TaskNo != first.TaskNo || resolveCalls != 1 {
		t.Fatalf("replay should not re-resolve mutable project ACL: %+v %v calls=%d", replay, err, resolveCalls)
	}
	changed := in
	changed.ProjectID = "project_fedcba9876543210"
	if _, err := s.Create(context.Background(), 41, changed); !errors.Is(err, model.ErrAgentRunConflict) || resolveCalls != 1 {
		t.Fatalf("project id must participate in idempotency semantics: %v calls=%d", err, resolveCalls)
	}
	continued := runServiceInputFixture()
	continued.ConversationID = "conv_" + strings.Repeat("a", 32)
	continued.ProjectID = in.ProjectID
	if _, err := s.Create(context.Background(), 41, continued); !errors.Is(err, model.ErrAgentRunInvalid) || resolveCalls != 1 {
		t.Fatalf("a project may bind only at new-conversation creation: %v calls=%d", err, resolveCalls)
	}
}

func TestAgentRunServiceRejectsInvalidRequestsBeforeRepository(t *testing.T) {
	tests := []struct {
		name   string
		user   int64
		change func(*CreateRunInput)
	}{
		{"missing_user", 0, func(*CreateRunInput) {}},
		{"blank_prompt", 41, func(in *CreateRunInput) { in.Prompt = " \n\t " }},
		{"oversized_prompt", 41, func(in *CreateRunInput) { in.Prompt = strings.Repeat("x", (8<<10)+1) }},
		{"invalid_utf8", 41, func(in *CreateRunInput) { in.Prompt = string([]byte{0xff, 0xfe}) }},
		{"nul_prompt", 41, func(in *CreateRunInput) { in.Prompt = "hello\x00world" }},
		{"control_prompt", 41, func(in *CreateRunInput) { in.Prompt = "hello\vworld" }},
		{"short_key", 41, func(in *CreateRunInput) { in.ClientRequestID = "short" }},
		{"long_key", 41, func(in *CreateRunInput) { in.ClientRequestID = strings.Repeat("a", 65) }},
		{"unsafe_key", 41, func(in *CreateRunInput) { in.ClientRequestID = "request/invalid" }},
		{"conversation", 41, func(in *CreateRunInput) { in.ConversationID = "conv_unsafe" }},
		{"attachment", 41, func(in *CreateRunInput) { in.AttachmentIDs = []string{"att_unsafe"} }},
		{"duplicate_attachment", 41, func(in *CreateRunInput) { id := "att_" + strings.Repeat("a", 32); in.AttachmentIDs = []string{id, id} }},
		{"too_many_attachments", 41, func(in *CreateRunInput) {
			for _, letter := range []string{"a", "b", "c", "d", "e", "f"} {
				in.AttachmentIDs = append(in.AttachmentIDs, "att_"+strings.Repeat(letter, 32))
			}
		}},
		{"source_without_conversation", 41, func(in *CreateRunInput) { in.SourceArtifactID = "art_" + strings.Repeat("a", 32) }},
		{"invalid_source", 41, func(in *CreateRunInput) {
			in.ConversationID = "conv_" + strings.Repeat("a", 32)
			in.SourceArtifactID = "art_invalid"
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, repo, catalog, _, _ := newRunServiceFixture(t)
			in := runServiceInputFixture()
			tt.change(&in)
			if _, err := s.Create(context.Background(), tt.user, in); !errors.Is(err, model.ErrAgentRunInvalid) {
				t.Fatalf("invalid request accepted: %v", err)
			}
			if repo.lookupCalls != 0 || repo.createCalls != 0 || catalog.calls != 0 {
				t.Fatal("invalid syntax reached mutable business dependencies")
			}
		})
	}
	for _, key := range []string{"_request_123", "-request_123", strings.Repeat("A", 64)} {
		t.Run("valid_key_"+key, func(t *testing.T) {
			s, _, _, _, _ := newRunServiceFixture(t)
			in := runServiceInputFixture()
			in.ClientRequestID = key
			in.Prompt = strings.Repeat("a", 8<<10)
			if _, err := s.Create(context.Background(), 41, in); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAgentRunServiceReplayPrecedesMutableChecksAndDetectsSemanticChanges(t *testing.T) {
	s, repo, catalog, data, _ := newRunServiceFixture(t)
	in := runServiceInputFixture()
	in.AttachmentIDs = []string{"att_" + strings.Repeat("a", 32), "att_" + strings.Repeat("b", 32)}
	original, err := s.Create(context.Background(), 41, in)
	if err != nil {
		t.Fatal(err)
	}
	data.entries[0].IsEnabled = false
	data.providers[0].IsActive = false
	s.cipher = nil
	catalog.err = ErrModelUnavailable
	replay := in
	replay.Prompt = " \t" + in.Prompt + "\n"
	got, err := s.Create(context.Background(), 41, replay)
	if err != nil || !got.Reused || got.TaskNo != original.TaskNo || repo.createCalls != 1 || catalog.calls != 1 {
		t.Fatalf("replay consulted mutable configuration: %+v %v", got, err)
	}
	for _, test := range []struct {
		name   string
		change func(*CreateRunInput)
	}{
		{"prompt", func(x *CreateRunInput) { x.Prompt = "新的需求" }},
		{"conversation", func(x *CreateRunInput) { x.ConversationID = "conv_" + strings.Repeat("a", 32) }},
		{"attachments", func(x *CreateRunInput) { x.AttachmentIDs = []string{in.AttachmentIDs[0]} }},
		{"attachment_order", func(x *CreateRunInput) { x.AttachmentIDs = []string{in.AttachmentIDs[1], in.AttachmentIDs[0]} }},
	} {
		t.Run(test.name, func(t *testing.T) {
			changed := in
			test.change(&changed)
			if _, err := s.Create(context.Background(), 41, changed); !errors.Is(err, model.ErrAgentRunConflict) {
				t.Fatalf("semantic change reused: %v", err)
			}
			if repo.createCalls != 1 || catalog.calls != 1 {
				t.Fatal("conflicting replay reached dependencies")
			}
		})
	}
	// nil and [] represent the same no-attachment request, while source changes
	// remain semantic even when the conversation and all other fields match.
	s, repo, _, _, _ = newRunServiceFixture(t)
	empty := runServiceInputFixture()
	if _, err := s.Create(context.Background(), 41, empty); err != nil {
		t.Fatal(err)
	}
	empty.AttachmentIDs = []string{}
	if r, err := s.Create(context.Background(), 41, empty); err != nil || !r.Reused {
		t.Fatalf("nil/empty changed semantics: %+v %v", r, err)
	}
	s, repo, _, _, _ = newRunServiceFixture(t)
	source := runServiceInputFixture()
	source.ConversationID = "conv_" + strings.Repeat("a", 32)
	source.SourceArtifactID = "art_" + strings.Repeat("b", 32)
	if _, err := s.Create(context.Background(), 41, source); err != nil {
		t.Fatal(err)
	}
	source.SourceArtifactID = "art_" + strings.Repeat("c", 32)
	if _, err := s.Create(context.Background(), 41, source); !errors.Is(err, model.ErrAgentRunConflict) {
		t.Fatalf("changed source reused: %v", err)
	}
}

func TestAgentRunServiceAttachmentCapabilitiesAndSeedOwnership(t *testing.T) {
	for _, tt := range []struct {
		name, kind, capabilities string
		want                     error
	}{
		{"text_on_text", "text", `["text"]`, nil},
		{"image_on_text", "image", `["text"]`, ErrModelCapability},
		{"pdf_on_text", "pdf", `["text"]`, ErrModelCapability},
		{"pdf_on_image", "pdf", `["text","image_input"]`, ErrModelCapability},
		{"pdf_supported", "pdf", `["text","image_input","pdf_input"]`, nil},
		{"image_supported", "image", `["text","image_input"]`, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, repo, _, data, _ := newRunServiceFixture(t)
			data.entries[0].CapabilityJSON = tt.capabilities
			tools := &runServiceToolFixture{}
			s.tools = tools
			repo.seed = func(seed *model.AgentRunSeed) { seed.Attachments[0].FileKind = tt.kind }
			in := runServiceInputFixture()
			in.AttachmentIDs = []string{"att_" + strings.Repeat("a", 32)}
			_, err := s.Create(context.Background(), 41, in)
			if !errors.Is(err, tt.want) {
				t.Fatalf("capability error=%v want=%v", err, tt.want)
			}
			if tools.calls != 0 {
				t.Fatal("offered a tool to a model without function_call")
			}
		})
	}
	for _, tt := range []struct {
		name   string
		change func(*model.AgentRunSeed)
	}{
		{"missing", func(seed *model.AgentRunSeed) { seed.Attachments = nil }},
		{"wrong_id", func(seed *model.AgentRunSeed) { seed.Attachments[0].AttachmentNo = "att_" + strings.Repeat("b", 32) }},
		{"foreign_owner", func(seed *model.AgentRunSeed) { seed.Attachments[0].UserID = 99 }},
		{"not_ready", func(seed *model.AgentRunSeed) { seed.Attachments[0].ParseStatus = "uploading" }},
		{"deleted", func(seed *model.AgentRunSeed) { now := time.Now(); seed.Attachments[0].DeletedAt = &now }},
		{"oversized_total", func(seed *model.AgentRunSeed) { seed.Attachments[0].FileSize = (40 << 20) + 1 }},
		{"invalid_history_role", func(seed *model.AgentRunSeed) {
			seed.History = []model.AgentMessage{{Role: "system", ContentText: "private reasoning"}}
		}},
		{"oversized_history", func(seed *model.AgentRunSeed) {
			seed.History = []model.AgentMessage{{Role: "assistant", ContentText: strings.Repeat("a", (32<<10)+1)}}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, repo, _, _, _ := newRunServiceFixture(t)
			repo.seed = tt.change
			in := runServiceInputFixture()
			in.AttachmentIDs = []string{"att_" + strings.Repeat("a", 32)}
			if _, err := s.Create(context.Background(), 41, in); err == nil {
				t.Fatal("invalid seed admitted")
			}
			if repo.record != nil {
				t.Fatal("invalid seed committed a record")
			}
		})
	}
}

func TestAgentRunServiceSourceOwnershipAndOptionalContextBounds(t *testing.T) {
	input := runServiceInputFixture()
	input.ConversationID = "conv_" + strings.Repeat("a", 32)
	input.SourceArtifactID = "art_" + strings.Repeat("b", 32)
	for _, tt := range []struct {
		name   string
		change func(*model.AgentRunSeed)
	}{
		{"missing", func(seed *model.AgentRunSeed) { seed.SourceArtifact = nil }},
		{"other_id", func(seed *model.AgentRunSeed) { seed.SourceArtifact.ArtifactNo = "art_" + strings.Repeat("c", 32) }},
		{"other_owner", func(seed *model.AgentRunSeed) { seed.SourceArtifact.UserID = 99 }},
		{"other_conversation", func(seed *model.AgentRunSeed) { seed.SourceArtifact.ConversationID = 99 }},
		{"invalid_description", func(seed *model.AgentRunSeed) { seed.SourceArtifact.Description = string([]byte{0xff}) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, repo, _, _, _ := newRunServiceFixture(t)
			repo.seed = tt.change
			if _, err := s.Create(context.Background(), 41, input); !errors.Is(err, model.ErrAgentRunInvalid) {
				t.Fatalf("source boundary: %v", err)
			}
		})
	}
	for _, summary := range []string{`{"valid":true}`, `not JSON`, `{"large":"` + strings.Repeat("x", 8<<10) + `"}`} {
		s, repo, _, _, cipher := newRunServiceFixture(t)
		description := strings.Repeat("中式庭院", 400)
		repo.seed = func(seed *model.AgentRunSeed) {
			seed.SummaryJSON = summary
			seed.SourceArtifact.Description = description
		}
		if _, err := s.Create(context.Background(), 41, input); err != nil {
			t.Fatal(err)
		}
		state, err := cipher.Open(*repo.record)
		if err != nil {
			t.Fatal(err)
		}
		if state.SourceArtifactDescription == "" || len(state.SourceArtifactDescription) > 2048 || !utf8.ValidString(state.SourceArtifactDescription) || !strings.HasPrefix(description, state.SourceArtifactDescription) {
			t.Fatal("description was not safely bounded")
		}
		if summary == `{"valid":true}` && state.SummaryJSON != summary || summary != `{"valid":true}` && state.SummaryJSON != "" {
			t.Fatal("optional summary invalidated or poisoned execution")
		}
	}
}

func TestAgentRunServiceDependencyFailureRaceReplayAndCancellation(t *testing.T) {
	ctx := context.Background()
	input := runServiceInputFixture()
	s, repo, catalog, _, _ := newRunServiceFixture(t)
	repo.lookupErr = errors.New("database private failure")
	if _, err := s.Create(ctx, 41, input); err != repo.lookupErr || catalog.calls != 0 || repo.createCalls != 0 {
		t.Fatal("lookup failure was ignored")
	}
	s, repo, catalog, _, _ = newRunServiceFixture(t)
	s.cipher = nil
	if _, err := s.Create(ctx, 41, input); !errors.Is(err, ErrRunUnavailable) || catalog.calls != 0 || repo.createCalls != 0 {
		t.Fatal("missing execution key did not fail closed")
	}
	s, repo, catalog, _, _ = newRunServiceFixture(t)
	catalog.err = ErrModelUnavailable
	if _, err := s.Create(ctx, 41, input); !errors.Is(err, ErrModelUnavailable) || repo.createCalls != 0 {
		t.Fatal("unavailable exact model was bypassed")
	}
	s, repo, _, _, _ = newRunServiceFixture(t)
	_, meta, err := normalizeCreateRun(input)
	if err != nil {
		t.Fatal(err)
	}
	repo.createResult = &model.AgentRunRecord{Run: model.AgentRun{ID: 99, UserID: 41, TaskNo: "run_" + strings.Repeat("a", 32), UserPrompt: input.Prompt, Status: model.AgentRunStatusQueued, IdempotencyKey: input.ClientRequestID}, ConversationNo: "conv_" + strings.Repeat("b", 32), Request: meta}
	result, err := s.Create(ctx, 41, input)
	if err != nil || !result.Reused || result.TaskNo != repo.createResult.Run.TaskNo {
		t.Fatalf("transaction replay not reported: %+v %v", result, err)
	}
	repo.record = repo.createResult
	for _, user := range []int64{0, -1} {
		if _, err := s.Cancel(ctx, user, result.TaskNo); !errors.Is(err, model.ErrAgentRunNotFound) {
			t.Fatal("invalid cancel owner accepted")
		}
	}
	if _, err := s.Cancel(ctx, 41, "not-a-run"); !errors.Is(err, model.ErrAgentRunNotFound) || repo.cancelCalls != 0 {
		t.Fatal("invalid task ID reached repository")
	}
	if _, err := s.Cancel(ctx, 99, result.TaskNo); !errors.Is(err, model.ErrAgentRunNotFound) {
		t.Fatal("foreign cancel accepted")
	}
	cancelled, err := s.Cancel(ctx, 41, result.TaskNo)
	if err != nil || cancelled.Status != model.AgentRunStatusCancelRequested || repo.lastUser != 41 || repo.lastKey != result.TaskNo {
		t.Fatalf("cancel did not preserve worker disposition: %+v %v", cancelled, err)
	}
}

// The historical digest is pinned to the serialized pre-policy request. It is
// intentionally not computed by production code under test.
func TestAgentHomePolicyLegacyReceiptAndClientOverrides(t *testing.T) {
	s, repo, catalog, _, _ := newRunServiceFixture(t)
	in := runServiceInputFixture()
	in.ModelCode = "retired-from-client"
	receipt, err := s.Create(context.Background(), 41, in)
	if err != nil || catalog.code != "" || repo.record.Run.ModelCode != "design_pro" {
		t.Fatalf("client selected model: %v", err)
	}
	canonical := repo.record.Request.RequestDigest
	for _, digest := range []string{canonical, "d22135d2e75c0ed72c2afd5b3ff17b4505d96ffb9628bf675f5e9a9b6aae6f65"} {
		repo.record.Request.RequestDigest = digest
		for _, code := range []string{"", "design_pro", "invalid reserved !"} {
			in.ModelCode = code
			got, err := s.Create(context.Background(), 41, in)
			if err != nil || !got.Reused || got.TaskNo != receipt.TaskNo || repo.createCalls != 1 || catalog.calls != 1 {
				t.Fatalf("did not replay original receipt: %+v %v", got, err)
			}
		}
		changed := in
		changed.Prompt += "changed"
		if _, err := s.Create(context.Background(), 41, changed); !errors.Is(err, model.ErrAgentRunConflict) {
			t.Fatalf("changed prompt reused old receipt: %v", err)
		}
	}
}

func TestAgentHomePolicyChangesOnlyNewRunSnapshots(t *testing.T) {
	s, repo, _, data, cipher := newRunServiceFixture(t)
	entry := &data.entries[0]
	entry.ReasoningEffortsJSON = `["low","high"]`
	entry.ReasoningEffort = "high"
	in := runServiceInputFixture()
	in.ModelCode = "" // current mini-program, no model selection on a new run
	if _, err := s.Create(context.Background(), 41, in); err != nil {
		t.Fatal(err)
	}
	first := *repo.record
	entry.ReasoningEffort = "low"
	entry.ModelID = "new-model-id"
	in.ClientRequestID = "request_fixture_0002"
	in.ModelCode = "not_the_server_model"
	if _, err := s.Create(context.Background(), 41, in); err != nil {
		t.Fatal(err)
	}
	for i, tc := range []struct {
		r          model.AgentRunRecord
		id, effort string
	}{{first, "actual-model-id", "high"}, {*repo.record, "new-model-id", "low"}} {
		state, err := cipher.Open(tc.r)
		if err != nil {
			t.Fatal(err)
		}
		if state.Selection.Catalog.ModelID != tc.id || state.Selection.ReasoningEffort != tc.effort {
			t.Fatalf("run %d did not retain its model and effort", i)
		}
	}
}

// Simulates an old instance committing after the first lookup, before the
// new instance obtains the per-user INSERT lock.
type legacyInsertWinner struct {
	*runServiceRepositoryFixture
	read int
}

func (r *legacyInsertWinner) ByIdempotency(ctx context.Context, user int64, key string) (*model.AgentRunRecord, error) {
	r.read++
	if r.read == 1 {
		return nil, model.ErrAgentRunNotFound
	}
	return r.runServiceRepositoryFixture.ByIdempotency(ctx, user, key)
}

func TestAgentHomePolicyRollingUpdateReturnsWinningLegacyReceipt(t *testing.T) {
	s, repo, _, _, _ := newRunServiceFixture(t)
	in := runServiceInputFixture()
	receipt, err := s.Create(context.Background(), 41, in)
	if err != nil {
		t.Fatal(err)
	}
	repo.record.Request.RequestDigest = "d22135d2e75c0ed72c2afd5b3ff17b4505d96ffb9628bf675f5e9a9b6aae6f65"
	repo.createErr = model.ErrAgentRunConflict
	s.repo = &legacyInsertWinner{runServiceRepositoryFixture: repo}
	in.ModelCode = ""
	got, err := s.Create(context.Background(), 41, in)
	if err != nil || !got.Reused || got.TaskNo != receipt.TaskNo {
		t.Fatalf("mixed-version duplicate: %+v %v", got, err)
	}
}

func TestAgentHomePolicyPlanningAndExecutionUseFrozenSelection(t *testing.T) {
	x := &runProcessorExecution{state: &RunExecutionContext{Version: 2, Selection: ModelSelection{Catalog: model.AgentModelCatalog{ModelID: "frozen-id"}, ReasoningEffort: "high"}}}
	for _, purpose := range []string{runPurposePlanning, runPurposeExecution} {
		x.state.RequestPurpose = purpose
		req, err := x.request(false)
		if err != nil || req.ReasoningEffort != "high" || req.ModelID != "frozen-id" {
			t.Fatalf("lost frozen %s policy: %+v %v", purpose, req, err)
		}
	}
}
