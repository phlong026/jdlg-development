package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"service/model"
)

const mobileBatchPrefix = "按计划出图 "

func batchCommand(prompt string) bool {
	return strings.HasPrefix(prompt, spatialPrefix) || strings.HasPrefix(prompt, mobileBatchPrefix) || strings.HasPrefix(prompt, fullBatchPrefix)
}

// Model context needs the confirmed order, not the UI revision.
func modelBatchText(text string) string {
	if token, n, _ := parseSpatial(text); token != "" {
		if n == 0 {
			return "核对空间效果图与原始户型，仅检查。"
		}
		return "核对空间效果图与原始户型，按已确认的上限修正并复核后重新出册。"
	}
	if token, _, _ := parseFullBatch(text); token != "" {
		return "按已确认清单依次出图。每次只执行服务端分配的本批交付项，全部完成后按确认的目标交付。"
	}
	if _, ids := parseBatch(text); len(ids) > 0 {
		return "按已确认的顺序仅生成本批交付项：" + strings.Join(ids, "、") + "。其余项目留待另行确认。"
	}
	return text
}

// This fingerprint is a revision check, never an access credential. The
// receipt omits PageAssets; their immutable fingerprints are already quoted.
func (g designGoal) batchToken() string {
	if !g.validViews() || g.Version < 1 || g.LastRun < g.Version || g.SelectionPending || g.Note != "" || !designWorkflow(g.Intent.Workflow) ||
		g.Intent.Domain == "general" || g.Quote.IssuedRun <= 0 || g.Quote.IssuedRun > g.LastRun || len(g.Quote.Code) != 10 ||
		g.Quote.Unit < 0 || g.Quote.Unit > 9007199254740991/3 || len(g.Items) == 0 || len(g.Items) > model.MaxAgentQueryDesignItems {
		return ""
	}
	available := false
	for _, t := range g.Items {
		if t.Question == "" && t.ArtifactID == "" && t.ExecutionID == "" {
			available = true
			break
		}
	}
	if !available {
		return ""
	}
	g.PageAssets = nil
	g.FullBatchExpired = false
	data, err := json.Marshal(g)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}

func parseBatch(prompt string) (string, []string) {
	raw, ok := strings.CutPrefix(prompt, mobileBatchPrefix)
	if !ok {
		return "", nil
	}
	parts := strings.Split(raw, " ")
	if len(parts) < 2 || len(parts) > 4 || len(parts[0]) != 32 || strings.Trim(parts[0], "0123456789abcdef") != "" {
		return "", nil
	}
	for i, id := range parts[1:] {
		if !deliveryID(id) || slices.Contains(parts[1:i+1], id) {
			return "", nil
		}
	}
	return parts[0], parts[1:]
}

func (g designGoal) acceptsBatch(prompt string, previous int64) bool {
	token, ids := parseBatch(prompt)
	if token == "" || previous != g.LastRun || token != g.batchToken() || (g.PlanRevision > 0 && g.samplePending()) {
		return false
	}
	for _, id := range ids {
		found := false
		for _, t := range g.Items {
			if t.ID == id {
				if found || t.Question != "" || t.ArtifactID != "" || t.ExecutionID != "" {
					return false
				}
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// An explicit selection authorizes exactly these items once, preserving the
// full original goal for the next batch and for the final completeness check.
func (g *designGoal) approveBatch(prompt string, previous, run int64) error {
	if strings.HasPrefix(prompt, fullBatchPrefix) {
		return g.approveFullBatch(prompt, previous, run)
	}
	_, ids := parseBatch(prompt)
	if run <= previous || len(ids) == 0 {
		return errDesignNotAllowed
	}
	if !g.acceptsBatch(prompt, previous) {
		return errDesignNotAllowed
	}
	g.LastRun, g.BatchRun, g.Quote.ApprovedRun = run, run, run
	g.FullBatch = nil
	g.BatchTargets, g.Attempts, g.OrderedBatch = ids, 0, true
	return nil
}

// The model can name only the next item. A known failed attempt consumes its
// place in this batch. An unresolved claim blocks later items until reconciled.
func (g *designGoal) nextOrderedTarget() string {
	for _, id := range g.BatchTargets {
		for _, t := range g.Items {
			if t.ID != id || t.ArtifactID != "" {
				continue
			}
			if t.ExecutionID != "" {
				return ""
			}
			if t.RunID != g.BatchRun {
				return id
			}
		}
	}
	return ""
}

// A confirmed batch is already a complete instruction. Resolve it from the
// user's frozen goal, never from a second model prediction.
func (g *designGoal) prepareMobileBatch(prompt string, previous, run int64, raw []byte) ([]byte, *model.AgentIntentRecord, error) {
	if json.Unmarshal(raw, g) != nil || g.approveBatch(prompt, previous, run) != nil {
		return nil, nil, model.ErrAgentRunConflict
	}
	return g.mobileBatchRecord()
}

// Billing reads the run's count as an image ceiling. The goal keeps the
// original document count. An approved subset cannot raise an image limit.
func (g *designGoal) freezeBatchCount(plan *model.AgentIntentPlan) {
	if g.Spatial != nil {
		plan.ExpectedCount = nil
		if n := int64(g.Spatial.Limit - g.Spatial.Attempts); n > 0 {
			plan.ExpectedCount = &n
		}
		return
	}
	n := int64(len(g.BatchTargets))
	if n == 0 {
		if g.FullBatch != nil { // section-only continuation
			plan.ExpectedCount = nil
		}
		return
	}
	if g.FullBatch == nil && !designPDF(*plan) && plan.ExpectedCount != nil {
		n = min(n, *plan.ExpectedCount)
	}
	plan.ExpectedCount = &n
}

func (g *designGoal) mobileBatchRecord() ([]byte, *model.AgentIntentRecord, error) {
	plan := g.Intent
	plan.Domain, plan.AttachmentIDs = "architecture", nil
	g.freezeBatchCount(&plan)
	record := &model.AgentIntentRecord{Version: 1, Plan: plan, Decision: "execute"}
	goal, err := json.Marshal(g)
	return goal, record, err
}
