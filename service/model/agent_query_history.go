package model

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
)

// Cursors describe an owned keyset window, not an authorization credential.
// Every continuation still filters by the authenticated user and conversation.
type agentQueryCursor struct {
	Version        int    `json:"v"`
	Kind           string `json:"k"`
	UserID         int64  `json:"u"`
	ConversationNo string `json:"c,omitempty"`
	AnchorRunID    int64  `json:"a"`
	LastRunID      int64  `json:"r"`
	ConversationID int64  `json:"i,omitempty"`
}

func agentQueryDecodeCursor(raw, kind string, userID int64, conversationNo string) (agentQueryCursor, error) {
	var cursor agentQueryCursor
	if len(raw) == 0 || len(raw) > 1024 {
		return cursor, ErrAgentRunInvalid
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(raw)
	if err != nil {
		return cursor, ErrAgentRunInvalid
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&cursor); err != nil {
		return cursor, ErrAgentRunInvalid
	}
	var extra any
	if d.Decode(&extra) != io.EOF || cursor.Version != 1 || cursor.Kind != kind || cursor.UserID != userID || cursor.ConversationNo != conversationNo ||
		cursor.AnchorRunID < 1 || cursor.LastRunID < 1 || cursor.LastRunID > cursor.AnchorRunID {
		return cursor, ErrAgentRunInvalid
	}
	if (kind == "conversations" && cursor.ConversationID < 1) || (kind == "runs" && cursor.ConversationID != 0) {
		return cursor, ErrAgentRunInvalid
	}
	return cursor, nil
}

func agentQueryEncodeCursor(cursor agentQueryCursor) string {
	data, _ := json.Marshal(cursor) // fixed scalar fields cannot fail to encode
	return base64.RawURLEncoding.EncodeToString(data)
}

func agentQueryAnchor(ctx context.Context, tx *sql.Tx, userID int64, cursor *agentQueryCursor) (int64, error) {
	var latest int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(id),0) FROM agent_runs WHERE user_id=?", userID).Scan(&latest); err != nil {
		return 0, err
	}
	if cursor != nil {
		if cursor.AnchorRunID > latest {
			return 0, ErrAgentRunInvalid
		}
		return cursor.AnchorRunID, nil
	}
	return latest, nil
}

func agentQueryValidConversation(item AgentConversationListItem) bool {
	return item.ID > 0 && item.UserID > 0 && agentConversationNo.MatchString(item.ConversationNo) && validAgentRunText(item.Title, 512) &&
		(item.Status == "active" || item.Status == "archived")
}

func agentQueryOwnedConversation(ctx context.Context, tx *sql.Tx, userID int64, no string) (AgentConversationListItem, error) {
	var item AgentConversationListItem
	err := tx.QueryRowContext(ctx, `SELECT id,user_id,conversation_no,title,status,created_at FROM agent_conversations
		WHERE user_id=? AND conversation_no=? AND status IN ('active','archived')`, userID, no).
		Scan(&item.ID, &item.UserID, &item.ConversationNo, &item.Title, &item.Status, &item.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return item, ErrAgentRunNotFound
	}
	if err != nil {
		return item, err
	}
	if !agentQueryValidConversation(item) || item.ConversationNo != no {
		return item, errAgentQueryData
	}
	return item, nil
}

// One boolean for the overview, not the quote, price, message or ledger.
// CURRENT_TIMESTAMP uses the same clock as ConfirmImages.
const agentQueryImagePending = `IF(r.status='retry_waiting' AND r.error_code='` + AgentImageConfirmationRequired + `'
	AND r.lease_owner='' AND r.cancel_requested=0 AND r.next_retry_at>CURRENT_TIMESTAMP(3),1,0)`

// LastMessageAt deliberately follows the selected Run's user request. The
// mutable conversation timestamp may already include a Run above this anchor.
const agentQueryRequestTime = `COALESCE((SELECT m.created_at FROM agent_messages m
	WHERE m.run_id=r.id AND m.user_id=r.user_id AND m.conversation_id=r.conversation_id AND m.role='user'
	ORDER BY m.sequence_no LIMIT 1),r.created_at)`

func agentQueryConversationCover(ctx context.Context, tx *sql.Tx, userID, conversationID, anchor int64) (*AgentQueryArtifact, error) {
	record, err := scanAgentArtifact(tx.QueryRowContext(ctx, "SELECT "+agentQueryArtifactColumns+
		` FROM agent_artifacts a JOIN agent_runs r ON r.id=a.run_id AND r.user_id=a.user_id AND r.conversation_id=a.conversation_id
		WHERE a.user_id=? AND a.conversation_id=? AND a.run_id<=? AND a.status='ready' ORDER BY a.run_id DESC,a.created_at DESC,a.id DESC LIMIT 1`, userID, conversationID, anchor))
	if errors.Is(err, ErrAgentArtifactNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	artifact, err := agentQueryArtifactChild(ctx, tx, *record)
	if err != nil {
		return nil, err
	}
	return &artifact, nil
}

// Batch only the visible window (never the lookahead row). The per-conversation
// top-1 lookup keeps the legacy tie-break and excludes loose artifacts by
// checking the Run before choosing a cover. A missing/invalid child does not
// cause a fallback to an older cover: the original read fails closed.
func agentQueryConversationCovers(ctx context.Context, tx *sql.Tx, userID, anchor int64, items []AgentConversationListItem) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]any, 0, len(items))
	positions := make(map[int64]int, len(items))
	for i, item := range items {
		ids = append(ids, item.ID)
		positions[item.ID] = i
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	query := "SELECT " + agentQueryArtifactColumns + `
		FROM agent_conversations c
		JOIN agent_artifacts a ON a.id=(
			SELECT cover.id FROM agent_artifacts cover JOIN agent_runs owner_run
				ON owner_run.id=cover.run_id AND owner_run.user_id=cover.user_id AND owner_run.conversation_id=cover.conversation_id
			WHERE cover.user_id=c.user_id AND cover.conversation_id=c.id AND cover.run_id<=? AND cover.status='ready'
			ORDER BY cover.run_id DESC,cover.created_at DESC,cover.id DESC LIMIT 1
		)
		WHERE c.user_id=? AND c.id IN (` + placeholders + ") ORDER BY FIELD(c.id," + placeholders + ")"
	args := append([]any{anchor, userID}, ids...)
	rows, err := tx.QueryContext(ctx, query, append(args, ids...)...)
	if err != nil {
		return err
	}
	type selectedCover struct {
		record *AgentArtifactRecord
		err    error
	}
	var covers []selectedCover
	records := make(map[int64]*AgentArtifactRecord, len(items))
	childArgs := []any{userID}
	for rows.Next() {
		record, err := scanAgentArtifact(rows)
		// Keep validation in page order, even if multiple historical rows
		// independently fail. A row that did not parse can't become a child key.
		covers = append(covers, selectedCover{record, err})
		if err == nil {
			if _, ok := positions[record.Artifact.ConversationID]; !ok || record.Artifact.UserID != userID {
				rows.Close()
				return errAgentQueryData
			}
			records[record.Artifact.RunID] = record
			childArgs = append(childArgs, record.Artifact.ChildAITaskNo, record.Artifact.RunID)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(covers) == 0 {
		return nil
	}
	if len(childArgs) == 1 {
		return covers[0].err
	}

	// Match task_no using query parameters just like the single-cover path.
	// Comparing the two tables' text columns directly can fail on mixed
	// legacy MySQL collations. The Run is paired with its specific child no.
	matchChild := strings.TrimSuffix(strings.Repeat("(t.task_no=? AND t.agent_run_id=?) OR ", (len(childArgs)-1)/2), " OR ")
	children, err := tx.QueryContext(ctx, `SELECT r.task_no,r.user_id,r.conversation_id,t.agent_run_id,COALESCE(t.agent_tool_call_id,''),t.status,SUBSTRING(COALESCE(t.result_payload,''),1,262145)`+agentQuerySpatialColumns+`
		FROM ai_tasks t JOIN agent_runs r ON r.id=t.agent_run_id AND r.user_id=t.user_id
		WHERE t.user_id=? AND (`+matchChild+")", childArgs...)
	if err != nil {
		return err
	}
	defer children.Close()
	type validatedChild struct {
		artifact AgentQueryArtifact
		err      error
	}
	byRun := make(map[int64]validatedChild, len(records))
	for children.Next() {
		var child agentQueryChild
		if err := children.Scan(child.columns()...); err != nil {
			return err
		}
		if _, duplicate := byRun[child.runID]; duplicate {
			return errAgentQueryData
		}
		record, inPage := records[child.runID]
		if !inPage {
			return errAgentQueryData
		}
		artifact, err := child.artifact(*record)
		byRun[child.runID] = validatedChild{artifact, err}
	}
	if err := children.Err(); err != nil {
		return err
	}
	for _, cover := range covers {
		if cover.err != nil {
			return cover.err
		}
		result, ok := byRun[cover.record.Artifact.RunID]
		if !ok {
			return ErrAgentRunNotFound
		}
		if result.err != nil {
			return result.err
		}
		items[positions[cover.record.Artifact.ConversationID]].CoverArtifact = &result.artifact
	}
	return nil
}

func agentQueryConversationHead(ctx context.Context, tx *sql.Tx, item *AgentConversationListItem, anchor int64) error {
	err := tx.QueryRowContext(ctx, "SELECT r.id,r.error_code,r.task_no,r.status,"+agentQueryImagePending+","+agentQueryRequestTime+
		" FROM agent_runs r WHERE r.user_id=? AND r.conversation_id=? AND r.id<=? ORDER BY r.id DESC LIMIT 1", item.UserID, item.ID, anchor).
		Scan(&item.LastRunID, &item.LastError, &item.LastRunTaskNo, &item.LastRunStatus, &item.ImageConfirmationPending, &item.LastMessageAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !agentRunNoPattern.MatchString(item.LastRunTaskNo) || !validAgentRunStatus(item.LastRunStatus) {
		return errAgentQueryData
	}
	if err := agentListProgress(ctx, tx, item.UserID, []*AgentConversationListItem{item}); err != nil {
		return err
	}
	item.CoverArtifact, err = agentQueryConversationCover(ctx, tx, item.UserID, item.ID, anchor)
	return err
}

func (m *AgentQueryModel) ListOwnedConversations(ctx context.Context, userID int64, rawCursor string, limit int) (*AgentConversationPage, error) {
	if userID <= 0 {
		return nil, ErrAgentRunInvalid
	}
	limit, err := agentQueryLimit(limit, 20, 50)
	if err != nil {
		return nil, err
	}
	var cursor *agentQueryCursor
	if rawCursor != "" {
		decoded, err := agentQueryDecodeCursor(rawCursor, "conversations", userID, "")
		if err != nil {
			return nil, err
		}
		cursor = &decoded
	}
	tx, err := m.readTx(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	anchor, err := agentQueryAnchor(ctx, tx, userID, cursor)
	if err != nil {
		return nil, err
	}
	// Keyset filtering MUST follow MAX-per-conversation aggregation. Filtering
	// the aggregate input by lastRun would repeat seen conversations via older
	// Runs. New Runs above the fixed anchor never move this pagination window.
	query := `SELECT c.id,c.user_id,c.conversation_no,c.title,c.status,r.task_no,r.status,` + agentQueryImagePending + `,` + agentQueryRequestTime + `,c.created_at,r.id,r.error_code
		FROM agent_conversations c JOIN (
			SELECT conversation_id,MAX(id) AS last_run_id FROM agent_runs WHERE user_id=? AND id<=? GROUP BY conversation_id
		) recent ON recent.conversation_id=c.id
		JOIN agent_runs r ON r.id=recent.last_run_id AND r.user_id=c.user_id AND r.conversation_id=c.id
		WHERE c.user_id=? AND c.status IN ('active','archived')`
	args := []any{userID, anchor, userID}
	if cursor != nil {
		query += " AND (r.id<? OR (r.id=? AND c.id<?))"
		args = append(args, cursor.LastRunID, cursor.LastRunID, cursor.ConversationID)
	}
	query += " ORDER BY r.id DESC,c.id DESC LIMIT ?"
	args = append(args, limit+1)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	page := &AgentConversationPage{Items: []AgentConversationListItem{}}
	var lastRunIDs []int64
	for rows.Next() {
		var item AgentConversationListItem
		var runID int64
		if err := rows.Scan(&item.ID, &item.UserID, &item.ConversationNo, &item.Title, &item.Status, &item.LastRunTaskNo, &item.LastRunStatus,
			&item.ImageConfirmationPending, &item.LastMessageAt, &item.CreatedAt, &runID, &item.LastError); err != nil {
			rows.Close()
			return nil, err
		}
		if !agentQueryValidConversation(item) || item.UserID != userID || runID < 1 || runID > anchor || !agentRunNoPattern.MatchString(item.LastRunTaskNo) || !validAgentRunStatus(item.LastRunStatus) {
			rows.Close()
			return nil, errAgentQueryData
		}
		item.LastRunID = runID
		page.Items = append(page.Items, item)
		lastRunIDs = append(lastRunIDs, runID)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	page.HasMore = len(page.Items) > limit
	if page.HasMore {
		page.Items = page.Items[:limit]
		last := page.Items[len(page.Items)-1]
		page.NextCursor = agentQueryEncodeCursor(agentQueryCursor{Version: 1, Kind: "conversations", UserID: userID, AnchorRunID: anchor,
			LastRunID: lastRunIDs[limit-1], ConversationID: last.ID})
	}
	heads := make([]*AgentConversationListItem, len(page.Items))
	for i := range page.Items {
		heads[i] = &page.Items[i]
	}
	if err := agentListProgress(ctx, tx, userID, heads); err != nil {
		return nil, err
	}
	if err := agentQueryConversationCovers(ctx, tx, userID, anchor, page.Items); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return page, nil
}

func (m *AgentQueryModel) OwnedConversationDetail(ctx context.Context, userID int64, conversationNo, rawCursor string, limit int) (*AgentConversationDetailRecord, error) {
	if userID <= 0 || !agentConversationNo.MatchString(conversationNo) {
		return nil, ErrAgentRunInvalid
	}
	limit, err := agentQueryLimit(limit, 3, 5)
	if err != nil {
		return nil, err
	}
	var cursor *agentQueryCursor
	if rawCursor != "" {
		decoded, err := agentQueryDecodeCursor(rawCursor, "runs", userID, conversationNo)
		if err != nil {
			return nil, err
		}
		cursor = &decoded
	}
	tx, err := m.readTx(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	conversation, err := agentQueryOwnedConversation(ctx, tx, userID, conversationNo)
	if err != nil {
		return nil, err
	}
	anchor, err := agentQueryAnchor(ctx, tx, userID, cursor)
	if err != nil {
		return nil, err
	}
	if err := agentQueryConversationHead(ctx, tx, &conversation, anchor); err != nil {
		return nil, err
	}
	query := "SELECT " + agentQueryRunColumns + agentQueryRunJoin + " WHERE r.user_id=? AND r.conversation_id=? AND r.id<=?"
	args := []any{userID, conversation.ID, anchor}
	if cursor != nil {
		query += " AND r.id<?"
		args = append(args, cursor.LastRunID)
	}
	query += " ORDER BY r.id DESC LIMIT ?"
	args = append(args, limit+1)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	page := &AgentConversationDetailRecord{Conversation: conversation, Runs: []AgentQueryRun{}, Messages: []AgentQueryMessage{}, Artifacts: []AgentQueryArtifact{}}
	for rows.Next() {
		run, err := scanAgentQueryRun(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		page.Runs = append(page.Runs, run)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	page.HasMore = len(page.Runs) > limit
	if page.HasMore {
		page.Runs = page.Runs[:limit]
		page.NextCursor = agentQueryEncodeCursor(agentQueryCursor{Version: 1, Kind: "runs", UserID: userID, ConversationNo: conversationNo,
			AnchorRunID: anchor, LastRunID: page.Runs[limit-1].ID})
	}
	for i, run := range page.Runs {
		messages, _, err := agentQueryMessages(ctx, tx, run)
		if err != nil {
			return nil, err
		}
		artifacts, err := agentQueryRunArtifacts(ctx, tx, &page.Runs[i])
		if err != nil {
			return nil, err
		}
		page.Messages = append(page.Messages, messages...)
		page.Artifacts = append(page.Artifacts, artifacts...)
	}
	sort.Slice(page.Messages, func(i, j int) bool { return page.Messages[i].SequenceNo < page.Messages[j].SequenceNo })
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return page, nil
}

// One query per page, bounded by the same keyset as the list. Older deployments
// without the optional design tables can still return ordinary chat history.
func agentListProgress(ctx context.Context, tx *sql.Tx, userID int64, items []*AgentConversationListItem) error {
	if len(items) == 0 {
		return nil
	}
	args := []any{AgentTaskSectionMaxBytes, userID}
	byID := make(map[int64]*AgentConversationListItem, len(items))
	for _, item := range items {
		args = append(args, item.LastRunID)
		byID[item.LastRunID] = item
	}
	markers := "?" + strings.Repeat(",?", len(items)-1)
	rows, err := tx.QueryContext(ctx, `SELECT r.id,
 CASE WHEN OCTET_LENGTH(t.goal_json) BETWEEN 1 AND ? THEN t.goal_json END,
	 EXISTS(SELECT 1 FROM agent_documents d WHERE d.user_id=r.user_id AND d.conversation_id=r.conversation_id AND d.run_id=r.id AND `+agentDocumentVisibleSQL+`)
 FROM agent_runs r LEFT JOIN agent_tasks t ON t.user_id=r.user_id AND t.conversation_id=r.conversation_id
 WHERE r.user_id=? AND r.id IN (`+markers+")", args...)
	if agentProjectContextSchemaMissing(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var goal []byte
		var doc bool
		if err := rows.Scan(&id, &goal, &doc); err != nil {
			return err
		}
		item := byID[id]
		if item == nil {
			return errAgentQueryData
		}
		item.DesignGoal, item.HasDocument = goal, doc
	}
	return rows.Err()
}
