package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"service/component"
	"service/model"
)

// A historical child remains immutable, including its billing and previews.
// A corrected export belongs to one document and is only visible with that
// document. The staged reference also survives a lost publish acknowledgement.
type planEdition struct {
	RunID    int64               `json:"run_id"`
	Document string              `json:"document,omitempty"`
	Pages    map[string]planCopy `json:"pages"`
}

type planCopy struct {
	Artifact    string                    `json:"artifact"`
	OriginalSHA string                    `json:"original_sha"`
	SourceSHA   string                    `json:"source_sha"`
	Corrected   model.AgentInternalObject `json:"corrected"`
}

type planFix func(documentPlanImage, model.AgentInternalObject, []byte, []byte) error

func (t *BuildDocumentTool) preparePlanEdition(ctx context.Context, in ToolInvocation, state *model.AgentTaskState, root string) (*planEdition, error) {
	run := in.Claim.Run
	if !t.VerifyPlanGeometry || in.DraftGoalVersion != 0 {
		return nil, t.verifyPlanGeometry(ctx, state, run.UserID, run.ConversationID)
	}
	edition := &planEdition{RunID: run.ID, Pages: map[string]planCopy{}}
	err := t.inspectPlans(ctx, state, run.UserID, run.ConversationID, func(image documentPlanImage, ref model.AgentInternalObject, source, raw []byte) error {
		if root == "" || image.Source == "" || image.Page < 1 || ref.SHA256 == "" || ctx.Err() != nil {
			return errPlanGeometryReview
		}
		if _, ok := edition.Pages[image.PageKey]; ok {
			return ErrToolResultInvalid
		}
		fixed, _, err := component.LockPlanGeometry(raw, source)
		if err != nil {
			return errPlanGeometryReview
		}
		preview, err := component.AddWatermark(fixed, "")
		if err != nil || len(preview) == 0 || bytes.Equal(preview, fixed) {
			return ErrUnavailable
		}
		obj, err := t.InternalAssets.Put(ctx, run.UserID, run.ConversationID, "image/png", fixed)
		if err != nil || model.ValidateAgentInternalObject(obj, run.UserID, run.ConversationID) != nil {
			return ErrUnavailable
		}
		stored, err := t.InternalAssets.GetOwned(ctx, run.UserID, run.ConversationID, obj)
		if err != nil || !bytes.Equal(stored, fixed) {
			return ErrUnavailable
		}
		// Replace only this invocation's private rendering copy. All locators
		// reference this same asset, so they receive the correction as well.
		if err := os.WriteFile(filepath.Join(root, "artifact-"+image.ArtifactID+".png"), preview, 0600); err != nil {
			return ErrUnavailable
		}
		edition.Pages[image.PageKey] = planCopy{Artifact: image.ArtifactID, SourceSHA: ref.SHA256, OriginalSHA: fmt.Sprintf("%x", sha256.Sum256(raw)), Corrected: obj}
		return nil
	})
	if err != nil || len(edition.Pages) == 0 {
		return nil, err
	}
	return edition, nil
}

// No file access or provider requests under the existing task lease.
func (e *planEdition) stage(ctx context.Context, in ToolInvocation, rendered *model.AgentTaskState) error {
	expected, err := loadDesignGoal(rendered)
	if err != nil || e.RunID <= 0 || in.TaskClaim.RunID != e.RunID {
		return ErrToolResultInvalid
	}
	_, err = in.Tasks.Update(ctx, in.TaskClaim, func(s *model.AgentTaskState) error {
		g, err := loadDesignGoal(s)
		if err != nil || g.LastRun != e.RunID || g.Version != expected.Version || g.Document != expected.Document || !designPDF(g.Intent) || len(g.Sources) == 0 {
			return model.ErrAgentTaskConflict
		}
		if _, err := g.bookletSourceReview(s); err != nil {
			return err
		}
		matched := 0
		for _, item := range g.Items {
			if rev, ok := e.Pages[item.ID]; ok {
				if item.Kind != "color_plan" || item.ArtifactID != rev.Artifact || g.PageAssets[item.ID].SHA256 != rev.SourceSHA {
					return model.ErrAgentTaskConflict
				}
				matched++
			}
		}
		if matched != len(e.Pages) {
			return model.ErrAgentTaskConflict
		}
		g.PendingPlans = e
		return g.store(s)
	})
	return err
}

func (g *designGoal) activatePlans(run int64, document string) {
	if g.ExportedPlans != nil && g.ExportedPlans.Document == document && g.ExportedPlans.RunID == run {
		return
	}
	g.ExportedPlans = nil
	if g.PendingPlans != nil && g.PendingPlans.RunID == run {
		g.PendingPlans.Document = document
		g.ExportedPlans = g.PendingPlans
	}
	g.PendingPlans = nil
}

// Resolve only after verifying both the original child and the current run.
// Never fall back to an obsolete picture if the private correction is lost.
func exportedPlan(ctx context.Context, assets InternalAssetStore, owner, conversation int64, g *designGoal, t DesignTarget, sha string) ([]byte, error) {
	e := g.ExportedPlans
	if e == nil || g.Document == "" {
		return nil, nil
	}
	if e.Document != g.Document || !model.IsAgentDocumentNo(g.Document) || e.RunID <= 0 || e.RunID > g.LastRun {
		return nil, model.ErrAgentRunConflict
	}
	rev, ok := e.Pages[t.ID]
	if !ok {
		return nil, nil
	}
	if assets == nil || t.Kind != "color_plan" || rev.Artifact != t.ArtifactID || rev.OriginalSHA != sha || rev.SourceSHA == "" || rev.SourceSHA != g.PageAssets[t.ID].SHA256 || rev.Corrected.MIMEType != "image/png" || model.ValidateAgentInternalObject(rev.Corrected, owner, conversation) != nil {
		return nil, model.ErrAgentRunConflict
	}
	corrected, err := assets.GetOwned(ctx, owner, conversation, rev.Corrected)
	if err != nil || int64(len(corrected)) != rev.Corrected.Size || fmt.Sprintf("%x", sha256.Sum256(corrected)) != rev.Corrected.SHA256 {
		return nil, ErrUnavailable
	}
	return corrected, nil
}

// A published correction must still match the frozen source after the task
// moves on. Archive only its independent source digest, never the page handle.
func (g designGoal) archivedReceipt() ([]byte, error) {
	live := g.PageAssets
	g.PageAssets = nil
	if e := g.ExportedPlans; e != nil && g.Document != "" && e.Document == g.Document {
		g.PageAssets = make(map[string]model.AgentInternalObject, len(e.Pages))
		for id := range e.Pages {
			if ref, ok := live[id]; ok {
				g.PageAssets[id] = model.AgentInternalObject{SHA256: ref.SHA256}
			}
		}
	}
	return json.Marshal(g)
}
