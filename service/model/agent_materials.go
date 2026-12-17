package model

import (
	"context"
	"errors"
	"strings"
)

const MaxMaterialSlots = 12

type AgentMaterialImage struct {
	AgentStoredObject
	Revision uint32
}

// OwnedMaterialImages returns private object metadata, never a signed URL.
// It takes one short read-only snapshot. Do not hold this transaction open
// while reading images. Absent and inaccessible IDs are both omitted.
func (m *AgentQueryModel) OwnedMaterialImages(ctx context.Context, userID int64, conversation string, ids []string, notes map[string]string) (map[string]AgentMaterialImage, error) {
	if userID <= 0 || !agentConversationNo.MatchString(conversation) || len(ids) > MaxMaterialSlots || len(notes) > len(ids) {
		return nil, ErrAgentRunInvalid
	}
	tx, err := m.readTx(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	conv, err := agentQueryOwnedConversation(ctx, tx, userID, conversation)
	if err != nil {
		return nil, err
	}
	found := make(map[string]AgentMaterialImage, len(ids))
	for _, id := range ids {
		if agentArtifactNoPattern.MatchString(id) {
			// Also validate the successful child and match its actual stored image.
			a, e := agentQueryArtifactByNo(ctx, tx, userID, conv.ID, id)
			if errors.Is(e, ErrAgentRunNotFound) || errors.Is(e, ErrAgentArtifactInvalid) || errors.Is(e, errAgentQueryData) {
				continue
			}
			if e != nil {
				return nil, e
			}
			if a.Record.Artifact.UserID == userID && a.Record.Artifact.ConversationID == conv.ID && a.Record.Artifact.VersionNo > 0 {
				// Only when explicitly selected: the original input the user
				// actually saw, not the internal drawing prompt in Description.
				if note, selected := notes[id]; selected {
					var count int
					err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM agent_messages m JOIN agent_runs r ON r.id=m.run_id AND r.conversation_id=m.conversation_id AND r.user_id=m.user_id WHERE m.run_id=? AND m.conversation_id=? AND m.user_id=? AND m.role='user' AND BINARY m.content_text=BINARY r.user_prompt AND BINARY m.content_text=BINARY ?", a.Record.Artifact.RunID, conv.ID, userID, note).Scan(&count)
					if err != nil {
						return nil, err
					}
					if count != 1 {
						continue
					}
				}
				found[id] = AgentMaterialImage{AgentStoredObject: a.Record.Metadata.Raw, Revision: a.Record.Artifact.VersionNo}
			}
			continue
		}
		if !strings.HasPrefix(id, "att_") || len(id) != 36 || !agentRunIdentifier.MatchString(id) {
			return nil, ErrAgentRunInvalid
		}
		// New, unattached uploads are not part of this conversation. Reused
		// attachments retain their first run binding, not necessarily this turn.
		a, e := scanAgentAttachment(tx.QueryRowContext(ctx, "SELECT "+agentQueryAttachmentColumns+
			` FROM agent_attachments a JOIN oss_files o ON o.id=a.oss_file_id AND o.source_id=a.user_id AND o.source_type='agent_input'
 AND o.file_size=a.file_size AND o.content_type=a.mime_type
 JOIN agent_runs r ON r.id=a.run_id AND r.user_id=a.user_id AND r.conversation_id=a.conversation_id
 WHERE a.user_id=? AND a.conversation_id=? AND a.attachment_no=? AND a.file_kind='image' AND a.parse_status='ready' AND a.deleted_at IS NULL`, userID, conv.ID, id))
		if errors.Is(e, ErrAgentAttachmentNotFound) {
			continue
		}
		if e != nil {
			return nil, e
		}
		if a.AttachmentNo == id && a.FileKind == "image" && a.FileSize > 0 && a.FileSize <= 20<<20 && agentRunDigestPattern.MatchString(a.SHA256) {
			found[id] = AgentMaterialImage{AgentStoredObject: AgentStoredObject{ObjectKey: a.ObjectKey, Size: int64(a.FileSize), SHA256: a.SHA256, MIMEType: a.MIMEType}}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return found, nil
}
