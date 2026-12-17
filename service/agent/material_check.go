package agent

import (
	"context"
	"crypto/sha256"
	"fmt"
	"regexp"
	"strings"
	"time"

	"service/model"
)

// The checker cannot create a run, sign a download, write an object or bill.
// Labels stay on the device. This only checks the selected picture files,
// not the architectural content or whether a real project is complete.
type materialRepository interface {
	OwnedMaterialImages(context.Context, int64, string, []string, map[string]string) (map[string]model.AgentMaterialImage, error)
}
type materialReader interface {
	Get(context.Context, string, int64) ([]byte, error)
}
type MaterialChecker struct {
	preview          *materialPreview
	repo             materialRepository
	uploads, results materialReader
}

func NewMaterialChecker(repo materialRepository, uploads, results materialReader) *MaterialChecker {
	return &MaterialChecker{repo: repo, uploads: uploads, results: results}
}

type MaterialSlotResult struct {
	SlotID string `json:"slot_id"`
	Status string `json:"status"`
}
type MaterialCheckResult struct {
	PreviewTicket string               `json:"preview_ticket,omitempty"`
	Complete      bool                 `json:"complete"`
	Slots         []MaterialSlotResult `json:"slots"`
}
type materialSlot struct{ id, ref, kind string }

var materialSlotID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)

// Use the existing bounded, duplicate-key rejecting JSON reader. Do not
// accept paths, URLs, account numbers, or a client-supplied ready flag.
func materialSlots(body []byte) ([]materialSlot, error) {
	input, err := responsesJSONObject(body, 16<<10)
	rows, ok := input["slots"].([]any)
	if err != nil || !ok || len(input) != 1 || len(rows) == 0 || len(rows) > model.MaxMaterialSlots {
		return nil, model.ErrAgentRunInvalid
	}
	seen := map[string]bool{}
	slots := make([]materialSlot, 0, len(rows))
	for _, v := range rows {
		row, _ := v.(map[string]any)
		id, _ := row["slot_id"].(string)
		kind, _ := row["type"].(string)
		if !materialSlotID.MatchString(id) || seen[id] || (kind != "floor_plan" && kind != "room") {
			return nil, model.ErrAgentRunInvalid
		}
		seen[id] = true
		slot := materialSlot{id: id, kind: kind}
		for key, val := range row {
			if key == "slot_id" || key == "type" {
				continue
			}
			ref, _ := val.(string)
			if slot.ref != "" || !(key == "attachment_id" && runAttachmentID.MatchString(ref) || key == "artifact_id" && runArtifactID.MatchString(ref)) {
				return nil, model.ErrAgentRunInvalid
			}
			slot.ref = ref
		}
		slots = append(slots, slot)
	}
	return slots, nil
}

func (s *MaterialChecker) Check(ctx context.Context, userID int64, conversation string, body []byte) (MaterialCheckResult, error) {
	if userID < 1 || !runConversationID.MatchString(conversation) {
		return MaterialCheckResult{}, model.ErrAgentRunInvalid
	}
	slots, err := materialSlots(body)
	if err != nil {
		return MaterialCheckResult{}, err
	}
	if s == nil || s.repo == nil || s.uploads == nil || s.results == nil {
		return MaterialCheckResult{}, ErrQueryUnavailable
	}
	counts := map[string]int{}
	for _, slot := range slots {
		counts[slot.ref]++
	}
	ids := make([]string, 0, len(slots))
	for _, slot := range slots {
		if slot.ref != "" && counts[slot.ref] == 1 {
			ids = append(ids, slot.ref)
		}
	}
	sources, err := s.repo.OwnedMaterialImages(ctx, userID, conversation, ids, nil)
	if err != nil {
		return MaterialCheckResult{}, queryFailure(err)
	}

	// Bound each decode using the existing upload limits. Reserve the whole
	// read budget before the first GET; never download in parallel or retry.
	var total int64
	hashes := map[string]int{}
	for _, id := range ids {
		obj, ok := sources[id]
		if !ok || obj.Size <= 0 || obj.Size > attachmentImageLimit {
			continue
		}
		total += obj.Size
		hashes[obj.SHA256]++
	}
	result := MaterialCheckResult{Complete: true, Slots: make([]MaterialSlotResult, 0, len(slots))}
	for _, slot := range slots {
		if ctx.Err() != nil {
			return MaterialCheckResult{}, ErrQueryUnavailable
		}
		obj, ok := sources[slot.ref]
		status := "unverified"
		switch {
		case slot.ref == "":
			status = "missing"
		case counts[slot.ref] > 1:
			status = "duplicate"
		case !ok || obj.Size <= 0:
		case obj.Size > attachmentImageLimit || total > 32<<20:
			status = "over_limit"
		case hashes[obj.SHA256] > 1:
			status = "duplicate"
		case s.readImage(ctx, userID, slot.ref, obj.AgentStoredObject) != nil:
			status = "ready"
		}
		result.Slots = append(result.Slots, MaterialSlotResult{SlotID: slot.id, Status: status})
		result.Complete = result.Complete && status == "ready"
	}
	if ctx.Err() != nil {
		return MaterialCheckResult{}, ErrQueryUnavailable
	}
	if result.Complete && s.preview != nil {
		result.PreviewTicket = s.preview.ticket(userID, conversation, slots, sources, time.Now().Unix()+previewValidity)
	}
	return result, nil
}

func (s *MaterialChecker) readImage(ctx context.Context, userID int64, ref string, o model.AgentStoredObject) []byte {
	reader := s.uploads
	if runAttachmentID.MatchString(ref) {
		if !ownedAttachmentKey(o.ObjectKey, userID, ref) {
			return nil
		}
	} else {
		reader = s.results
		// The model already verifies the exact child against the original task.
		parts := strings.Split(o.ObjectKey, "/")
		if len(parts) < 5 || model.ValidateAgentStoredObject(o, userID, parts[len(parts)-3], "raw") != nil {
			return nil
		}
	}
	b, err := reader.Get(ctx, o.ObjectKey, o.Size)
	if err != nil || ctx.Err() != nil || int64(len(b)) != o.Size || fmt.Sprintf("%x", sha256.Sum256(b)) != o.SHA256 {
		return nil
	}
	meta, err := validateAttachment(o.ObjectKey, b)
	if err != nil || meta.kind != "image" || meta.mime != o.MIMEType {
		return nil
	}
	return b
}
