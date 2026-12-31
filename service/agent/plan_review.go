package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"

	"service/model"
)

// Coordinates always refer to the uncropped source page, in percent.
type PlanRoom struct {
	ID     string          `json:"id"`
	Name   string          `json:"name"`
	Box    *analyzePlanBox `json:"box"`
	Locked bool            `json:"locked"`
}
type PlanFloor struct {
	Width  int        `json:"width,omitempty"`
	Height int        `json:"height,omitempty"`
	ID     string     `json:"id"`
	Name   string     `json:"name"`
	Page   int        `json:"page"`
	Locked bool       `json:"locked"`
	Rooms  []PlanRoom `json:"rooms"`
}
type PlanReview struct {
	Token             string            `json:"token"`
	Floors            []PlanFloor       `json:"floors"`
	Style             styleCard         `json:"style"`
	StyleLocked       bool              `json:"style_locked"`
	CanAdd            bool              `json:"can_add"`
	Sample            string            `json:"sample,omitempty"`
	AcceptSample      string            `json:"accept_sample,omitempty"`
	Uncertain         []designCandidate `json:"uncertain,omitempty"`
	ReviewedUncertain bool              `json:"reviewed_uncertain,omitempty"`
	Unit              int64             `json:"unit"`
}

// A single successful first selection is a sample. Automatic batches,
// cancelled runs and a failed attempt must keep their recovery controls.
func (g designGoal) samplePending() bool {
	if !g.OrderedBatch || g.FullBatch != nil || len(g.BatchTargets) != 1 || len(g.Items) < 2 {
		return false
	}
	sample := ""
	for _, t := range g.Items {
		if t.ArtifactID != "" {
			if t.ID != g.BatchTargets[0] || t.Editing {
				return false
			}
			sample = t.ArtifactID
		} else if t.ExecutionID != "" {
			return false
		}
	}
	return sample != "" && sample != g.AcceptedSample
}

func (g designGoal) canReviewPlan() bool {
	return g.canReviewPlanForRevision(g.batchToken())
}

func (g designGoal) canReviewPlanForRevision(revision string) bool {
	if g.Intent.Action != "generate" || g.Document != "" || g.Spatial != nil || revision == "" {
		return false
	}
	for _, t := range g.Items {
		if t.Editing || t.ArtifactID == "" && t.ExecutionID != "" {
			return false
		}
	}
	return true
}

func (g designGoal) reviewForm(s *model.AgentTaskState) (PlanReview, error) {
	var f PlanReview
	if !g.canReviewPlan() {
		return f, model.ErrAgentRunConflict
	}
	if len(s.Style) > 0 && json.Unmarshal(s.Style, &f.Style) != nil {
		return f, model.ErrAgentTaskInvalid
	}
	f.Token, f.Unit, f.CanAdd = g.batchToken(), g.Quote.Unit, g.Intent.Workflow != "floorplan_color"
	f.Uncertain = g.Review
	var sourcePlan struct {
		Sources []readDocumentSource `json:"sources"`
	}
	if len(s.Plan) > 0 && json.Unmarshal(s.Plan, &sourcePlan) != nil {
		return f, model.ErrAgentTaskInvalid
	}
	sizes := map[string]readDocumentSourcePage{}
	for _, source := range sourcePlan.Sources {
		for _, page := range source.Pages {
			sizes[page.Reference.ObjectKey] = page
		}
	}
	indices := map[string]int{}
	delivered := 0
	for _, t := range g.Items {
		item, ok := designQueryItem(&g, t)
		if !ok || g.PageAssets[t.pageKey()].ObjectKey == "" {
			return f, model.ErrAgentRunConflict
		}
		key := t.pageKey()
		i, ok := indices[key]
		if !ok {
			i = len(f.Floors)
			indices[key] = i
			size := sizes[g.PageAssets[key].ObjectKey]
			f.Floors = append(f.Floors, PlanFloor{ID: key, Name: item.Floor, Page: t.Page, Rooms: []PlanRoom{}, Width: size.Width, Height: size.Height})
		}
		floor := &f.Floors[i]
		if floor.Name != item.Floor {
			return f, model.ErrAgentRunConflict
		}
		done := t.ArtifactID != ""
		if t.ViewCount > 0 {
			floor.Locked = true
		}
		if done {
			floor.Locked = true
			delivered++
			f.Sample = t.ArtifactID
		}
		if t.Room > 0 {
			floor.Rooms = append(floor.Rooms, PlanRoom{ID: t.ID, Name: item.Room, Box: validProposalRoomBox(t.RoomBox), Locked: done || t.ViewCount > 0})
		}
	}
	f.StyleLocked = delivered > 0
	if delivered != 1 {
		f.Sample = ""
	}
	if f.Sample == g.AcceptedSample {
		f.AcceptSample = f.Sample
	}
	return f, nil
}

func reviewedRoomHash(t DesignTarget, ref model.AgentInternalObject) string {
	raw, _ := json.Marshal([]any{t.Source, t.Page, ref.SHA256, t.baseLabel(), t.RoomBox})
	return fmt.Sprintf("%x", sha256.Sum256(raw))[:32]
}

// Older receipts do not store raster dimensions. Even at the longest
// possible edge a subpixel selection can never support a local review.
func usablePlanBox(floor PlanFloor, b *analyzePlanBox) bool {
	w, h := floor.Width, floor.Height
	if w <= 0 || h <= 0 {
		w, h = thumbnailLongEdge, thumbnailLongEdge // Legacy source without dimensions.
	}
	return validProposalRoomBox(b) != nil && b.Width*float64(w) >= 1200 && b.Height*float64(h) >= 1200
}

func validPlanLabel(s string) bool {
	return s != "" && len(s) <= 128 && strings.TrimSpace(s) == s && !strings.Contains(s, "·") && strings.IndexFunc(s, unicode.IsControl) < 0
}

// Only editable values are read from the form. Rebuild all source, geometry
// and billing bindings from the task, retaining every completed target.
func (g designGoal) applyPlanReview(s *model.AgentTaskState, f PlanReview) error {
	before, err := g.reviewForm(s)
	if err != nil || before.Token != f.Token || before.Sample != f.AcceptSample || len(before.Uncertain) > 0 && !f.ReviewedUncertain {
		return model.ErrAgentRunConflict
	}
	if len(before.Floors) != len(f.Floors) {
		return model.ErrAgentRunInvalid
	}
	style := before.Style
	styleChanged := style.Name != f.Style.Name || style.Description != f.Style.Description || style.FurnitureLanguage != f.Style.FurnitureLanguage || style.Lighting != f.Style.Lighting
	if styleChanged {
		if before.StyleLocked {
			return model.ErrAgentRunConflict
		}
		if !validPlanLabel(f.Style.Name) || len(f.Style.Description) > 4096 || len(f.Style.Lighting) > 1024 || len(f.Style.FurnitureLanguage) > 1024 {
			return model.ErrAgentRunInvalid
		}
		style.Name, style.Description, style.FurnitureLanguage, style.Lighting = f.Style.Name, f.Style.Description, f.Style.FurnitureLanguage, f.Style.Lighting
		if style.Materials == nil {
			style.Materials = []json.RawMessage{}
		}
		if style.Palette == nil {
			style.Palette = []json.RawMessage{}
		}
		raw, err := json.Marshal(style)
		if err != nil || !decodeDesignOutput(raw, createStyleSchema, &style) {
			return model.ErrAgentRunInvalid
		}
		s.Style = raw
		// A user-edited card already exists. Resuming must not require a
		// second call to create_style or regenerate the confirmed choices.
		g.Intent.Style, g.Intent.ReuseStyle = style.Name, true
	}
	known := map[string]DesignTarget{}
	high := g.LastRoomNumber
	for _, t := range g.Items {
		known[t.ID] = t
		high = max(high, t.Room)
	}
	for _, r := range g.Review {
		var d, p, n int
		if _, err := fmt.Sscanf(r.ID, "D%dP%dR%d", &d, &p, &n); err == nil {
			high = max(high, n)
		}
	}
	var plans, rooms []DesignTarget
	floorNames, used := map[string]bool{}, map[string]bool{}
	changed := styleChanged
	sameOrder := true
	for i, floor := range f.Floors {
		prior := before.Floors[i]
		if floor.ID != prior.ID || floor.Page != prior.Page || !validPlanLabel(floor.Name) || prior.Locked && floor.Name != prior.Name || floorNames[floor.Name] || len(prior.Rooms) > 0 && len(floor.Rooms) == 0 {
			return model.ErrAgentRunInvalid
		}
		floorNames[floor.Name] = true
		base, hasPlan := known[prior.ID]
		if hasPlan {
			if floor.Name != prior.Name {
				base.Label = floor.Name + "彩平"
				base.Revision++
				changed = true
			}
			plans = append(plans, base)
		} else if len(prior.Rooms) > 0 {
			base = known[prior.Rooms[0].ID]
		}
		if len(floor.Rooms) != len(prior.Rooms) {
			sameOrder = false
		}
		for j, room := range floor.Rooms {
			if j >= len(prior.Rooms) || room.ID != prior.Rooms[j].ID {
				sameOrder = false
			}
			if !validPlanLabel(room.Name) || !usablePlanBox(prior, room.Box) {
				return model.ErrAgentRunInvalid
			}
			t, ok := known[room.ID]
			if room.ID == "" {
				if !before.CanAdd || high >= 999 {
					return model.ErrAgentRunInvalid
				}
				high++
				t = DesignTarget{ID: fmt.Sprintf("%sR%d", prior.ID, high), Room: high, Kind: "room_render", Source: base.Source, Page: base.Page}
			} else if !ok || t.Room == 0 || t.pageKey() != prior.ID || used[t.ID] {
				return model.ErrAgentRunInvalid
			}
			used[t.ID] = true
			label := floor.Name + "·" + room.Name
			if label != t.Label || t.RoomBox == nil || *t.RoomBox != *room.Box {
				if t.ArtifactID != "" || t.ViewCount > 0 {
					return model.ErrAgentRunConflict
				}
				t.Label, t.RoomBox = label, room.Box
				t.Revision++
				t.InputHash = reviewedRoomHash(t, g.PageAssets[prior.ID])
				changed = true
			}
			rooms = append(rooms, t)
		}
	}
	for _, t := range g.Items {
		if t.Room > 0 && !used[t.ID] {
			if t.ArtifactID != "" || t.ViewCount > 0 {
				return model.ErrAgentRunConflict
			}
			changed = true
		}
	}
	// Accepting one sample does not change the frozen cameras or authorize
	// its siblings. Only a real plan edit should invalidate their version.
	if g.RoomWorkflowRequired && before.Sample != "" && g.samplePending() && !changed && sameOrder && len(before.Uncertain) == 0 {
		g.AcceptedSample = f.AcceptSample
		g.PlanEditedRun = g.LastRun
		g.Quote.ApprovedRun, g.Quote.IssuedRun = 0, g.LastRun
		g.FullBatch = nil
		g.BatchRun, g.BatchTargets, g.Attempts, g.OrderedBatch = 0, nil, 0, false
		return g.store(s)
	}
	if changed {
		s.Document = nil
	} // Published document versions live separately.
	g.Items = append(plans, rooms...)
	g.Review, g.Selection, g.Included = nil, nil, nil
	g.LastRoomNumber = high
	g.PlanRevision++
	g.PlanEditedRun = g.LastRun
	g.AcceptedSample = f.AcceptSample
	if !g.validViews() || g.capacityNote(g.Items) != "" || len(g.Items) > model.MaxAgentQueryDesignItems {
		return model.ErrAgentRunInvalid
	}
	g.StyleHash = fmt.Sprintf("%x", sha256.Sum256(s.Style))[:16]
	g.refreshQuote(g.Quote.Unit, g.StyleHash, g.LastRun)
	for i, t := range g.Items {
		// A newly added room has no view key yet. Invalidate the whole
		// offer before even a floor-only first batch can be authorized.
		if t.ArtifactID == "" && (t.ViewKey != "" || g.RoomWorkflowRequired && t.Kind == "room_render") {
			g.Items[i].Question = ""
			g.Note = "房间结构资料需要按新版本重新核对。请在核对完成后回复「继续」获取新报价。"
		}
	}
	if g.Note != "" {
		g.Quote = designQuote{}
		g.BatchRun, g.Attempts, g.BatchTargets, g.OrderedBatch = 0, 0, nil, false
		g.FullBatch = nil
		return g.store(s)
	}
	if !g.imagesReady() && g.batchToken() == "" || g.Quote.ApprovedRun != 0 {
		return model.ErrAgentRunConflict
	}
	return g.store(s)
}

type PlanReviewService struct {
	Repo   *model.AgentQueryModel
	Assets InternalAssetStore
}

func (s PlanReviewService) withPlan(ctx context.Context, owner int64, task string, write bool, fn func(model.AgentQueryRun, designGoal, *model.AgentTaskState) error) error {
	return s.Repo.WithReviewPlan(ctx, owner, task, write, func(run model.AgentQueryRun, state *model.AgentTaskState) error {
		g, err := loadDesignGoal(state)
		if err != nil || g.LastRun != run.ID || !g.canReviewPlan() {
			return model.ErrAgentRunConflict
		}
		return fn(run, g, state)
	})
}
func (s PlanReviewService) Read(ctx context.Context, owner int64, task string) (PlanReview, error) {
	var f PlanReview
	err := s.withPlan(ctx, owner, task, false, func(_ model.AgentQueryRun, g designGoal, state *model.AgentTaskState) error {
		var err error
		f, err = g.reviewForm(state)
		return err
	})
	return f, err
}
func (s PlanReviewService) Save(ctx context.Context, owner int64, task string, f PlanReview) error {
	return s.withPlan(ctx, owner, task, true, func(_ model.AgentQueryRun, g designGoal, state *model.AgentTaskState) error {
		return g.applyPlanReview(state, f)
	})
}
func (s PlanReviewService) Preview(ctx context.Context, owner int64, task, key string) ([]byte, string, error) {
	var ref model.AgentInternalObject
	var run model.AgentQueryRun
	var source string
	err := s.withPlan(ctx, owner, task, false, func(r model.AgentQueryRun, g designGoal, _ *model.AgentTaskState) error {
		for _, t := range g.Items {
			if t.pageKey() == key && t.matchesSource(g.Sources) {
				run, source, ref = r, t.Source, g.PageAssets[key]
				return model.ValidateAgentInternalObject(ref, owner, r.ConversationID)
			}
		}
		return model.ErrAgentRunNotFound
	})
	if err != nil {
		return nil, "", err
	}
	if err = s.Repo.ReviewSourceAvailable(ctx, run, source); err != nil {
		return nil, "", err
	}
	if s.Assets == nil {
		return nil, "", ErrUnavailable
	}
	raw, err := s.Assets.GetOwned(ctx, owner, run.ConversationID, ref)
	if err != nil {
		return nil, "", err
	}
	return thumbnailAtEdge(raw, ref.MIMEType, 1280)
}
