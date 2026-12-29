package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/google/uuid"
	"service/model"
)

// Re-resolve the user's frozen model at each batch boundary. Connection()
// also checks the live provider before each individual model request.
func (x *runProcessorExecution) sameBatchModel(ctx context.Context) bool {
	before := x.state.Selection
	a := before.Catalog
	live, err := x.p.catalog.Resolve(ctx, a.ModelCode, []string{"text", "function_call"})
	b := live.Catalog
	return err == nil && a.ModelCode == b.ModelCode && a.ProviderCode == b.ProviderCode && a.ModelID == b.ModelID &&
		before.ProviderFingerprint == live.ProviderFingerprint && a.InputPricePerMillion == b.InputPricePerMillion &&
		a.CachedInputPricePerMillion == b.CachedInputPricePerMillion && a.OutputPricePerMillion == b.OutputPricePerMillion && a.Currency == b.Currency
}

// Insert the successor in the same transaction that archives the parent.
// Neither model output nor a replayed "continue" message carries authority.
// An interrupted/rejected admission leaves the last receipt available.
func (x *runProcessorExecution) nextFullBatch(g designGoal, goalJSON []byte, sections int) (*model.AgentNextBatch, error) {
	s, p := x.state, x.lease.claim.Run
	if !s.FullBatch || s.DesignDraft || s.RevisionTarget != "" || s.ToolFailures != 0 || s.DesignVersion != g.Version ||
		p.CancelRequested || x.lease.userCancel.Load() || g.Document != "" || !g.validFullBatch(p.ID) || g.incompleteBatch(p.ID) || g.Attempts != len(g.BatchTargets) {
		return nil, nil
	}
	f := g.FullBatch
	offset := f.Offset + len(g.BatchTargets)
	prompt := "继续整套出图"
	if offset == len(f.Targets) {
		// A text-only batch must add at least one required section. Do not
		// keep spending on a provider that repeatedly returns an early final.
		if !designPDF(g.Intent) || !g.imagesReady() || (len(g.BatchTargets) == 0 && sections <= f.Sections) {
			return nil, nil
		}
		prompt = autoBookletPrompt
	}
	return x.continueBatch(g, goalJSON, prompt, offset, sections)
}

func (x *runProcessorExecution) continueBatch(g designGoal, goalJSON []byte, prompt string, offset, sections int) (*model.AgentNextBatch, error) {
	s, parent := x.state, x.lease.claim.AgentRunRecord
	p := parent.Run
	uid, err := uuid.NewRandom()
	if err != nil {
		return nil, err
	}
	key := autoBatchKeyPrefix + p.TaskNo
	input := CreateRunInput{ClientRequestID: key, ConversationID: parent.ConversationNo, Prompt: prompt, ModelCode: p.ModelCode, AttachmentIDs: []string{}}
	run := model.AgentRun{TaskNo: "run_" + strings.ReplaceAll(uid.String(), "-", ""), IdempotencyKey: key, ParentRunID: &p.ID, UserID: p.UserID, ConversationID: p.ConversationID, ModelCode: p.ModelCode, ProviderCode: p.ProviderCode, ModelID: p.ModelID, UserPrompt: prompt, Status: model.AgentRunStatusQueued, CurrentStage: "queued"}
	active, daily := runAdmissionLimits()
	spec := model.AgentRunCreateSpec{Run: run, Title: prompt, Request: createRunMeta(input), MaxActivePerUser: active, MaxRunsPerUserDay: daily}
	var approved *model.AgentIntentRecord
	spec.PrepareDesignBatch = func(previous, id int64, raw []byte) ([]byte, *model.AgentIntentRecord, error) {
		// Both values originate from the same goal_json column, second read FOR UPDATE.
		var locked designGoal
		if previous != p.ID || id <= previous || !bytes.Equal(goalJSON, raw) || json.Unmarshal(raw, &locked) != nil {
			return nil, nil, model.ErrAgentRunConflict
		}
		if s.Spatial {
			if locked.Spatial == nil || locked.LastRun != previous || locked.Version != s.DesignVersion || locked.Spatial.Status == "completed" || locked.Spatial.Status == "needs_review" {
				return nil, nil, model.ErrAgentRunConflict
			}
			locked.LastRun, locked.BatchRun, locked.Quote.ApprovedRun = id, id, id
		} else {
			if !locked.validFullBatch(previous) {
				return nil, nil, model.ErrAgentRunConflict
			}
			locked.startFullBatch(id, offset, sections)
		}
		data, intent, err := locked.mobileBatchRecord()
		approved = intent
		return data, intent, err
	}
	seal := func(seed model.AgentRunSeed) (string, error) {
		actual := seed.Record.Run
		if approved == nil || seed.PreviousRunID != p.ID || actual.UserID != p.UserID || actual.ConversationID != p.ConversationID || actual.TaskNo != run.TaskNo ||
			len(seed.Attachments) != 0 || seed.SourceArtifact != nil || !designCapabilities(approved.Plan, s.Tools) {
			return "", model.ErrAgentRunConflict
		}
		// Carry the original compact history, not the previous model's raw tool
		// replies. Current deliverables and required chapters come from agent_tasks.
		state := &RunExecutionContext{Version: 2, DesignPolicy: true, RoomChecks: g.RoomChecks, Spatial: s.Spatial, FullBatch: s.FullBatch, DesignVersion: g.Version, PreviousRunID: p.ID,
			RequestPurpose: runPurposeExecution, Phase: RunPhaseReady, Selection: s.Selection, Prompt: prompt, Intent: approved, Tools: s.Tools, History: s.History, SummaryJSON: s.SummaryJSON}
		if err := validateRunInitialInputBudget(state); err != nil {
			return "", model.ErrAgentRunConflict
		}
		return x.p.cipher.Seal(seed.Record, state)
	}
	return &model.AgentNextBatch{Spec: spec, Seal: seal}, nil
}
