package model

import (
	"errors"
	"regexp"
	"strconv"
)

var (
	ErrAgentInternalObjectInvalid  = errors.New("invalid agent internal object")
	ErrAgentInternalObjectNotFound = errors.New("agent internal object not found")
)

// AgentInternalMaxBytes bounds one internal file.
const AgentInternalMaxBytes = 10 << 20

var agentInternalObjectPattern = regexp.MustCompile(`^(?:[A-Za-z0-9_-]+/)*agent/internal/([1-9][0-9]*)/([1-9][0-9]*)/([0-9a-f]{64})\.(png|jpg)$`)

// AgentInternalObject identifies a file a tool stored for its own conversation:
// a rendered page, a cropped region or a preview. Such files are never shown
// to users and are addressed by their content.
type AgentInternalObject struct {
	ObjectKey string `json:"object_key"`
	Size      int64  `json:"size"`
	MIMEType  string `json:"mime_type"`
	SHA256    string `json:"sha256"`
}

// AgentInternalObjectKey builds the key of a conversation's internal file.
func AgentInternalObjectKey(userID, conversationID int64, sha256Hex, mime string) string {
	ext := "png"
	if mime == "image/jpeg" {
		ext = "jpg"
	}
	return "agent/internal/" + strconv.FormatInt(userID, 10) + "/" + strconv.FormatInt(conversationID, 10) + "/" + sha256Hex + "." + ext
}

// ValidateAgentInternalObject checks a reference's shape and that the object it
// names belongs to the given user and conversation.
func ValidateAgentInternalObject(object AgentInternalObject, userID, conversationID int64) error {
	parts := agentInternalObjectPattern.FindStringSubmatch(object.ObjectKey)
	if parts == nil || len(object.ObjectKey) > 512 || parts[1] != strconv.FormatInt(userID, 10) || parts[2] != strconv.FormatInt(conversationID, 10) ||
		parts[3] != object.SHA256 || object.Size <= 0 || object.Size > AgentInternalMaxBytes {
		return ErrAgentInternalObjectInvalid
	}
	if parts[4] == "png" && object.MIMEType == "image/png" || parts[4] == "jpg" && object.MIMEType == "image/jpeg" {
		return nil
	}
	return ErrAgentInternalObjectInvalid
}
