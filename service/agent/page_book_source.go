package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"service/component"
	"service/model"
)

type bookHeader struct {
	Document string `json:"document"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle,omitempty"`
	Date     string `json:"date,omitempty"`
}

// The existing quotation, drawing and review path owns all paid work.
// Opening an outline only freezes an already complete, owned set of inputs.
func (t *BuildDocumentTool) bookSource(ctx context.Context, run model.AgentQueryRun, state *model.AgentTaskState) (proposalSnapshot, *model.AgentTaskState, error) {
	invalid := model.ErrAgentRunConflict
	g, e := loadDesignGoal(state)
	if e != nil || g.Version == 0 || g.LastRun != run.ID || !designPDF(g.Intent) || !g.imagesReady() || run.CancelRequested || run.Status == model.AgentRunStatusCancelled {
		return proposalSnapshot{}, nil, invalid
	}
	unmeasured, e := g.bookletSourceReview(state)
	if e != nil {
		return proposalSnapshot{}, nil, invalid
	}
	// Reconstruct the original input before choosing the edition's wording.
	filtered, e := selectDesignDocumentState(state, true)
	if e != nil {
		return proposalSnapshot{}, nil, invalid
	}
	h := bookHeader{Title: "住宅室内设计方案册"}
	if floorComparison(g.Intent) {
		h.Title = "原始平面与彩平对照"
	}
	if g.BookHeader != nil && g.Document != "" && g.BookHeader.Document == g.Document {
		h = *g.BookHeader
	} else if g.Document != "" && t.FindParent != nil {
		doc, err := t.FindParent(ctx, run.UserID, run.ConversationID, g.Document)
		if err != nil || doc == nil || doc.DocumentNo != g.Document {
			return proposalSnapshot{}, nil, invalid
		}
		h.Title = strings.TrimSuffix(doc.Title, reviewCopySuffix)
	}
	// Only these server-selected IDs can be resolved by the worker.
	assets := map[string]map[string]string{}
	for _, item := range g.Items {
		assets["artifact-"+item.ArtifactID] = map[string]string{}
		if _, ok := g.PageAssets[item.pageKey()]; ok {
			assets["floor-"+item.pageKey()] = map[string]string{}
		}
	}
	snap, e := t.buildSnapshot(filtered, h.Title, assets)
	if e != nil {
		return proposalSnapshot{}, nil, invalid
	}
	snap.Date, snap.Subtitle = h.Date, h.Subtitle
	markBookReview(&snap, g.editionReviewNote(unmeasured))
	snap.Assets = nil
	filtered.Document, filtered.Counters, filtered.Style = nil, nil, nil
	return snap, filtered, nil
}

// An existing outline may be bound to the exact text from before source
// citations were removed. Only new editions get the new wording. An edited
// snapshot is never used as an input to this projection.
func (s *PageBookService) editionSource(ctx context.Context, r model.AgentQueryRun, binding string) (proposalSnapshot, *model.AgentTaskState, error) {
	snap, src, err := s.source(ctx, r)
	if err != nil || binding != "" && bookBinding(snap) == binding {
		return snap, src, err
	}
	snap.Sections = slices.Clone(snap.Sections)
	for i, section := range snap.Sections {
		snap.Sections[i].Content = bookletProse(section.Kind, section.Content)
	}
	return snap, src, nil
}

func bookReviewNote(plan, rooms bool) string {
	switch {
	case plan && rooms:
		return "设计参考 · 原图及效果图尺寸待核"
	case plan:
		return "设计参考 · 原图尺寸待核"
	case rooms:
		return "设计参考 · 效果图尺寸待核"
	}
	return ""
}
func markBookReview(s *proposalSnapshot, note string) {
	if note == "" {
		return
	}
	if len([]rune(s.Subtitle))+len([]rune(note))+1 <= 128 {
		s.Subtitle = strings.TrimSpace(note + "\n" + s.Subtitle)
	} else {
		s.Title = note + "\n" + s.Title
	}
}

// Recheck original plans, including any *published* geometry corrections.
// A corrected raw object is never exposed through a preview endpoint.
func (t *BuildDocumentTool) bookAssets(ctx context.Context, run model.AgentQueryRun, state *model.AgentTaskState, dir string) (map[string]map[string]string, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	g, err := loadDesignGoal(state)
	if err != nil {
		return nil, err
	}
	assets, _, err := t.prepareDocumentAssets(ctx, state, dir, run.UserID, run.ConversationID, false)
	if err != nil || documentArtifactAssetCount(assets) != len(g.Items) {
		return nil, ErrUnavailable
	}
	tool := *t
	tool.VerifyPlanGeometry = true
	tool.RawImageSource = func(c context.Context, uid, cid int64, id string) ([]byte, error) {
		var raw []byte
		var e error
		if t.RawImageSource != nil {
			raw, e = t.RawImageSource(c, uid, cid, id)
		} else if t.Images != nil && t.ImageSource == nil {
			raw, e = t.Images.Read(c, uid, cid, id)
		} else {
			return nil, ErrUnavailable
		}
		if e != nil || len(raw) == 0 {
			return nil, ErrUnavailable
		}
		for _, item := range g.Items {
			if item.ArtifactID != id {
				continue
			}
			fixed, e := exportedPlan(c, t.InternalAssets, uid, cid, &g, item, bookHash(raw))
			if e != nil {
				return nil, e
			}
			if len(fixed) == 0 {
				return raw, nil
			}
			preview, e := component.AddWatermark(fixed, "")
			if e != nil || len(preview) == 0 || bookHash(preview) == bookHash(fixed) {
				return nil, ErrUnavailable
			}
			if e = os.WriteFile(filepath.Join(dir, "artifact-"+id+".png"), preview, 0600); e != nil {
				return nil, e
			}
			return fixed, nil
		}
		return nil, ErrUnavailable
	}
	if err = tool.verifyPlanGeometry(ctx, state, run.UserID, run.ConversationID); err != nil {
		return nil, err
	}
	return assets, nil
}
