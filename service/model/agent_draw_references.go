package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
)

type AgentDrawReferencePlan struct {
	UserID             int64
	ConversationID     int64
	RunID              int64
	AttachmentIDs      []string
	SourceArtifactID   string
	InternalReferences []AgentInternalObject
}

type AgentDrawReferenceModel struct{ DB *sql.DB }

func NewAgentDrawReferenceModel(db *sql.DB) *AgentDrawReferenceModel {
	return &AgentDrawReferenceModel{DB: db}
}

// The worker supplies only a trusted child task identity. References come from
// server-owned metadata and are intersected again with the original user Run.
func (m *AgentDrawReferenceModel) OwnedPlan(ctx context.Context, userID int64, taskNo string) (*AgentDrawReferencePlan, error) {
	if m == nil || m.DB == nil || userID <= 0 || len(taskNo) != 32 || !strings.HasPrefix(taskNo, "agt_") {
		return nil, ErrAIDrawNotFound
	}
	plan := &AgentDrawReferencePlan{UserID: userID}
	var payload, original, executionID string
	err := m.DB.QueryRowContext(ctx, `SELECT r.id,r.conversation_id,t.request_payload,t.agent_tool_call_id,
		COALESCE((SELECT content_json FROM agent_messages WHERE run_id=r.id AND role='user' ORDER BY id LIMIT 1),'')
		FROM ai_tasks t JOIN agent_runs r ON r.id=t.agent_run_id AND r.user_id=t.user_id
		JOIN agent_conversations c ON c.id=r.conversation_id AND c.user_id=t.user_id
		JOIN agent_run_steps s ON s.run_id=r.id AND s.tool_call_id=t.agent_tool_call_id AND s.child_task_no=t.task_no
		WHERE t.task_no=? AND t.user_id=? AND t.status='processing' AND t.agent_dispatch_state IN ('queued','request_sent')`, taskNo, userID).Scan(&plan.RunID, &plan.ConversationID, &payload, &executionID, &original)
	if err == sql.ErrNoRows {
		return nil, ErrAIDrawNotFound
	}
	if err != nil {
		return nil, err
	}
	if AgentDrawTaskNo(executionID) != taskNo || len(payload) > 64<<10 || len(original) > 8192 {
		return nil, ErrAIDrawInvalid
	}
	var server map[string]json.RawMessage
	var request AgentRunRequestMeta
	if json.Unmarshal([]byte(payload), &server) != nil || json.Unmarshal([]byte(original), &request) != nil || !agentRunDigestPattern.MatchString(request.RequestDigest) ||
		json.Unmarshal(server["agent_reference_attachment_ids"], &plan.AttachmentIDs) != nil || json.Unmarshal(server["agent_source_artifact_id"], &plan.SourceArtifactID) != nil ||
		len(plan.AttachmentIDs) > 5 {
		return nil, ErrAIDrawInvalid
	}
	// Internal files have no request-side list: their key names the one
	// conversation allowed to read them.
	if raw, ok := server["agent_reference_objects"]; ok && json.Unmarshal(raw, &plan.InternalReferences) != nil {
		return nil, ErrAIDrawInvalid
	}
	if plan.SourceArtifactID != request.SourceArtifactID && (request.SourceArtifactID != "" || len(request.AttachmentIDs) != 0 || !m.spatialReference(ctx, plan, server)) {
		return nil, ErrAIDrawInvalid
	}
	references := len(plan.AttachmentIDs) + len(plan.InternalReferences)
	if plan.SourceArtifactID != "" {
		references++
	}
	// Create refuses more than five; a longer stored list was altered.
	if references > 5 {
		return nil, ErrAIDrawInvalid
	}
	for _, ref := range plan.InternalReferences {
		if ValidateAgentInternalObject(ref, userID, plan.ConversationID) != nil {
			return nil, ErrAIDrawInvalid
		}
	}
	allowed, seen := map[string]bool{}, map[string]bool{}
	for _, id := range request.AttachmentIDs {
		allowed[id] = true
	}
	for _, id := range plan.AttachmentIDs {
		if !allowed[id] || seen[id] {
			return nil, ErrAIDrawInvalid
		}
		seen[id] = true
		var owner, conversationID int64
		var kind, state string
		var deleted sql.NullTime
		if err := m.DB.QueryRowContext(ctx, "SELECT user_id,COALESCE(conversation_id,0),file_kind,parse_status,deleted_at FROM agent_attachments WHERE attachment_no=?", id).Scan(&owner, &conversationID, &kind, &state, &deleted); err != nil {
			return nil, ErrAIDrawNotFound
		}
		if owner != userID || conversationID != plan.ConversationID || kind != "image" || state != "ready" || deleted.Valid {
			return nil, ErrAIDrawNotFound
		}
	}
	return plan, nil
}
