package model

import (
	"strings"
	"testing"
)

func TestAgentInternalObjectKeyAndOwnership(t *testing.T) {
	digest := strings.Repeat("a", 64)
	if key := AgentInternalObjectKey(41, 50, digest, "image/png"); key != "agent/internal/41/50/"+digest+".png" {
		t.Fatalf("unexpected key: %s", key)
	}
	if key := AgentInternalObjectKey(41, 50, digest, "image/jpeg"); key != "agent/internal/41/50/"+digest+".jpg" {
		t.Fatalf("unexpected key: %s", key)
	}
	object := AgentInternalObject{ObjectKey: "tenant/prod/agent/internal/41/50/" + digest + ".png", Size: 1024, MIMEType: "image/png", SHA256: digest}
	if err := ValidateAgentInternalObject(object, 41, 50); err != nil {
		t.Fatalf("a well-formed owned object was rejected: %v", err)
	}
	for name, change := range map[string]func(*AgentInternalObject, *int64, *int64){
		"other_user":         func(o *AgentInternalObject, u *int64, _ *int64) { *u = 42 },
		"other_conversation": func(o *AgentInternalObject, _ *int64, c *int64) { *c = 51 },
		"wrong_digest":       func(o *AgentInternalObject, _ *int64, _ *int64) { o.SHA256 = strings.Repeat("b", 64) },
		"mime_mismatch":      func(o *AgentInternalObject, _ *int64, _ *int64) { o.MIMEType = "image/jpeg" },
		"empty":              func(o *AgentInternalObject, _ *int64, _ *int64) { o.Size = 0 },
		"oversized":          func(o *AgentInternalObject, _ *int64, _ *int64) { o.Size = AgentInternalMaxBytes + 1 },
		"short_digest": func(o *AgentInternalObject, _ *int64, _ *int64) {
			o.ObjectKey = strings.Replace(o.ObjectKey, strings.Repeat("a", 64), strings.Repeat("a", 63), 1)
		},
		"extra_segment": func(o *AgentInternalObject, _ *int64, _ *int64) {
			o.ObjectKey = strings.Replace(o.ObjectKey, "/50/", "/50/extra/", 1)
		},
		"traversal": func(o *AgentInternalObject, _ *int64, _ *int64) {
			o.ObjectKey = "agent/internal/41/50/../" + digest + ".png"
		},
		"attachment_key": func(o *AgentInternalObject, _ *int64, _ *int64) {
			o.ObjectKey = "agent/attachments/41/" + digest + ".png"
		},
		"unsupported_type": func(o *AgentInternalObject, _ *int64, _ *int64) {
			o.ObjectKey, o.MIMEType = "agent/internal/41/50/"+digest+".webp", "image/webp"
		},
	} {
		t.Run(name, func(t *testing.T) {
			object, userID, conversationID := object, int64(41), int64(50)
			change(&object, &userID, &conversationID)
			if err := ValidateAgentInternalObject(object, userID, conversationID); err == nil {
				t.Fatalf("unowned or malformed internal object accepted: %+v", object)
			}
		})
	}
}
