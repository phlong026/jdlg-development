package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"service/model"
)

// responsesMaxToolImages bounds the images one tool call may hand to the model:
// one message holds at most 16 content parts, one of which is the caption.
const responsesMaxToolImages = 15

// internalImageReserve is what a request charges, outside its items, against
// the raw input budget the stored images share: instructions and the closing
// note.
const internalImageReserve = 64 << 10

const (
	toolImagesCaption        = " 返回了 "
	imageOmittedBudget       = "（图片已省略：本次请求的图片数量或大小已达上限）"
	imageOmittedUnreadable   = "（图片读取失败，已省略）"
	internalImageReadTimeout = 35 * time.Second
)

type internalImagePart struct {
	Type     string                     `json:"type"`
	Text     string                     `json:"text,omitempty"`
	Ref      *model.AgentInternalObject `json:"image_ref,omitempty"`
	ImageURL string                     `json:"image_url,omitempty"`
}

type internalImageItem struct {
	Type    string              `json:"type"`
	Role    string              `json:"role"`
	Content []internalImagePart `json:"content"`
}

// toolImageMessage records the images a tool returned as references. The bytes
// stay in the internal store and are expanded only when a request is sent.
func toolImageMessage(tool string, images []model.AgentInternalObject, userID, conversationID int64) (json.RawMessage, error) {
	if len(images) == 0 || len(images) > responsesMaxToolImages {
		return nil, ErrToolResultInvalid
	}
	item := internalImageItem{Type: "message", Role: "user", Content: []internalImagePart{{Type: "input_text",
		Text: tool + toolImagesCaption + strconv.Itoa(len(images)) + " 张图片："}}}
	for _, image := range images {
		// A tool may only show what it stored for its own conversation.
		if model.ValidateAgentInternalObject(image, userID, conversationID) != nil {
			return nil, ErrToolResultInvalid
		}
		ref := image
		item.Content = append(item.Content, internalImagePart{Type: "input_image", Ref: &ref})
	}
	return json.Marshal(item)
}

// decodeImageMessage reports whether raw is a message built by toolImageMessage.
func decodeImageMessage(raw json.RawMessage) (internalImageItem, bool) {
	var item internalImageItem
	if json.Unmarshal(raw, &item) != nil || item.Type != "message" || item.Role != "user" {
		return item, false
	}
	for _, part := range item.Content {
		if part.Type == "input_image" && part.Ref != nil {
			return item, true
		}
	}
	return item, false
}

// internalImageBytesLeft is how many image bytes a request may still carry
// once rest is charged for everything else in it.
func internalImageBytesLeft(rest int) int {
	return max(0, min(ResponsesMaxInternalBytes, ResponsesMaxRawInputBytes-rest-internalImageReserve))
}

// expandReplay turns every stored image reference into a data URL within the
// per-request image budget. It returns the input to send and the number of
// images in it. Images beyond the budget, and ones that no longer exist, are
// replaced by a note so the model knows they were there.
func (x *runProcessorExecution) expandReplay() ([]json.RawMessage, int, error) {
	replay := x.state.Replay
	referenced := false
	for _, raw := range replay {
		if referenced = referenced || bytes.Contains(raw, []byte(`"image_ref"`)); referenced {
			break
		}
	}
	if !referenced {
		return replay, 0, nil
	}
	// Everything else shares the raw input budget with the images; its encoded
	// size is an upper bound of what it is charged.
	rest := internalImageReserve
	for _, raw := range x.prepared {
		rest += len(raw)
	}
	for _, raw := range replay {
		rest += len(raw)
	}
	left := internalImageBytesLeft(rest)
	expanded := make([]json.RawMessage, 0, len(replay))
	count := 0
	for _, raw := range replay {
		if !bytes.Contains(raw, []byte(`"image_ref"`)) {
			expanded = append(expanded, raw)
			continue
		}
		item, ok := decodeImageMessage(raw)
		if !ok {
			// The text merely mentions image references.
			expanded = append(expanded, raw)
			continue
		}
		for i := range item.Content {
			part := &item.Content[i]
			if part.Type != "input_image" || part.Ref == nil {
				continue
			}
			ref := *part.Ref
			// Judged by the reference, so nothing beyond the budget is read.
			if count >= ResponsesMaxInternalImages || int(ref.Size) > left {
				*part = internalImagePart{Type: "input_text", Text: imageOmittedBudget}
				continue
			}
			data, err := x.internalImage(ref)
			if err != nil {
				return nil, 0, err
			}
			if data == nil {
				*part = internalImagePart{Type: "input_text", Text: imageOmittedUnreadable}
				continue
			}
			count, left = count+1, left-len(data)
			*part = internalImagePart{Type: "input_image", ImageURL: "data:" + ref.MIMEType + ";base64," + base64.StdEncoding.EncodeToString(data)}
		}
		encoded, err := json.Marshal(item)
		if err != nil {
			return nil, 0, &RunProcessorError{Code: "context_invalid"}
		}
		expanded = append(expanded, encoded)
	}
	return expanded, count, nil
}

// internalImage returns the bytes of a reference, or nil without an error when
// the object is gone, was never stored, or differs from its reference. Storage
// outages surface as errors so the run can wait for them. A claim reads each
// object once, however many requests it sends.
func (x *runProcessorExecution) internalImage(ref model.AgentInternalObject) ([]byte, error) {
	run := x.lease.claim.Run
	if x.p.Assets == nil || model.ValidateAgentInternalObject(ref, run.UserID, run.ConversationID) != nil {
		return nil, nil
	}
	if data, ok := x.images[ref.ObjectKey]; ok {
		return data, nil
	}
	ctx, stop := x.lease.operation(false, internalImageReadTimeout)
	defer stop()
	data, err := x.p.Assets.GetOwned(ctx, run.UserID, run.ConversationID, ref)
	if errors.Is(err, model.ErrAgentInternalObjectInvalid) || errors.Is(err, model.ErrAgentInternalObjectNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, &RunProcessorError{Code: "internal_assets_unavailable"}
	}
	digest := sha256.Sum256(data)
	if int64(len(data)) != ref.Size || hex.EncodeToString(digest[:]) != ref.SHA256 {
		return nil, nil
	}
	if x.images == nil {
		x.images = map[string][]byte{}
	}
	x.images[ref.ObjectKey] = data
	return data, nil
}
