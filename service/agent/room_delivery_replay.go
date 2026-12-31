package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"service/model"
	"slices"
	"unicode/utf8"
)

// RoomDeliveryPlan is a read-only projection. It contains no approval,
// rates or task credentials. The runtime repeats all ownership checks.
type RoomDeliveryPlan struct {
	ReviewKey string              `json:"review_key"`
	Room      RoomPreflightReport `json:"room"`
	Targets   []string            `json:"targets"`
	Question  *RoomClarification  `json:"question,omitempty"`
}

type roomDeliveryRequest struct {
	Scene          *roomSceneEvidence `json:"scene,omitempty"`
	UserID         int64              `json:"user_id"`
	ConversationID int64              `json:"conversation_id"`
	DesignVersion  int64              `json:"design_version"`
	Sources        []string           `json:"sources"`
	Payload        json.RawMessage    `json:"payload"`
	Evidence       []RoomEvidence     `json:"evidence,omitempty"`
}

// ReviewRoomDelivery replays the original batch and ordered supplemental
// observations in memory. Reject the entire request on a stale answer.
func ReviewRoomDelivery(ctx context.Context, input []byte) ([]RoomDeliveryPlan, error) {
	gate, err := loadDelivery(ctx, input)
	if err != nil {
		return nil, err
	}
	return gate.deliveryPlans(), nil
}
func (gate *RoomPreflightGate) deliveryPlans() []RoomDeliveryPlan {
	var result []RoomDeliveryPlan
	for _, id := range slices.Sorted(maps.Keys(gate.reports)) {
		r := gate.reports[id]

		row := RoomDeliveryPlan{ReviewKey: gate.reviewKey(r), Room: r, Targets: []string{}}
		if q, ok := gate.clarification(id); ok {
			row.Question = &q
		} else {
			for i := range r.Control.Views {
				row.Targets = append(row.Targets, r.targetID(i))
			}
		}
		result = append(result, row)
	}
	return result
}

func loadDelivery(ctx context.Context, input []byte) (*RoomPreflightGate, error) {
	if ctx == nil || len(input) > 1<<20 || !utf8.Valid(input) || !json.Valid(input) {
		return nil, ErrToolResultInvalid
	}
	var req roomDeliveryRequest
	nodes := 0
	raw, err := responsesJSONValue(json.NewDecoder(bytes.NewReader(input)), 0, &nodes)
	if err != nil || json.Unmarshal(input, &req) != nil {
		return nil, ErrToolResultInvalid
	}
	b, err := json.Marshal(req)
	var canonical any
	if err != nil || json.Unmarshal(b, &canonical) != nil || !reflect.DeepEqual(raw, canonical) {
		return nil, ErrToolResultInvalid
	}
	gate, err := NewRoomPreflightGate(ctx, req.UserID, req.ConversationID, req.DesignVersion, req.Sources, req.Payload)
	if err != nil {
		return nil, err
	}
	if len(req.Evidence) > 2*len(gate.reports) {
		return nil, ErrToolResultInvalid
	}
	for _, e := range req.Evidence {
		gate, err = gate.WithEvidence(ctx, e)
		if err != nil {
			return nil, err
		}
	}

	for _, r := range gate.reports {
		if r.Control == nil {
			return nil, ErrToolResultInvalid
		}
	}
	if req.Scene != nil {
		if err := gate.bindScene(*req.Scene); err != nil {
			return nil, err
		}
	}
	return gate, nil
}

// The directory is operator-owned. Load once per claim, never from chat,
// attachment names or model arguments. The shared processor stays immutable.
// A malformed file blocks new room claims but cannot prevent reconciliation.
func (p *RunProcessor) withDelivery(ctx context.Context, run model.AgentRun) *RunProcessor {
	if p.RoomDeliveryDir == "" || p.RoomPreflight != nil {
		return p
	}
	scoped := *p
	scoped.RoomPreflight = &RoomPreflightGate{userID: run.UserID, conversationID: run.ConversationID}
	if !filepath.IsAbs(p.RoomDeliveryDir) {
		return &scoped
	}
	path := filepath.Join(p.RoomDeliveryDir, fmt.Sprintf("%d-%d.json", run.UserID, run.ConversationID))
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		if dir, e := os.Stat(p.RoomDeliveryDir); e == nil && dir.IsDir() {
			return p
		}
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return &scoped
	}
	f, err := os.Open(path)
	if err != nil {
		return &scoped
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil {
		return &scoped
	}
	ctx, cancel := context.WithTimeout(ctx, runTaskStateTimeout)
	defer cancel()
	gate, err := loadDelivery(ctx, b)
	if err == nil && gate.userID == run.UserID && gate.conversationID == run.ConversationID {
		gate.fromFile = true
		scoped.RoomPreflight = gate
	}
	return &scoped
}
