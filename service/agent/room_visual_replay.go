package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"unicode/utf8"
)

// RoomVisualResult is a local diagnostic, never an approval to spend or
// publish. An image can be spatially plausible under a different camera.
type RoomVisualResult struct {
	ID          string           `json:"id"`
	Mode        string           `json:"mode"`
	Grade       string           `json:"grade"`
	MatchesPlan bool             `json:"matches_plan"`
	Acceptance  *RoomAcceptance  `json:"acceptance,omitempty"`
	Joint       *roomJointResult `json:"joint,omitempty"`
	Frames      []SpatialReview  `json:"frames"`
}

type replayImage struct {
	ID     string          `json:"id"`
	SHA    string          `json:"image_sha256"`
	Answer json.RawMessage `json:"answer"`
}

func (gate *RoomPreflightGate) reviewKey(r RoomPreflightReport) string {
	data, _ := json.Marshal([]any{"room-visual-v1", gate.userID, gate.conversationID, gate.designVersion, gate.sources, r.PlanRevision, gate.viewKey(r)})
	return bookHash(data)
}

// ReviewRoomVisuals reuses the production scorer on trusted observations.
// The host verifies original bytes and independent readers. Bind observations
// to a page, plan, frame and image, including when testing one old image
// against several candidate cameras. Such a repeat never covers two frames.
func ReviewRoomVisuals(ctx context.Context, input []byte) ([]RoomVisualResult, error) {
	var req struct {
		Delivery json.RawMessage `json:"delivery"`
		Frames   []replayImage   `json:"frames"`
	}
	if ctx == nil || len(input) > 1<<20 || !utf8.Valid(input) || !json.Valid(input) {
		return nil, ErrToolResultInvalid
	}
	nodes := 0
	raw, err := responsesJSONValue(json.NewDecoder(bytes.NewReader(input)), 0, &nodes)
	if err != nil || json.Unmarshal(input, &req) != nil || req.Frames == nil || len(req.Frames) > 384 {
		return nil, ErrToolResultInvalid
	}
	encoded, err := json.Marshal(req)
	var canonical any
	if err != nil || json.Unmarshal(encoded, &canonical) != nil || !reflect.DeepEqual(raw, canonical) {
		return nil, ErrToolResultInvalid
	}
	gate, err := loadDelivery(ctx, req.Delivery)
	if err != nil {
		return nil, err
	}
	if gate.scene == nil && len(req.Frames) == 0 {
		return nil, ErrToolResultInvalid
	}
	images := map[string]replayImage{}
	owners := map[string]string{}
	for _, f := range req.Frames {
		if _, ok := images[f.ID]; ok || !evidenceDigest(f.SHA) {
			return nil, ErrToolResultInvalid
		}
		images[f.ID] = f
	}
	var items []DesignTarget
	var out []RoomVisualResult
	for _, id := range slices.Sorted(maps.Keys(gate.reports)) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r := gate.reports[id]
		var doc, page, number int
		if _, err := fmt.Sscanf(id, "D%dP%dR%d", &doc, &page, &number); err != nil || doc < 1 || doc > len(gate.sources) {
			return nil, ErrToolResultInvalid
		}
		row := RoomVisualResult{ID: id, Mode: r.Control.Mode, Grade: "A", MatchesPlan: oneOf(r.Control.Mode, "joint", "single"), Frames: []SpatialReview{}}
		if len(r.Control.Views) == 0 {
			row.Grade = "C"
			row.MatchesPlan = false
		}
		q, asked := gate.clarification(id)
		// No image exists for an unquoted room. Legacy visual replays may
		// still include historic observations of unapproved proposals.
		if gate.scene != nil && asked {
			row.Grade, row.MatchesPlan = "C", false
			out = append(out, row)
			continue
		}
		for i, view := range r.Control.Views {
			t := DesignTarget{ID: r.targetID(i), Source: gate.sources[doc-1], Label: id, Kind: "room_render", Room: number, Page: page, ViewKey: gate.viewKey(r), Structure: view.snapshot(), RoomBox: &r.Box}
			t.Question = q.Question
			if row.Mode == "joint" {
				t.ViewCount, t.ViewIndex = len(r.Control.Views), i+1
				t.Label += t.viewLabel()
			}
			f, ok := images[t.ID]
			if !ok {
				return nil, ErrToolResultInvalid
			}
			if owner := owners[f.SHA]; owner != "" && owner != id {
				return nil, ErrToolResultInvalid
			}
			owners[f.SHA] = id
			delete(images, t.ID)
			t.ArtifactID = "art_" + f.SHA[:32]
			frame := bookHash([]byte(gate.reviewKey(r) + "/" + t.ID + "/" + f.SHA))[:16]
			review := SpatialReview{TargetID: t.ID, ArtifactID: t.ArtifactID, Verdict: SpatialReviewNeeded, Issue: "uncertain"}
			if !review.assessBoundStructure(f.Answer, t, false, frame) {
				return nil, ErrToolResultInvalid
			}
			review.bindRoomImage(t, f.SHA)
			t.Inspection = &review
			items = append(items, t)
			row.Frames = append(row.Frames, review)
			if review.Visual == nil {
				row.Grade = max(row.Grade, "C")
				row.MatchesPlan = false
				continue
			}
			row.Grade = max(row.Grade, review.Visual.Grade)
			row.MatchesPlan = row.MatchesPlan && strongSpatialPass(&review, t.ID, t.ArtifactID)
		}
		out = append(out, row)
	}
	if len(images) != 0 {
		return nil, ErrToolResultInvalid
	}
	joint := jointRoomReviews(items)
	acceptance := roomAcceptances(items)
	for i, row := range out {
		a, ok := acceptance[row.ID]
		if !ok || !oneOf(row.Mode, "joint", "single") {
			q, _ := gate.clarification(row.ID)
			status := "review"
			if q.Kind == "conflict" {
				status = "conflict"
			}
			a.flag(status, "房间构造资料或镜头方案尚待核对")
		}
		out[i].Acceptance = &a
		out[i].MatchesPlan = row.MatchesPlan && a.Status == "pass"
		if result, ok := joint[row.ID]; ok {
			out[i].Joint = &result
			if result.blocked() {
				out[i].MatchesPlan = false
				out[i].Grade = max(row.Grade, "C")
				if result.Status == "conflict" {
					out[i].Grade = "D"
				}
			}
		}
	}
	return out, nil
}
