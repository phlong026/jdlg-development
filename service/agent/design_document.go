package agent

import (
	"encoding/json"
	"fmt"
	"strings"

	"service/model"
)

func designSections(state *model.AgentTaskState, g *designGoal) ([]savedSection, []string, error) {
	return selectDesignSections(state, g, false)
}

func selectDesignSections(state *model.AgentTaskState, g *designGoal, original bool) ([]savedSection, []string, error) {
	if floorComparison(g.Intent) {
		return []savedSection{}, nil, nil
	}
	var doc struct {
		Sections []savedSection `json:"sections"`
	}
	if len(state.Document) > 0 {
		if err := json.Unmarshal(state.Document, &doc); err != nil {
			return nil, nil, err
		}
	}
	// A managed booklet has a fixed contract. Historical free-form sections and
	// repeated saves must not consume the renderer's 40-section budget.
	kinds := map[string]bool{}
	rooms := map[string]bool{}
	required := map[string]bool{"design_note": true, "concept": true, "material_table": true}
	selected := make([]savedSection, 0, len(doc.Sections))
	for _, s := range doc.Sections {
		if !original {
			s.Content = bookletProse(s.Kind, s.Content)
		}
		if strings.TrimSpace(s.Content) == "" {
			continue
		}
		if required[s.Kind] {
			if kinds[s.Kind] {
				continue
			}
			kinds[s.Kind] = true
			selected = append(selected, s)
			continue
		}
		if s.Kind == "room_note" {
			valid := false
			for _, t := range g.Items {
				if t.Kind == "room_render" && (s.TargetID == t.ID || s.TargetID == "" && s.Title == t.Label) {
					if rooms[t.ID] {
						valid = false
						break
					}
					rooms[t.ID] = true
					valid = true
					break
				}
			}
			if valid {
				selected = append(selected, s)
			}
		}
	}
	var missing []string
	for _, k := range []struct{ kind, label string }{{"design_note", "设计说明"}, {"concept", "设计理念"}, {"material_table", "材料表"}} {
		if !kinds[k.kind] {
			missing = append(missing, k.label)
		}
	}
	for _, item := range g.Items {
		if item.Kind == "room_render" && !rooms[item.ID] {
			missing = append(missing, item.ID+" "+item.Label+"说明")
		}
	}
	if len(selected) > 40 {
		return nil, nil, fmt.Errorf("%w: too many required booklet sections", ErrToolResultInvalid)
	}
	return selected, missing, nil
}

// An edited room and its finishes need updated text before republishing.
func invalidateEditedSections(state *model.AgentTaskState, t *DesignTarget) error {
	if len(state.Document) == 0 {
		return nil
	}
	var doc struct {
		Sections []savedSection `json:"sections"`
	}
	if err := json.Unmarshal(state.Document, &doc); err != nil {
		return err
	}
	kept := doc.Sections[:0]
	for _, s := range doc.Sections {
		if s.Kind == "material_table" || s.Kind == "room_note" && (s.TargetID == t.ID || s.TargetID == "" && s.Title == t.Label) {
			continue
		}
		kept = append(kept, s)
	}
	doc.Sections = kept
	raw, err := json.Marshal(doc)
	if err == nil {
		state.Document = raw
	}
	return err
}

// A managed booklet is assembled exclusively from the current deliverable
// versions. Previously published PDFs and their image objects remain immutable.
func filterDesignDocumentState(state *model.AgentTaskState) (*model.AgentTaskState, error) {
	return selectDesignDocumentState(state, false)
}

func selectDesignDocumentState(state *model.AgentTaskState, original bool) (*model.AgentTaskState, error) {
	g, err := loadDesignGoal(state)
	if err != nil || g.Version == 0 {
		return state, err
	}
	comparison := floorComparison(g.Intent)
	if !g.validViews() || len(g.Items) == 0 || g.Note != "" || g.SelectionPending || comparison && len(g.Items) > maxComparisonFloors {
		return nil, ErrToolResultInvalid
	}
	// Old unmanaged snapshots lack source ordinals. New floor comparisons
	// always require them, as do current managed booklets with sealed sources.
	checkSource := comparison || len(g.Sources) > 0
	targets, artifacts := map[string]bool{}, map[string]bool{}
	images := make([]documentPlanImage, 0, len(g.Items))
	for _, item := range g.Items {
		if checkSource && !item.matchesSource(g.Sources) || comparison && item.Kind != "color_plan" {
			return nil, ErrToolResultInvalid
		}
		if item.Question != "" || item.ID == "" || targets[item.ID] || artifacts[item.ArtifactID] || !runArtifactID.MatchString(item.ArtifactID) {
			return nil, fmt.Errorf("%w: %s", ErrToolResultInvalid, item.ID)
		}
		targets[item.ID], artifacts[item.ArtifactID] = true, true
		images = append(images, documentPlanImage{ArtifactID: item.ArtifactID, Purpose: item.Kind, StepName: item.Label,
			TargetID: item.ID, PageKey: item.pageKey(), Source: item.Source, Page: item.Page, RoomBox: validProposalRoomBox(item.RoomBox)})
	}
	if len(g.Selection) > 0 {
		// A user's selection contains room IDs, not the individual view IDs.
		targets = map[string]bool{}
		for _, t := range g.Items {
			targets[t.roomID()] = true
		}
		if len(g.Selection) != len(targets) {
			return nil, ErrToolResultInvalid
		}
		for _, id := range g.Selection {
			if !targets[id] {
				return nil, ErrToolResultInvalid
			}
			delete(targets, id)
		}
	}
	sections, missing, err := selectDesignSections(state, &g, original)
	if err != nil {
		return nil, err
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: %s", ErrToolResultInvalid, missing[0])
	}
	// An already generated color plan is the floor's page in the booklet.
	result := *state
	result.Plan, err = json.Marshal(map[string]any{"images": images})
	if err != nil {
		return nil, err
	}
	result.Document, err = json.Marshal(map[string]any{"sections": sections})
	return &result, err
}
