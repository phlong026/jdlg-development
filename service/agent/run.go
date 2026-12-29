package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"service/model"
)

var ErrRunUnavailable = errors.New("agent run service unavailable")

type CreateRunInput struct {
	DirectImageRelease string   `json:"-"` // Historical tasks only. New requests must confirm their quote.
	ClientRequestID    string   `json:"client_request_id"`
	ConversationID     string   `json:"conversation_id"`
	Prompt             string   `json:"prompt"`
	AttachmentIDs      []string `json:"attachment_ids"`
	ModelCode          string   `json:"model_code"`
	SourceArtifactID   string   `json:"source_artifact_id"`
	ProjectID          string   `json:"project_id,omitempty"`
	ProjectNoteIDs     []string `json:"project_note_ids,omitempty"`
	TemplateIDs        []int64  `json:"template_ids,omitempty"`
	WebQuery           string   `json:"web_query,omitempty"`
}

type RunReceipt struct {
	ConversationID string `json:"conversation_id"`
	TaskNo         string `json:"task_no"`
	Status         string `json:"status"`
	Title          string `json:"title"`
	Reused         bool   `json:"reused"`
}

type RunService struct {
	spatialPrice    spatialPrice
	repo            model.AgentRunRepository
	catalog         RunModelCatalog
	cipher          *RunContextCipher
	tools           ToolRuntime
	projectResolver ProjectAccessResolver
	Sources         *RunSourceService
}

func NewRunService(repo model.AgentRunRepository, catalog RunModelCatalog, cipher *RunContextCipher, tools ToolRuntime) *RunService {
	return &RunService{repo: repo, catalog: catalog, cipher: cipher, tools: tools}
}

// SetProjectResolver enables first-run project binding only when the project
// note feature is explicitly wired. An empty project_id retains legacy runs.
func (s *RunService) SetProjectResolver(resolve ProjectAccessResolver) {
	if s != nil {
		s.projectResolver = resolve
	}
}

var runClientRequestID = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
var runConversationID = regexp.MustCompile(`^conv_[0-9a-f]{32}$`)
var runTaskID = regexp.MustCompile(`^run_[0-9a-f]{32}$`)
var runAttachmentID = regexp.MustCompile(`^att_[0-9a-f]{32}$`)
var runArtifactID = regexp.MustCompile(`^art_[0-9a-f]{32}$`)
var runProjectID = regexp.MustCompile(`^[A-Za-z0-9_-]{8,128}$`)

func normalizeCreateRun(input CreateRunInput) (CreateRunInput, model.AgentRunRequestMeta, error) {
	input.Prompt = strings.TrimSpace(input.Prompt)
	if err := input.normalizeSources(); err != nil {
		return input, model.AgentRunRequestMeta{}, err
	}
	if !runClientRequestID.MatchString(input.ClientRequestID) || !modelCodePattern.MatchString(input.ModelCode) || len(input.Prompt) == 0 || len(input.Prompt) > 8<<10 || !utf8.ValidString(input.Prompt) || strings.IndexFunc(input.Prompt, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' }) >= 0 || len(input.AttachmentIDs) > ResponsesMaxAttachments || (input.ConversationID != "" && !runConversationID.MatchString(input.ConversationID)) || (input.SourceArtifactID != "" && (!runArtifactID.MatchString(input.SourceArtifactID) || input.ConversationID == "")) || (input.ProjectID != "" && (!runProjectID.MatchString(input.ProjectID) || input.ConversationID != "")) {
		return input, model.AgentRunRequestMeta{}, model.ErrAgentRunInvalid
	}
	if strings.HasPrefix(strings.ToLower(input.ClientRequestID), autoBatchKeyPrefix) {
		return input, model.AgentRunRequestMeta{}, model.ErrAgentRunInvalid
	}
	if batchCommand(input.Prompt) {
		token, _ := parseBatch(input.Prompt)
		full, _, _ := parseFullBatch(input.Prompt)
		spatial, _, _ := parseSpatial(input.Prompt)
		if (token == "" && full == "" && spatial == "") || input.ConversationID == "" || len(input.AttachmentIDs) > 0 || input.SourceArtifactID != "" {
			return input, model.AgentRunRequestMeta{}, model.ErrAgentRunInvalid
		}
	}
	seen := map[string]bool{}
	for _, id := range input.AttachmentIDs {
		if !runAttachmentID.MatchString(id) || seen[id] {
			return input, model.AgentRunRequestMeta{}, model.ErrAgentRunInvalid
		}
		seen[id] = true
	}
	if input.AttachmentIDs == nil {
		input.AttachmentIDs = []string{}
	}
	return input, createRunMeta(input), nil
}

func createRunMeta(input CreateRunInput) model.AgentRunRequestMeta {
	// The idempotency key is the lookup key, not part of request semantics.
	semantic := input
	semantic.ClientRequestID = ""
	data, _ := json.Marshal(semantic)
	digest := sha256.Sum256(data)
	return model.AgentRunRequestMeta{RequestDigest: hex.EncodeToString(digest[:]), RequestedConversationNo: input.ConversationID, AttachmentIDs: append([]string{}, input.AttachmentIDs...), SourceArtifactID: input.SourceArtifactID}
}

func runReceipt(record *model.AgentRunRecord, reused bool) RunReceipt {
	title := strings.Join(strings.Fields(record.Run.UserPrompt), " ")
	runes := []rune(title)
	if len(runes) > 40 {
		title = string(runes[:40]) + "…"
	}
	return RunReceipt{ConversationID: record.ConversationNo, TaskNo: record.Run.TaskNo, Status: record.Run.Status, Title: title, Reused: reused}
}

func (s *RunService) Create(ctx context.Context, userID int64, input CreateRunInput) (RunReceipt, error) {
	if userID <= 0 {
		return RunReceipt{}, model.ErrAgentRunInvalid
	}
	in, meta, err := normalizeCreateRun(input)
	if err != nil {
		return RunReceipt{}, err
	}
	if s == nil || s.repo == nil {
		return RunReceipt{}, ErrRunUnavailable
	}
	existing, err := s.repo.ByIdempotency(ctx, userID, in.ClientRequestID)
	if err == nil {
		if existing == nil || existing.Request.RequestDigest != meta.RequestDigest {
			return RunReceipt{}, model.ErrAgentRunConflict
		}
		return runReceipt(existing, true), nil
	}
	if !errors.Is(err, model.ErrAgentRunNotFound) {
		return RunReceipt{}, err
	}
	if IsLegacyImageConfirmation(in.Prompt) {
		return s.confirmLegacyImages(ctx, userID, in)
	}
	if !s.cipher.Ready() || s.catalog == nil {
		return RunReceipt{}, ErrRunUnavailable
	}
	selection, err := s.catalog.Resolve(ctx, in.ModelCode, []string{"text"})
	if err != nil {
		return RunReceipt{}, err
	}
	var projectContext *model.AgentProjectContextBinding
	var sourceProject ProjectBindingInput
	if in.ProjectID != "" {
		if s.projectResolver == nil {
			return RunReceipt{}, model.ErrAgentRunInvalid
		}
		bound, err := s.projectResolver(ctx, userID, in.ProjectID)
		if err != nil {
			return RunReceipt{}, err
		}
		bound, err = normalizeProjectBinding(bound)
		if err != nil || bound.ProjectID != in.ProjectID {
			return RunReceipt{}, model.ErrAgentRunInvalid
		}
		project, marshalErr := json.Marshal(bound.Project)
		if marshalErr != nil {
			return RunReceipt{}, model.ErrAgentRunInvalid
		}
		if len(in.ProjectNoteIDs) > 0 {
			sourceProject = bound
			bound.Notes = projectNoteIndexWithin(bound.Notes, projectContextSnapshotLimit)
		}
		notes, marshalErr := json.Marshal(bound.Notes)
		if marshalErr != nil {
			return RunReceipt{}, model.ErrAgentRunInvalid
		}
		projectContext = &model.AgentProjectContextBinding{ProjectID: bound.ProjectID, Project: project, Notes: notes, Source: "project_notes"}
	}
	if in.HasSources() {
		if err := s.Sources.prepare(ctx, userID, in, sourceProject, &meta); err != nil {
			return RunReceipt{}, err
		}
	}
	uid, err := uuid.NewRandom()
	if err != nil {
		return RunReceipt{}, ErrRunUnavailable
	}
	cid, err := uuid.NewRandom()
	if err != nil {
		return RunReceipt{}, ErrRunUnavailable
	}
	run := model.AgentRun{TaskNo: "run_" + strings.ReplaceAll(uid.String(), "-", ""), UserID: userID, ModelCode: selection.Catalog.ModelCode, ProviderCode: selection.Catalog.ProviderCode, ModelID: selection.Catalog.ModelID, Status: model.AgentRunStatusQueued, CurrentStage: "queued", UserPrompt: in.Prompt, IdempotencyKey: in.ClientRequestID}
	active, daily := runAdmissionLimits()
	// Persist only for a fresh run. A retry from another client must return
	// the original task without changing either its digest or billing policy.
	meta.DirectImageRelease = in.DirectImageRelease
	spec := model.AgentRunCreateSpec{Run: run, NewConversationNo: "conv_" + strings.ReplaceAll(cid.String(), "-", ""), Title: runReceipt(&model.AgentRunRecord{Run: run}, false).Title, Request: meta, ProjectContext: projectContext, MaxActivePerUser: active, MaxRunsPerUserDay: daily}
	var batch designGoal
	var approved *model.AgentIntentRecord
	spatialToken, repairs, _ := parseSpatial(in.Prompt)
	if batchCommand(in.Prompt) {
		var unit int64
		if spatialToken != "" {
			if s.spatialPrice == nil || !selection.Supports("image_input") {
				return RunReceipt{}, ErrModelCapability
			}
			if repairs > 0 {
				unit, err = s.spatialPrice(ctx, "ai_draw_multi")
				if err != nil {
					return RunReceipt{}, ErrRunUnavailable
				}
			}
		}
		spec.PrepareDesignBatch = func(previous, run int64, raw []byte) ([]byte, *model.AgentIntentRecord, error) {
			if spatialToken != "" {
				if json.Unmarshal(raw, &batch) != nil || batch.approveSpatial(in.Prompt, previous, run, unit) != nil {
					return nil, nil, model.ErrAgentRunConflict
				}
				data, intent, err := batch.mobileBatchRecord()
				approved = intent
				return data, intent, err
			}
			goal, intent, err := batch.prepareMobileBatch(in.Prompt, previous, run, raw)
			approved = intent
			return goal, intent, err
		}
	}
	record, err := s.repo.Create(ctx, spec, func(seed model.AgentRunSeed) (string, error) {
		state := &RunExecutionContext{Version: 2, DesignPolicy: true, PreviousRunID: seed.PreviousRunID, RequestPurpose: runPurposePlanning, Phase: RunPhaseReady, Selection: selection, Prompt: in.Prompt, SourceArtifactID: in.SourceArtifactID, SummaryJSON: seed.SummaryJSON}
		// A summary is optional context. Oversized or invalid legacy summaries
		// must not prevent an otherwise valid conversation from continuing.
		if len(state.SummaryJSON) > 8<<10 || (state.SummaryJSON != "" && !json.Valid([]byte(state.SummaryJSON))) {
			state.SummaryJSON = ""
		}
		if len(seed.Attachments) != len(in.AttachmentIDs) {
			return "", model.ErrAgentRunInvalid
		}
		for i, attachment := range seed.Attachments {
			if attachment.AttachmentNo != in.AttachmentIDs[i] || attachment.UserID != userID || attachment.ParseStatus != "ready" || attachment.DeletedAt != nil {
				return "", model.ErrAgentRunInvalid
			}
			if attachment.FileKind == "image" && !selection.Supports("image_input") || attachment.FileKind == "pdf" && (!selection.Supports("pdf_input") || !selection.Supports("image_input")) {
				return "", ErrModelCapability
			}
			state.Attachments = append(state.Attachments, RunAttachmentRef{attachment.AttachmentNo, attachment.FileName, attachment.MIMEType, attachment.FileKind, attachment.FileSize, attachment.SHA256})
		}
		for _, message := range seed.History {
			if (message.Role != "user" && message.Role != "assistant") || !utf8.ValidString(message.ContentText) {
				return "", model.ErrAgentRunInvalid
			}
			state.History = append(state.History, RunHistoryMessage{message.Role, message.ContentText})
		}
		if in.SourceArtifactID != "" && (seed.SourceArtifact == nil || seed.SourceArtifact.ArtifactNo != in.SourceArtifactID || seed.SourceArtifact.UserID != userID || seed.SourceArtifact.ConversationID != seed.Record.Run.ConversationID) {
			return "", model.ErrAgentRunInvalid
		}
		if seed.SourceArtifact != nil {
			description := seed.SourceArtifact.Description
			if !utf8.ValidString(description) {
				return "", model.ErrAgentRunInvalid
			}
			if len(description) > 2048 {
				description = description[:2048]
				for !utf8.ValidString(description) {
					description = description[:len(description)-1]
				}
			}
			state.SourceArtifactDescription = description
		}
		if s.tools != nil && selection.Supports("function_call") {
			for _, definition := range s.tools.Definitions() {
				if len(in.ProjectNoteIDs) > 0 && definition.Name == "search_project_notes" {
					continue
				}
				if definition.Name == "review_space" {
					state.RoomChecks = selection.Supports("image_input")
					if spatialToken == "" {
						continue
					}
					state.Spatial = true
				}
				state.Tools = append(state.Tools, RunToolDefinition{definition.Name, definition.Description, definition.Parameters})
			}
		}
		if spec.PrepareDesignBatch != nil {
			if (spatialToken != "" && !state.Spatial) || approved == nil || !selection.Supports("function_call") || !designCapabilities(approved.Plan, state.Tools) {
				return "", ErrModelCapability
			}
			state.Intent, state.DesignVersion, state.RequestPurpose = approved, batch.Version, runPurposeExecution
			state.FullBatch = batch.FullBatch != nil
			state.RoomChecks = batch.RoomChecks
		}
		if err := validateRunInitialInputBudget(state); err != nil {
			return "", err
		}
		return s.cipher.Seal(seed.Record, state)
	})
	if err != nil {
		return RunReceipt{}, err
	}
	return runReceipt(record, record.Run.TaskNo != run.TaskNo), nil
}

func (s *RunService) ConfirmImages(ctx context.Context, userID int64, taskNo string, quote model.AgentImageQuote) (RunReceipt, error) {
	if userID <= 0 || !runTaskID.MatchString(taskNo) {
		return RunReceipt{}, model.ErrAgentRunNotFound
	}
	if !quote.Valid() {
		return RunReceipt{}, model.ErrAgentRunInvalid
	}
	if s == nil || s.repo == nil {
		return RunReceipt{}, ErrRunUnavailable
	}
	record, err := s.repo.ConfirmImages(ctx, userID, taskNo, quote)
	if err != nil {
		return RunReceipt{}, err
	}
	return runReceipt(record, false), nil
}

func (s *RunService) Cancel(ctx context.Context, userID int64, taskNo string) (RunReceipt, error) {
	if userID <= 0 || !runTaskID.MatchString(taskNo) {
		return RunReceipt{}, model.ErrAgentRunNotFound
	}
	if s == nil || s.repo == nil {
		return RunReceipt{}, ErrRunUnavailable
	}
	record, err := s.repo.Cancel(ctx, userID, taskNo)
	if err != nil {
		return RunReceipt{}, err
	}
	return runReceipt(record, false), nil
}
