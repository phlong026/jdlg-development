package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	ErrAgentArtifactNotFound = errors.New("agent artifact not found")
	ErrAgentArtifactInvalid  = errors.New("invalid agent artifact")
	ErrAgentArtifactConflict = errors.New("agent artifact state conflict")
)

const AgentArtifactMaxImageBytes int64 = 20 << 20

var agentArtifactNoPattern = regexp.MustCompile(`^art_[0-9a-f]{32}$`)
var agentArtifactObjectPattern = regexp.MustCompile(`^(?:[A-Za-z0-9_-]+/)*agent/results/([1-9][0-9]*)/(agt_[0-9a-f]{28})/([0-9a-f]{32})/(raw|preview|thumbnail)\.(png|jpg|jpeg|webp)$`)

func IsAgentArtifactObjectKey(key string) bool {
	return len(key) <= 512 && agentArtifactObjectPattern.MatchString(key)
}

// These references are private. Public views must be constructed explicitly;
// neither the original object key nor the storage manifest is an API response.
type AgentArtifactMetadata struct {
	Version         int                `json:"version"`
	ImageIndex      int                `json:"image_index"`
	Raw             AgentStoredObject  `json:"raw"`
	Preview         AgentStoredObject  `json:"preview"`
	Thumbnail       *AgentStoredObject `json:"thumbnail,omitempty"`
	PreviewFileID   int64              `json:"preview_file_id"`
	ThumbnailFileID *int64             `json:"thumbnail_file_id,omitempty"`
}

type AgentArtifactRecord struct {
	Artifact         AgentArtifact         `json:"-"`
	Metadata         AgentArtifactMetadata `json:"-"`
	ParentArtifactNo string                `json:"-"`
}

type AgentArtifactSummary struct {
	ArtifactID       string `json:"artifact_id"`
	ParentArtifactID string `json:"parent_artifact_id,omitempty"`
	ArtifactType     string `json:"artifact_type"`
	VersionNo        uint32 `json:"version_no"`
	ImageIndex       int    `json:"image_index"`
	Title            string `json:"title"`
	Description      string `json:"description,omitempty"`
	ChildTaskNo      string `json:"child_task_no"`
}

func (r AgentArtifactRecord) Summary() AgentArtifactSummary {
	return AgentArtifactSummary{ArtifactID: r.Artifact.ArtifactNo, ParentArtifactID: r.ParentArtifactNo, ArtifactType: r.Artifact.ArtifactType, VersionNo: r.Artifact.VersionNo, ImageIndex: r.Metadata.ImageIndex, Title: r.Artifact.Title, Description: r.Artifact.Description, ChildTaskNo: r.Artifact.ChildAITaskNo}
}

type AgentArtifactEnsureInput struct {
	UserID           int64
	Guard            AIDrawAgentGuard
	ChildTaskNo      string
	SourceArtifactID string
	Title            string
	Description      string
}

type AgentArtifactModel struct{ DB *sql.DB }

func NewAgentArtifactModel(db *sql.DB) *AgentArtifactModel { return &AgentArtifactModel{DB: db} }

func ValidateAgentStoredObject(object AgentStoredObject, userID int64, taskNo, kind string) error {
	parts := agentArtifactObjectPattern.FindStringSubmatch(object.ObjectKey)
	if userID <= 0 || len(parts) != 6 || len(object.ObjectKey) > 512 || parts[1] != strconv.FormatInt(userID, 10) || parts[2] != taskNo || parts[4] != kind ||
		object.Size <= 0 || object.Size > AgentArtifactMaxImageBytes || !agentRunDigestPattern.MatchString(object.SHA256) {
		return ErrAgentArtifactInvalid
	}
	mimeMatches := (parts[5] == "png" && object.MIMEType == "image/png") || ((parts[5] == "jpg" || parts[5] == "jpeg") && object.MIMEType == "image/jpeg") || (parts[5] == "webp" && object.MIMEType == "image/webp")
	if !mimeMatches {
		return ErrAgentArtifactInvalid
	}
	return nil
}

func decodeAgentArtifactJSON(raw []byte, target any, maxBytes int) error {
	if len(raw) == 0 || len(raw) > maxBytes || !utf8.Valid(raw) {
		return ErrAgentArtifactInvalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(target); err != nil {
		return ErrAgentArtifactInvalid
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return ErrAgentArtifactInvalid
	}
	return nil
}

// A successful partial batch may also retain an unfinished raw object. Only
// complete images receive public artifacts; unfinished entries remain private.
func AgentCompleteImages(payload string, userID int64, taskNo string) ([]AgentStoredImage, error) {
	if len(payload) == 0 || len(payload) > 256<<10 || !utf8.ValidString(payload) {
		return nil, ErrAgentArtifactInvalid
	}
	var result map[string]json.RawMessage
	if json.Unmarshal([]byte(payload), &result) != nil {
		return nil, ErrAgentArtifactInvalid
	}
	var manifest AgentImageManifest
	if decodeAgentArtifactJSON(result["agent_storage"], &manifest, 32<<10) != nil || manifest.Version != 1 || len(manifest.Images) == 0 || len(manifest.Images) > 3 {
		return nil, ErrAgentArtifactInvalid
	}
	seen := map[int]bool{}
	complete := make([]AgentStoredImage, 0, len(manifest.Images))
	for _, image := range manifest.Images {
		if image.Index < 0 || image.Index > 2 || seen[image.Index] || ValidateAgentStoredObject(image.Raw, userID, taskNo, "raw") != nil {
			return nil, ErrAgentArtifactInvalid
		}
		seen[image.Index] = true
		if image.Preview == nil {
			continue
		}
		if ValidateAgentStoredObject(*image.Preview, userID, taskNo, "preview") != nil || path.Dir(image.Raw.ObjectKey) != path.Dir(image.Preview.ObjectKey) {
			return nil, ErrAgentArtifactInvalid
		}
		if image.Thumbnail != nil && (ValidateAgentStoredObject(*image.Thumbnail, userID, taskNo, "thumbnail") != nil || path.Dir(image.Raw.ObjectKey) != path.Dir(image.Thumbnail.ObjectKey)) {
			return nil, ErrAgentArtifactInvalid
		}
		complete = append(complete, image)
	}
	if len(complete) == 0 {
		return nil, ErrAgentArtifactInvalid
	}
	sort.Slice(complete, func(i, j int) bool { return complete[i].Index < complete[j].Index })
	return complete, nil
}

const agentArtifactColumns = `a.id,a.artifact_no,a.conversation_id,a.run_id,a.user_id,a.parent_artifact_id,a.artifact_type,a.version_no,
	a.oss_file_id,a.object_key,a.child_ai_task_no,a.title,COALESCE(a.description,''),COALESCE(a.metadata_json,''),a.status,a.created_at,
	COALESCE((SELECT p.artifact_no FROM agent_artifacts p WHERE p.id=a.parent_artifact_id AND p.user_id=a.user_id AND p.conversation_id=a.conversation_id),'')`

func scanAgentArtifact(row aiAPIConfigScanner, extra ...any) (*AgentArtifactRecord, error) {
	r := &AgentArtifactRecord{}
	a := &r.Artifact
	columns := []any{&a.ID, &a.ArtifactNo, &a.ConversationID, &a.RunID, &a.UserID, &a.ParentArtifactID, &a.ArtifactType, &a.VersionNo,
		&a.OSSFileID, &a.ObjectKey, &a.ChildAITaskNo, &a.Title, &a.Description, &a.MetadataJSON, &a.Status, &a.CreatedAt, &r.ParentArtifactNo}
	err := row.Scan(append(columns, extra...)...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAgentArtifactNotFound
	}
	if err != nil {
		return nil, err
	}
	if !agentArtifactNoPattern.MatchString(a.ArtifactNo) || a.ArtifactType != "image" || a.Status != "ready" || a.OSSFileID == nil || *a.OSSFileID <= 0 ||
		decodeAgentArtifactJSON([]byte(a.MetadataJSON), &r.Metadata, 16<<10) != nil || r.Metadata.Version != 1 || r.Metadata.ImageIndex < 0 || r.Metadata.ImageIndex > 2 ||
		r.Metadata.PreviewFileID <= 0 || a.ObjectKey != r.Metadata.Raw.ObjectKey || ValidateAgentStoredObject(r.Metadata.Raw, a.UserID, a.ChildAITaskNo, "raw") != nil ||
		ValidateAgentStoredObject(r.Metadata.Preview, a.UserID, a.ChildAITaskNo, "preview") != nil || path.Dir(r.Metadata.Raw.ObjectKey) != path.Dir(r.Metadata.Preview.ObjectKey) {
		return nil, ErrAgentArtifactInvalid
	}
	if r.Metadata.Thumbnail != nil && (r.Metadata.ThumbnailFileID == nil || *r.Metadata.ThumbnailFileID <= 0 || ValidateAgentStoredObject(*r.Metadata.Thumbnail, a.UserID, a.ChildAITaskNo, "thumbnail") != nil || path.Dir(r.Metadata.Raw.ObjectKey) != path.Dir(r.Metadata.Thumbnail.ObjectKey)) {
		return nil, ErrAgentArtifactInvalid
	}
	return r, nil
}

func (m *AgentArtifactModel) GetOwned(ctx context.Context, userID, conversationID int64, artifactNo string) (*AgentArtifactRecord, error) {
	if m == nil || m.DB == nil || userID <= 0 || conversationID <= 0 || !agentArtifactNoPattern.MatchString(artifactNo) {
		return nil, ErrAgentArtifactNotFound
	}
	return scanAgentArtifact(m.DB.QueryRowContext(ctx, "SELECT "+agentArtifactColumns+" FROM agent_artifacts a WHERE a.artifact_no=? AND a.user_id=? AND a.conversation_id=? AND a.status='ready'", artifactNo, userID, conversationID))
}

func (m *AgentArtifactModel) ListOwnedByRun(ctx context.Context, userID, runID int64) ([]AgentArtifactRecord, error) {
	if m == nil || m.DB == nil || userID <= 0 || runID <= 0 {
		return nil, ErrAgentArtifactNotFound
	}
	rows, err := m.DB.QueryContext(ctx, "SELECT "+agentArtifactColumns+" FROM agent_artifacts a WHERE a.user_id=? AND a.run_id=? AND a.status='ready' ORDER BY a.id LIMIT 10", userID, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AgentArtifactRecord{}
	for rows.Next() {
		r, err := scanAgentArtifact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

func agentArtifactStableNo(child string, index int) string {
	hash := sha256.Sum256([]byte(child + "\x00" + strconv.Itoa(index)))
	return "art_" + hex.EncodeToString(hash[:])[:32]
}

func ensureAgentArtifactOSS(ctx context.Context, tx *sql.Tx, userID int64, taskNo string, object AgentStoredObject) (int64, error) {
	var id, owner, size int64
	var storedTask, mime, source string
	err := tx.QueryRowContext(ctx, "SELECT id,source_id,task_no,file_size,content_type,source_type FROM oss_files WHERE object_key=? ORDER BY id LIMIT 1 FOR UPDATE", object.ObjectKey).Scan(&id, &owner, &storedTask, &size, &mime, &source)
	if err == nil {
		if owner != userID || storedTask != taskNo || size != object.Size || mime != object.MIMEType || source != "agent_generated" {
			return 0, ErrAgentArtifactConflict
		}
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO oss_files(object_key,file_name,file_size,content_type,file_url,source_type,source_id,source_name,task_no)
		VALUES(?,?,?,?,?,'agent_generated',?,'',?)`, object.ObjectKey, path.Base(object.ObjectKey), object.Size, object.MIMEType, "", userID, taskNo)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

func (m *AgentArtifactModel) EnsureFromChild(ctx context.Context, input AgentArtifactEnsureInput) ([]AgentArtifactRecord, error) {
	g := input.Guard
	if m == nil || m.DB == nil || input.UserID <= 0 || g.RunID <= 0 || g.ConversationID <= 0 || g.LeaseOwner == "" || len(g.LeaseOwner) > 128 ||
		input.ChildTaskNo != AgentDrawTaskNo(g.ExecutionID) || !strings.HasPrefix(g.ExecutionID, "tool_") || len(g.ExecutionID) != 69 ||
		!validAgentRunText(input.Title, 512) || strings.TrimSpace(input.Title) == "" || utf8.RuneCountInString(input.Title) > 128 ||
		!validAgentRunText(input.Description, 2048) || (input.SourceArtifactID != "" && !agentArtifactNoPattern.MatchString(input.SourceArtifactID)) || input.SourceArtifactID != g.SourceArtifactID {
		return nil, ErrAgentArtifactInvalid
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var id int64
	if err := tx.QueryRowContext(ctx, "SELECT id FROM agent_conversations WHERE id=? AND user_id=? FOR UPDATE", g.ConversationID, input.UserID).Scan(&id); err != nil {
		return nil, ErrAgentArtifactNotFound
	}
	var owner, conversationID int64
	var status, leaseOwner, taskNo string
	if err := tx.QueryRowContext(ctx, "SELECT user_id,conversation_id,status,lease_owner,task_no FROM agent_runs WHERE id=? FOR UPDATE", g.RunID).Scan(&owner, &conversationID, &status, &leaseOwner, &taskNo); err != nil {
		return nil, ErrAgentArtifactNotFound
	}
	checkFence := func() error {
		var fresh bool
		if owner != input.UserID || conversationID != g.ConversationID || leaseOwner != g.LeaseOwner || AgentRunTerminal(status) {
			return ErrAgentRunLeaseLost
		}
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(lease_owner=? AND lease_until>CURRENT_TIMESTAMP(3),FALSE) FROM agent_runs WHERE id=?", g.LeaseOwner, g.RunID).Scan(&fresh); err != nil {
			return err
		}
		if !fresh {
			return ErrAgentRunLeaseLost
		}
		return nil
	}
	if err := checkFence(); err != nil {
		return nil, err
	}
	var linkedChild string
	if err := tx.QueryRowContext(ctx, "SELECT child_task_no FROM agent_run_steps WHERE run_id=? AND tool_call_id=? FOR UPDATE", g.RunID, g.ExecutionID).Scan(&linkedChild); err != nil || linkedChild != input.ChildTaskNo {
		return nil, ErrAgentArtifactConflict
	}
	var childOwner int64
	var childRun sql.NullInt64
	var childCall sql.NullString
	var childStatus, payload string
	if err := tx.QueryRowContext(ctx, "SELECT user_id,agent_run_id,agent_tool_call_id,status,COALESCE(result_payload,'') FROM ai_tasks WHERE task_no=? FOR UPDATE", input.ChildTaskNo).Scan(&childOwner, &childRun, &childCall, &childStatus, &payload); err != nil {
		return nil, err
	}
	if childOwner != input.UserID || !childRun.Valid || childRun.Int64 != g.RunID || !childCall.Valid || childCall.String != g.ExecutionID || childStatus != "success" {
		return nil, ErrAgentArtifactConflict
	}
	images, err := AgentCompleteImages(payload, input.UserID, input.ChildTaskNo)
	if err != nil {
		return nil, err
	}
	version := uint32(1)
	var parentID *int64
	if input.SourceArtifactID != "" {
		parent, err := scanAgentArtifact(tx.QueryRowContext(ctx, "SELECT "+agentArtifactColumns+" FROM agent_artifacts a WHERE a.artifact_no=? AND a.user_id=? AND a.conversation_id=? AND a.status='ready' FOR UPDATE", input.SourceArtifactID, input.UserID, g.ConversationID))
		if err != nil {
			return nil, err
		}
		if parent.Artifact.VersionNo == math.MaxUint32 {
			return nil, ErrAgentArtifactInvalid
		}
		parentID = &parent.Artifact.ID
		version = parent.Artifact.VersionNo + 1
	}
	created := false
	results := make([]AgentArtifactRecord, 0, len(images))
	for _, image := range images {
		artifactNo := agentArtifactStableNo(input.ChildTaskNo, image.Index)
		existing, err := scanAgentArtifact(tx.QueryRowContext(ctx, "SELECT "+agentArtifactColumns+" FROM agent_artifacts a WHERE a.artifact_no=? FOR UPDATE", artifactNo))
		if err == nil {
			if existing.Artifact.UserID != input.UserID || existing.Artifact.RunID != g.RunID || existing.Artifact.ConversationID != g.ConversationID || existing.Artifact.ChildAITaskNo != input.ChildTaskNo || existing.ParentArtifactNo != input.SourceArtifactID || existing.Metadata.Raw != image.Raw || existing.Metadata.Preview != *image.Preview || existing.Metadata.ImageIndex != image.Index {
				return nil, ErrAgentArtifactConflict
			}
			results = append(results, *existing)
			continue
		}
		if !errors.Is(err, ErrAgentArtifactNotFound) {
			return nil, err
		}
		rawID, err := ensureAgentArtifactOSS(ctx, tx, input.UserID, input.ChildTaskNo, image.Raw)
		if err != nil {
			return nil, err
		}
		previewID, err := ensureAgentArtifactOSS(ctx, tx, input.UserID, input.ChildTaskNo, *image.Preview)
		if err != nil {
			return nil, err
		}
		meta := AgentArtifactMetadata{Version: 1, ImageIndex: image.Index, Raw: image.Raw, Preview: *image.Preview, Thumbnail: image.Thumbnail, PreviewFileID: previewID}
		if image.Thumbnail != nil {
			thumbnailID, err := ensureAgentArtifactOSS(ctx, tx, input.UserID, input.ChildTaskNo, *image.Thumbnail)
			if err != nil {
				return nil, err
			}
			meta.ThumbnailFileID = &thumbnailID
		}
		metadata, err := json.Marshal(meta)
		if err != nil {
			return nil, err
		}
		title := input.Title
		if len(images) > 1 {
			runes := []rune(title)
			if len(runes) > 120 {
				title = string(runes[:120])
			}
			title += fmt.Sprintf(" · %d", image.Index+1)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO agent_artifacts(artifact_no,conversation_id,run_id,user_id,parent_artifact_id,artifact_type,version_no,oss_file_id,object_key,child_ai_task_no,title,description,metadata_json,status)
			VALUES(?,?,?,?,?,'image',?,?,?,?,?,?,?,'ready')`, artifactNo, g.ConversationID, g.RunID, input.UserID, parentID, version, rawID, image.Raw.ObjectKey, input.ChildTaskNo, title, input.Description, string(metadata))
		if err != nil {
			return nil, err
		}
		record, err := scanAgentArtifact(tx.QueryRowContext(ctx, "SELECT "+agentArtifactColumns+" FROM agent_artifacts a WHERE a.artifact_no=?", artifactNo))
		if err != nil {
			return nil, err
		}
		if err := appendAgentRunEvents(ctx, tx, g.RunID, []AgentEventInput{agentRunEvent("artifact.created", record.Summary())}); err != nil {
			return nil, err
		}
		created = true
		results = append(results, *record)
	}
	if err := checkFence(); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if created {
		notifyAgentRunEvents(m.DB, input.UserID, taskNo)
	}
	return results, nil
}
