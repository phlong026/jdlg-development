package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	projectNoteProjectKind            = "note_project"
	projectNoteMemberKind             = "note_member"
	projectNoteKind                   = "note"
	projectNoteVersionKind            = "note_version"
	projectNoteShareKind              = "note_share"
	projectNoteFeedbackKind           = "note_feedback"
	projectNoteFeedbackResolutionKind = "note_feedback_resolution"
	projectNoteLiveLinkKind           = "note_live_link"
	projectNoteConfirmKind            = "note_confirm"
	projectNoteProposalKind           = "note_proposal"
	projectNoteOpenKind               = "note_open"
	projectNoteViewKind               = "note_view"
	projectNoteLikeKind               = "note_like"
	// 赞记录很小，按版本最多读这么多条来计数；超过时计数停在上限，不做无界读取。
	projectNoteLikeLimit              = 500
	ProjectNoteNoticeRoute            = "project_note_share"
	ProjectNoteFeedbackNoticeKind     = "project_note_feedback"
	projectNoteFeedbackNoticePrefix   = "feedback:"
	ProjectNoteProjectStatusInitial   = "initial"
	ProjectNoteProjectStatusRevising  = "revising"
	ProjectNoteProjectStatusConfirmed = "confirmed"

	ProjectNoteSatisfactionVerySatisfied   = "very_satisfied"
	ProjectNoteSatisfactionNeedsAdjustment = "needs_adjustment"
	ProjectNoteSatisfactionUnsatisfied     = "unsatisfied"
)

type ProjectNoteProjectInput struct {
	OperationID  string  `json:"operation_id,omitempty"`
	Name         string  `json:"name"`
	Owner        string  `json:"owner_id"`
	CRMID        string  `json:"crm_id,omitempty"`
	CustomerRef  string  `json:"customer_ref,omitempty"`
	Location     string  `json:"location,omitempty"`
	BuildingArea float64 `json:"building_area,omitempty"`
	Floors       int     `json:"floors,omitempty"`
	Style        string  `json:"style,omitempty"`
}

type ProjectNoteProjectUpdate struct {
	ExpectedRevision int      `json:"expected_revision"`
	Name             *string  `json:"name,omitempty"`
	CustomerRef      *string  `json:"customer_ref,omitempty"`
	Location         *string  `json:"location,omitempty"`
	BuildingArea     *float64 `json:"building_area,omitempty"`
	Floors           *int     `json:"floors,omitempty"`
	Style            *string  `json:"style,omitempty"`
	Status           *string  `json:"status,omitempty"`
}

type ProjectNoteProject struct {
	ID                 string                   `json:"project_id"`
	Name               string                   `json:"name"`
	Owner              string                   `json:"owner_id"`
	CRMID              string                   `json:"crm_id,omitempty"`
	CustomerRef        string                   `json:"customer_ref,omitempty"`
	Location           string                   `json:"location,omitempty"`
	BuildingArea       float64                  `json:"building_area,omitempty"`
	Floors             int                      `json:"floors,omitempty"`
	Style              string                   `json:"style,omitempty"`
	Status             string                   `json:"status"`
	CurrentVersionID   string                   `json:"current_version_id,omitempty"`
	DesignerID         int64                    `json:"designer_id"`
	CreatorDisplayName string                   `json:"creator_display_name,omitempty"`
	PreviewMedia       *ProjectNotePreviewMedia `json:"preview_media,omitempty"`
	ConfirmerID        int64                    `json:"confirmer_id,omitempty"`
	Revision           int                      `json:"revision"`
	Stage              int                      `json:"stage,omitempty"`
	NextAction         string                   `json:"next_action,omitempty"`
	CreatedAt          time.Time                `json:"created_at"`
	UpdatedAt          time.Time                `json:"updated_at"`
}

// ProjectNotePreviewMedia is the minimum authorized metadata needed to render
// a project-list thumbnail. Bytes remain behind the existing project media route.
type ProjectNotePreviewMedia struct {
	ID     string `json:"media_id"`
	Kind   string `json:"kind"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type ProjectNoteProjectPage struct {
	Items      []ProjectNoteProject `json:"items"`
	NextCursor string               `json:"next_cursor,omitempty"`
	TotalCount int64                `json:"total_count"`
}

type ProjectNoteVersionSummary struct {
	ID         string    `json:"version_id"`
	NoteID     string    `json:"note_id"`
	Revision   int       `json:"revision"`
	Title      string    `json:"title"`
	FrozenAt   time.Time `json:"frozen_at"`
	MediaCount int       `json:"media_count"`
}

type ProjectNoteDetailTruncated struct {
	Members       bool `json:"members"`
	Notes         bool `json:"notes"`
	Versions      bool `json:"versions"`
	Shares        bool `json:"shares"`
	Feedbacks     bool `json:"feedbacks"`
	Resolutions   bool `json:"resolutions"`
	Confirmations bool `json:"confirmations"`
}

type ProjectNoteProjectDetail struct {
	Project       ProjectNoteProject              `json:"project"`
	Members       []ProjectNoteMember             `json:"members"`
	Notes         []ProjectNote                   `json:"notes"`
	Versions      []ProjectNoteVersionSummary     `json:"versions"`
	Shares        []ProjectNoteShare              `json:"shares"`
	Feedbacks     []ProjectNoteFeedback           `json:"feedbacks"`
	Resolutions   []ProjectNoteFeedbackResolution `json:"resolutions"`
	Confirmations []ProjectNoteConfirmation       `json:"confirmations"`
	Truncated     ProjectNoteDetailTruncated      `json:"truncated"`
	// These totals cover the entire authorized project, independently of the
	// bounded detail arrays. Deliveries exclude revoked records but include
	// expired historical deliveries; they are not a count of accessible links.
	PackageDeliveryCount    int64 `json:"package_delivery_count"`
	UnresolvedFeedbackCount int64 `json:"unresolved_feedback_count"`
	ActiveMemberCount       int64 `json:"active_member_count"`
}

type ProjectNoteMember struct {
	ID        string    `json:"member_id"`
	ProjectID string    `json:"project_id"`
	ActorID   int64     `json:"actor_id"`
	Active    bool      `json:"active"`
	InvitedAt time.Time `json:"invited_at"`
	RevokedAt time.Time `json:"revoked_at,omitempty"`
	// 归因：谁邀请（设计者 actor_id）、来源邀请、实际加入时间。
	InviterID    int64     `json:"inviter_id,omitempty"`
	InvitationID string    `json:"invitation_id,omitempty"`
	JoinedAt     time.Time `json:"joined_at,omitempty"`
}

type ProjectNoteDraft struct {
	// OperationID identifies one create attempt and its retries. Updates keep
	// using expected_revision and do not treat this field as an update receipt.
	OperationID string   `json:"operation_id,omitempty"`
	Title       string   `json:"title"`
	Body        string   `json:"body"`
	BodyFormat  string   `json:"body_format"`
	CoverID     string   `json:"cover_media_id,omitempty"`
	MediaIDs    []string `json:"media_ids,omitempty"`
}

type ProjectNote struct {
	ID         string   `json:"note_id"`
	ProjectID  string   `json:"project_id"`
	Revision   int      `json:"revision"`
	Title      string   `json:"title"`
	Body       string   `json:"body"`
	BodyFormat string   `json:"body_format"`
	CoverID    string   `json:"cover_media_id,omitempty"`
	MediaIDs   []string `json:"media_ids,omitempty"`
	// Media 是草稿的媒体类型元数据（D2/D11）：只带类型/尺寸，不暴露对象地址。
	Media     []Asset   `json:"media,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type ProjectNoteVersion struct {
	ID              string                     `json:"version_id"`
	ProjectID       string                     `json:"project_id"`
	NoteID          string                     `json:"note_id"`
	Revision        int                        `json:"revision"`
	Title           string                     `json:"title"`
	Body            string                     `json:"body"`
	BodyFormat      string                     `json:"body_format"`
	ProjectSnapshot ProjectNoteProjectSnapshot `json:"project_snapshot"`
	Cover           *Asset                     `json:"cover,omitempty"`
	Media           []Asset                    `json:"media"`
	FrozenAt        time.Time                  `json:"frozen_at"`
}

type ProjectNoteProjectSnapshot struct {
	Name         string  `json:"name"`
	Location     string  `json:"location,omitempty"`
	BuildingArea float64 `json:"building_area,omitempty"`
	Floors       int     `json:"floors,omitempty"`
	Style        string  `json:"style,omitempty"`
	Revision     int     `json:"revision"`
}

type ProjectNoteShare struct {
	ID        string    `json:"share_id"`
	ProjectID string    `json:"project_id"`
	VersionID string    `json:"version_id"`
	NoteID    string    `json:"note_id,omitempty"`
	Live      bool      `json:"is_live,omitempty"`
	SharerID  int64     `json:"sharer_id"`
	ExpiresAt time.Time `json:"expires_at"`
	Revoked   bool      `json:"revoked"`
	CreatedAt time.Time `json:"created_at"`
	Token     string    `json:"share_token,omitempty"`
	Replayed  bool      `json:"replayed,omitempty"`
}

type projectNoteShareRecord struct {
	ProjectNoteShare
	TokenHash string `json:"token_hash"`
}

type projectNoteShareRequest struct {
	ShareRecordID string    `json:"share_record_id"`
	VersionID     string    `json:"version_id"`
	Mode          string    `json:"mode,omitempty"`
	ExpiresAt     time.Time `json:"expires_at"`
}

type projectNoteLiveLink struct {
	ShareID   string    `json:"share_id"`
	NoteID    string    `json:"note_id"`
	VersionID string    `json:"version_id"`
	CreatedAt time.Time `json:"created_at"`
}

type ProjectNoteShareView struct {
	Project           ProjectNoteProject              `json:"project"`
	Share             ProjectNoteShare                `json:"share"`
	Version           ProjectNoteVersion              `json:"version"`
	Feedbacks         []ProjectNoteFeedback           `json:"feedbacks"`
	Resolutions       []ProjectNoteFeedbackResolution `json:"resolutions"`
	Confirmation      *ProjectNoteConfirmation        `json:"confirmation,omitempty"`
	CanConfirm        bool                            `json:"can_confirm"`
	ActivityTruncated bool                            `json:"activity_truncated"`
	LikeCount         int                             `json:"like_count"`
	Liked             bool                            `json:"liked"`
}

// ProjectNoteLike 是「某账号赞了某个版本」。按版本 + 账号唯一，取消即删除。
type ProjectNoteLike struct {
	ID        string    `json:"like_id"`
	ProjectID string    `json:"project_id"`
	VersionID string    `json:"version_id"`
	ShareID   string    `json:"share_id"`
	ActorID   int64     `json:"actor_id"`
	LikedAt   time.Time `json:"liked_at"`
}

type ProjectNoteLikeState struct {
	Active bool `json:"active"`
	Count  int  `json:"count"`
}

type ProjectNoteFeedback struct {
	// Captured at submission. Never infer a historic role from today's membership.
	ActorRole    string    `json:"actor_role,omitempty"`
	NeedsReview  bool      `json:"needs_review,omitempty"`
	ID           string    `json:"feedback_id"`
	ProjectID    string    `json:"project_id"`
	VersionID    string    `json:"version_id"`
	ShareID      string    `json:"share_id"`
	ActorID      int64     `json:"actor_id"`
	OperationID  string    `json:"operation_id,omitempty"`
	Text         string    `json:"text"`
	Satisfaction string    `json:"satisfaction,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	Resolved     bool      `json:"resolved"`
	ResolvedAt   time.Time `json:"resolved_at,omitempty"`
	Reply        string    `json:"reply,omitempty"`
}

type ProjectNoteFeedbackResolution struct {
	ID         string    `json:"resolution_id"`
	FeedbackID string    `json:"feedback_id"`
	DesignerID int64     `json:"designer_id"`
	Reply      string    `json:"reply"`
	ResolvedAt time.Time `json:"resolved_at"`
}

type ProjectNoteConfirmation struct {
	ID          string    `json:"confirmation_id"`
	ProjectID   string    `json:"project_id"`
	VersionID   string    `json:"version_id"`
	ConfirmerID int64     `json:"confirmer_id"`
	ConfirmedAt time.Time `json:"confirmed_at"`
}

type projectNoteConfirmationRecord struct {
	ProjectNoteConfirmation
	FirstKeyHash string `json:"first_key_hash"`
}

type projectNoteConfirmationRequest struct {
	ConfirmationID string `json:"confirmation_id"`
	ProjectID      string `json:"project_id"`
	VersionID      string `json:"version_id"`
	ActorID        int64  `json:"actor_id"`
	OperationID    string `json:"operation_id,omitempty"`
}

type ProjectNoteInteractionIdentity struct {
	ActorID     int64  `json:"actor_id"`
	OperationID string `json:"operation_id"`
}

func projectNoteRequireInteractionIdentity(live bool, actor int64, identity *ProjectNoteInteractionIdentity) (ProjectNoteInteractionIdentity, error) {
	var zero ProjectNoteInteractionIdentity
	if !live {
		if identity != nil && (identity.ActorID != 0 || identity.OperationID != "") {
			return *identity, nil
		}
		return zero, nil
	}
	if identity == nil || identity.ActorID <= 0 || !validID(identity.OperationID) {
		return zero, fail(400, "实时链接操作必须携带账号与尝试标识")
	}
	if identity.ActorID != actor {
		return zero, fail(403, "操作身份与登录账号不一致")
	}
	return *identity, nil
}

type ProjectNoteOpenFact struct {
	ID             string    `json:"event_id"`
	ProjectID      string    `json:"project_id"`
	NoteID         string    `json:"note_id"`
	VersionID      string    `json:"version_id"`
	ShareID        string    `json:"share_id"`
	ActorID        int64     `json:"actor_id"`
	OperationID    string    `json:"operation_id,omitempty"`
	ActualSharerID int64     `json:"actual_sharer_id"`
	Notify         bool      `json:"notify"`
	OpenedAt       time.Time `json:"opened_at"`
}

type projectNoteCursor struct {
	At time.Time `json:"at"`
	ID string    `json:"id"`
}

func projectNoteActorKey(actor int64) string { return "u:" + strconv.FormatInt(actor, 10) }

func projectNoteFeedbackNoticeID(feedbackID string) string {
	return projectNoteFeedbackNoticePrefix + feedbackID
}

func projectNoteFeedbackIDFromNotice(noticeID string) (string, bool) {
	if !strings.HasPrefix(noticeID, projectNoteFeedbackNoticePrefix) {
		return "", false
	}
	feedbackID := strings.TrimPrefix(noticeID, projectNoteFeedbackNoticePrefix)
	return feedbackID, validID(feedbackID)
}

func projectNoteMemberID(projectID string, actor int64) string {
	return hash(fmt.Sprintf("project-note-member:%s:%d", projectID, actor))
}

func projectNoteRecord(kind, id, owner string, at time.Time, value any, visitor, session, content, share string) Record {
	row := record(kind, id, owner, at, value)
	row.Visitor, row.Session, row.Content, row.Share = visitor, session, content, share
	return row
}

func (s *Service) projectNoteDesigner(scope Scope, project ProjectNoteProject) error {
	if err := s.authorized(scope); err != nil || !scope.Manage || !scope.Allows(project.Owner) || scope.Actor != project.DesignerID {
		return fail(404, "私人项目不可访问")
	}
	return nil
}

func (s *Service) projectNoteGrant(ctx context.Context, r Repository, project ProjectNoteProject) error {
	if s.IsContentOperator == nil {
		return fail(503, "设计师权限校验不可用")
	}
	granted, err := s.IsContentOperator(sourceReadContext(ctx, r), project.DesignerID, project.Owner)
	if err != nil {
		return err
	}
	if !granted {
		return fail(404, "私人项目不可访问")
	}
	return nil
}

func projectNoteLoadProjectRaw(r Repository, projectID string) (ProjectNoteProject, error) {
	project, err := decode[ProjectNoteProject](r, projectNoteProjectKind, projectID)
	if errors.Is(err, ErrNotFound) {
		return project, fail(404, "私人项目不可访问")
	}
	if err != nil {
		return project, err
	}
	return projectNoteNormalizeProject(project), nil
}

func projectNoteLoadProject(r Repository, projectID string) (ProjectNoteProject, error) {
	project, err := projectNoteLoadProjectRaw(r, projectID)
	if err != nil {
		return project, err
	}
	if err = projectNoteRequireProjectActive(r, projectID); err != nil {
		return project, err
	}
	return project, nil
}

func projectNoteNormalizeProject(project ProjectNoteProject) ProjectNoteProject {
	if project.Status == "" {
		project.Status = ProjectNoteProjectStatusInitial
	}
	project.Stage, project.NextAction = projectNoteStage(project)
	return project
}

func projectNoteCurrentVersion(r Repository, project ProjectNoteProject) (ProjectNoteVersion, bool, error) {
	versionID := project.CurrentVersionID
	if versionID == "" {
		rows, err := pageRecords(r, projectNoteVersionKind, RecordQuery{Sessions: []string{project.ID}, Descending: true, Limit: 1})
		if err != nil {
			return ProjectNoteVersion{}, false, err
		}
		if len(rows) == 0 {
			return ProjectNoteVersion{}, false, nil
		}
		versionID = rows[0].ID
	}
	version, err := decode[ProjectNoteVersion](r, projectNoteVersionKind, versionID)
	if errors.Is(err, ErrNotFound) {
		return ProjectNoteVersion{}, false, ErrUnavailable
	}
	if err != nil {
		return ProjectNoteVersion{}, false, err
	}
	if version.ProjectID != project.ID {
		return ProjectNoteVersion{}, false, ErrUnavailable
	}
	return version, true, nil
}

// A later explicit proposal can be accepted without first undoing the owner's
// prior approval. Draft saves, automatic live snapshots and older offers cannot
// nominate a replacement. The private record never changes what members see.
type projectNoteProposal struct {
	ApprovedID      string `json:"approved_id"`
	OfferedID       string `json:"offered_id"`
	ProjectRevision int    `json:"project_revision"`
}

func projectNoteVersionDrivesStatus(r Repository, project ProjectNoteProject, versionID string) (ProjectNoteVersion, bool, error) {
	current, ok, err := projectNoteCurrentVersion(r, project)
	if err != nil || !ok {
		return current, false, err
	}
	if current.ID != versionID {
		if project.Status != ProjectNoteProjectStatusConfirmed {
			return current, false, nil
		}
		offer, err := decode[projectNoteProposal](r, projectNoteProposalKind, project.ID)
		if errors.Is(err, ErrNotFound) {
			return current, false, nil
		}
		if err != nil {
			return current, false, err
		}
		if offer.ApprovedID != current.ID || offer.OfferedID != versionID || offer.ProjectRevision != project.Revision {
			return current, false, nil
		}
		project.CurrentVersionID = versionID
		current, ok, err = projectNoteCurrentVersion(r, project)
		if err != nil || !ok || current.ID != versionID {
			return current, false, err
		}
	}
	note, err := decode[ProjectNote](r, projectNoteKind, current.NoteID)
	if errors.Is(err, ErrNotFound) {
		return current, false, ErrUnavailable
	}
	if err != nil {
		return current, false, err
	}
	return current, note.ProjectID == project.ID && note.Revision == current.Revision, nil
}

func projectNoteLoadMember(r Repository, projectID string, actor int64) (ProjectNoteMember, error) {
	member, _, err := projectNoteMemberGrant(r, projectID, actor)
	return member, err
}

// The row timestamp follows re-invitations. JoinedAt preserves the first join.
func projectNoteMemberGrant(r Repository, projectID string, actor int64) (ProjectNoteMember, time.Time, error) {
	row, err := r.Get(projectNoteMemberKind, projectNoteMemberID(projectID, actor))
	if errors.Is(err, ErrNotFound) {
		return ProjectNoteMember{}, time.Time{}, fail(403, "仅受邀账号可访问")
	}
	if err != nil {
		return ProjectNoteMember{}, time.Time{}, err
	}
	var member ProjectNoteMember
	if err = json.Unmarshal(row.Payload, &member); err != nil {
		return ProjectNoteMember{}, time.Time{}, err
	}
	if member.ProjectID != projectID || member.ActorID != actor || !member.Active {
		return ProjectNoteMember{}, time.Time{}, fail(403, "仅受邀账号可访问")
	}
	return member, row.At, nil
}

func (s *Service) projectNoteManaged(r Repository, scope Scope, projectID string) (ProjectNoteProject, error) {
	project, err := projectNoteLoadProject(r, projectID)
	if err != nil {
		return project, err
	}
	return project, s.projectNoteDesigner(scope, project)
}

func projectNoteRequired[T any](r Repository, kind, id, message string) (T, error) {
	value, err := decode[T](r, kind, id)
	if errors.Is(err, ErrNotFound) {
		return value, fail(404, message)
	}
	return value, err
}

func (s *Service) projectNoteReadAccess(ctx context.Context, r Repository, project ProjectNoteProject, actor int64) (time.Time, error) {
	if actor <= 0 {
		return time.Time{}, fail(401, "请先登录")
	}
	if err := s.projectNoteGrant(ctx, r, project); err != nil {
		return time.Time{}, err
	}
	if actor == project.DesignerID {
		return project.CreatedAt, nil
	}
	_, since, err := projectNoteMemberGrant(r, project.ID, actor)
	return since, err
}

func projectNoteValidArea(area float64) bool {
	return !math.IsNaN(area) && !math.IsInf(area, 0) && area >= 0 && area <= 10000000
}

func projectNoteEditableStatus(status string) bool {
	return status == ProjectNoteProjectStatusInitial || status == ProjectNoteProjectStatusRevising
}

// These are server-side actions after authorization and, for owner actions,
// after checking the exact displayed version and current draft revision.
type projectStatusAction int

const (
	projectManage projectStatusAction = iota
	projectDraftChanged
	projectMemberFeedback
	projectOwnerAdjustment
	projectOwnerConfirmation
)

func projectStatusAllows(from, to string, action projectStatusAction) bool {
	editable := projectNoteEditableStatus(from)
	switch action {
	case projectManage:
		if !editable && from != ProjectNoteProjectStatusConfirmed && from != ProjectNoteProjectStatusArchived {
			return false
		}
		return from == to || to == ProjectNoteProjectStatusArchived ||
			editable && projectNoteEditableStatus(to) ||
			from == ProjectNoteProjectStatusArchived && to == ProjectNoteProjectStatusRevising
	case projectDraftChanged, projectMemberFeedback:
		return editable && to == ProjectNoteProjectStatusRevising
	case projectOwnerAdjustment:
		return (editable || from == ProjectNoteProjectStatusConfirmed) && to == ProjectNoteProjectStatusRevising
	case projectOwnerConfirmation:
		return (editable || from == ProjectNoteProjectStatusConfirmed) && to == ProjectNoteProjectStatusConfirmed
	}
	return false
}

// ProjectNoteProjectStatusArchived 归档态：一户一档的终态（仿真稿步骤⑥）。
// 任何状态可归档；归档后可取消归档回到修改中继续跟进。
const ProjectNoteProjectStatusArchived = "archived"

// projectNoteStage 甲第工作流阶段推导（纯函数，基于项目现有字段）：
// ①②由素材关联推断（批次5 挂档后回写），这里先按 版本/状态 推导 ③-⑥。
// 返回 stage（2-6）与下一步动作文案。
func projectNoteStage(p ProjectNoteProject) (int, string) {
	switch p.Status {
	case ProjectNoteProjectStatusArchived:
		return 6, "已归档"
	case ProjectNoteProjectStatusConfirmed:
		return 5, "等客户反馈，可先归档交流记录"
	}
	if p.CurrentVersionID != "" {
		return 4, "转发给客户，开始追踪"
	}
	return 2, "生成方案与设计说明"
}

func (s *Service) ProjectNoteCreateProject(ctx context.Context, scope Scope, input ProjectNoteProjectInput) (ProjectNoteProject, error) {
	var out ProjectNoteProject
	input.Name, input.Owner, input.CRMID = strings.TrimSpace(input.Name), strings.TrimSpace(input.Owner), strings.TrimSpace(input.CRMID)
	input.Location, input.Style = strings.TrimSpace(input.Location), strings.TrimSpace(input.Style)
	if err := s.authorized(scope); err != nil {
		return out, err
	}
	if !scope.Manage || !scope.Allows(input.Owner) || len(input.CRMID) > 128 {
		return out, fail(400, "私人项目名称或归属无效")
	}
	if err := projectNoteValidateMetadata(input.Name, input.Location, input.Style, input.BuildingArea, input.Floors); err != nil {
		return out, err
	}
	if input.OperationID != "" && !validID(input.OperationID) {
		return out, fail(400, "创建操作标识无效")
	}
	now := s.Now().UTC()
	out = ProjectNoteProject{
		ID: opaque(), Name: input.Name, Owner: input.Owner, CRMID: input.CRMID, CustomerRef: input.CustomerRef,
		Location: input.Location, BuildingArea: input.BuildingArea, Floors: input.Floors, Style: input.Style,
		Status: ProjectNoteProjectStatusInitial, DesignerID: scope.Actor, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}
	out.Stage, out.NextAction = projectNoteStage(out)
	err := s.transaction(ctx, func(r Repository) error {
		requestID := projectNoteCreationID(scope.Actor, input.Owner, input.OperationID)
		fingerprint := hash(string(marshal(input)))
		if requestID != "" {
			receipt, err := decode[projectNoteProjectCreation](r, projectNoteProjectCreationKind, requestID)
			if err == nil {
				if receipt.Fingerprint != fingerprint {
					return fail(409, "创建操作已用于其他项目资料")
				}
				current, err := s.projectNoteManaged(r, scope, receipt.Project.ID)
				if err != nil {
					return err
				}
				if current.Owner != input.Owner || receipt.Project.DesignerID != scope.Actor {
					return ErrUnavailable
				}
				out = receipt.Project
				return nil
			} else if !errors.Is(err, ErrNotFound) {
				return err
			}
		}
		row := projectNoteRecord(projectNoteProjectKind, out.ID, out.Owner, now, out, projectNoteActorKey(scope.Actor), "", out.ID, "")
		if err := r.Insert(row); err != nil {
			return err
		}
		if requestID == "" {
			return nil
		}
		return r.Insert(projectNoteRecord(projectNoteProjectCreationKind, requestID, out.Owner, now,
			projectNoteProjectCreation{Fingerprint: fingerprint, Project: out}, projectNoteActorKey(scope.Actor), out.ID, out.ID, ""))
	})
	return out, err
}

func (s *Service) ProjectNoteUpdateProject(ctx context.Context, scope Scope, projectID string, input ProjectNoteProjectUpdate) (ProjectNoteProject, error) {
	var out ProjectNoteProject
	err := s.transaction(ctx, func(r Repository) error {
		project, err := s.projectNoteManaged(r, scope, projectID)
		if err != nil {
			return err
		}
		if project.Revision != input.ExpectedRevision {
			return fail(409, "项目资料已更新，请重新读取")
		}
		if input.Name != nil {
			project.Name = strings.TrimSpace(*input.Name)
		}
		if input.CustomerRef != nil {
			project.CustomerRef = strings.TrimSpace(*input.CustomerRef)
		}
		if input.Location != nil {
			project.Location = strings.TrimSpace(*input.Location)
		}
		if input.BuildingArea != nil {
			project.BuildingArea = *input.BuildingArea
		}
		if input.Floors != nil {
			project.Floors = *input.Floors
		}
		if input.Style != nil {
			project.Style = strings.TrimSpace(*input.Style)
		}
		if input.Status != nil {
			target := strings.TrimSpace(*input.Status)
			if !projectStatusAllows(project.Status, target, projectManage) {
				return fail(400, "项目状态无效。已确认方案须由指定业主提出调整，已归档项目请先取消归档")
			}
			project.Status = target
		}
		if err = projectNoteValidateMetadata(project.Name, project.Location, project.Style, project.BuildingArea, project.Floors); err != nil {
			return err
		}
		project.Revision++
		project.UpdatedAt = s.Now().UTC()
		out = projectNoteNormalizeProject(project)
		return r.Put(projectNoteRecord(projectNoteProjectKind, project.ID, project.Owner, project.UpdatedAt, project, projectNoteActorKey(project.DesignerID), "", project.ID, ""))
	})
	return out, err
}

func (s *Service) ProjectNoteListProjects(ctx context.Context, scope Scope, limit int, cursor string, statusFilter string) (ProjectNoteProjectPage, error) {
	return s.ProjectNoteListProjectsQuery(ctx, scope, ProjectNoteProjectQuery{Limit: limit, Cursor: cursor, Status: statusFilter})
}

func projectNoteVersionPreviewMedia(version ProjectNoteVersion) *ProjectNotePreviewMedia {
	asset := Asset{}
	if version.Cover != nil && version.Cover.Kind == "image" && validID(version.Cover.ID) {
		asset = *version.Cover
	} else {
		for _, candidate := range version.Media {
			if candidate.Kind == "image" && validID(candidate.ID) {
				asset = candidate
				break
			}
		}
	}
	if asset.ID == "" {
		return nil
	}
	return &ProjectNotePreviewMedia{ID: asset.ID, Kind: "image", Width: asset.Width, Height: asset.Height}
}

func projectNoteAttachPreviewMedia(r Repository, scope Scope, projects []ProjectNoteProject) error {
	versionProjects := make(map[string][]int, len(projects))
	versionIDs := make([]string, 0, len(projects))
	for index := range projects {
		versionID := projects[index].CurrentVersionID
		if versionID == "" || !validID(versionID) {
			continue
		}
		if _, exists := versionProjects[versionID]; !exists {
			versionIDs = append(versionIDs, versionID)
		}
		versionProjects[versionID] = append(versionProjects[versionID], index)
	}
	if len(versionIDs) == 0 {
		return projectNoteAttachDraftPreviewMedia(r, scope, projects)
	}
	rows, err := pageRecords(r, projectNoteVersionKind, RecordQuery{
		Owners: scope.Owners, IDs: versionIDs, Limit: len(versionIDs),
	})
	if err != nil {
		return err
	}
	for _, row := range rows {
		indexes := versionProjects[row.ID]
		if len(indexes) == 0 {
			continue
		}
		var version ProjectNoteVersion
		if json.Unmarshal(row.Payload, &version) != nil || version.ID != row.ID {
			return ErrUnavailable
		}
		for _, index := range indexes {
			project := projects[index]
			if project.DesignerID != scope.Actor || !scope.Allows(project.Owner) || row.Owner != project.Owner || version.ProjectID != project.ID {
				continue
			}
			projects[index].PreviewMedia = projectNoteVersionPreviewMedia(version)
		}
	}
	return projectNoteAttachDraftPreviewMedia(r, scope, projects)
}

// Missing fixed-version covers can use a recently saved active draft in the
// designer list. Keep this lookup bounded even for projects with a long history.
func projectNoteAttachDraftPreviewMedia(r Repository, scope Scope, projects []ProjectNoteProject) error {
	projectIndexes := make(map[string]int, len(projects))
	var projectIDs []string
	for index, project := range projects {
		if project.PreviewMedia == nil && project.DesignerID == scope.Actor && scope.Allows(project.Owner) {
			projectIndexes[project.ID] = index
			projectIDs = append(projectIDs, project.ID)
		}
	}
	if len(projectIDs) == 0 {
		return nil
	}
	rows, err := pageRecords(r, projectNoteKind, RecordQuery{
		Owners: scope.Owners, Sessions: projectIDs, Descending: true, Limit: 150,
	})
	if err != nil {
		return err
	}
	type candidate struct {
		projectID string
		mediaIDs  []string
	}
	var candidates []candidate
	var assetIDs []string
	assetSeen := make(map[string]bool)
	projectCount := make(map[string]int)
	for _, row := range rows {
		index, ok := projectIndexes[row.Session]
		if !ok || row.Owner != projects[index].Owner || projectCount[row.Session] >= 3 {
			continue
		}
		var note ProjectNote
		if json.Unmarshal(row.Payload, &note) != nil || note.ID != row.ID || note.ProjectID != row.Session {
			continue
		}
		ids := append([]string{note.CoverID}, note.MediaIDs...)
		if len(ids) > 1 || note.CoverID != "" {
			projectCount[row.Session]++
			candidates = append(candidates, candidate{note.ProjectID, ids})
		}
		for _, id := range ids {
			if id != "" && !assetSeen[id] {
				assetIDs = append(assetIDs, id)
				assetSeen[id] = true
			}
		}
	}
	assets, err := projectNoteReadPreviewAssets(r, scope.Owners, assetIDs)
	if err != nil {
		return err
	}
	for _, candidate := range candidates {
		project := &projects[projectIndexes[candidate.projectID]]
		if project.PreviewMedia != nil {
			continue
		}
		for _, id := range candidate.mediaIDs {
			media := assets[id]
			if media.ProjectID == project.ID && media.Owner == project.Owner && media.Asset.Kind == "image" {
				project.PreviewMedia = &ProjectNotePreviewMedia{ID: id, Kind: "image", Width: media.Asset.Width, Height: media.Asset.Height}
				break
			}
		}
	}
	return nil
}

func (s *Service) ProjectNoteGetProject(ctx context.Context, scope Scope, projectID string) (ProjectNoteProject, error) {
	var out ProjectNoteProject
	err := s.readTransaction(ctx, func(r Repository) error {
		project, err := projectNoteLoadProject(r, projectID)
		if err != nil {
			return err
		}
		if err = s.projectNoteDesigner(scope, project); err != nil {
			return err
		}
		out = project
		return nil
	})
	return out, err
}

func projectNoteDetailRows(r Repository, kind, projectID string) ([]Record, bool, error) {
	rows, err := pageRecords(r, kind, RecordQuery{Sessions: []string{projectID}, Descending: true, Limit: 51})
	if err != nil {
		return nil, false, err
	}
	truncated := len(rows) > 50
	if truncated {
		rows = rows[:50]
	}
	return rows, truncated, nil
}

// Batch metadata lookups keep project detail bounded when several notes have many attachments.
func projectNoteReadPreviewAssets(r Repository, owners, ids []string) (map[string]ProjectNoteMedia, error) {
	const batchSize = 200
	assets := make(map[string]ProjectNoteMedia, len(ids))
	for start := 0; start < len(ids); start += batchSize {
		batch := ids[start:min(start+batchSize, len(ids))]
		rows, err := scopedRecords(r, projectNoteMediaKind, RecordQuery{Owners: owners, IDs: batch, Limit: len(batch)})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			var stored ProjectNoteMedia
			if json.Unmarshal(row.Payload, &stored) != nil || stored.ProjectID == "" || stored.Owner != row.Owner || stored.Asset.ID != row.ID {
				continue
			}
			stored.Asset.URL = ""
			assets[row.ID] = stored
		}
	}
	return assets, nil
}

func projectNoteAttachDraftAssets(r Repository, project ProjectNoteProject, notes []ProjectNote) error {
	seen := make(map[string]bool)
	var mediaIDs []string
	for _, note := range notes {
		for _, id := range append([]string{note.CoverID}, note.MediaIDs...) {
			if id != "" && !seen[id] {
				mediaIDs = append(mediaIDs, id)
				seen[id] = true
			}
		}
	}
	assets, err := projectNoteReadPreviewAssets(r, []string{project.Owner}, mediaIDs)
	if err != nil {
		return err
	}
	for index := range notes {
		note := &notes[index]
		note.Media = nil
		seen := make(map[string]bool)
		for _, id := range append([]string{note.CoverID}, note.MediaIDs...) {
			if media, found := assets[id]; found && media.ProjectID == project.ID && media.Owner == project.Owner && !seen[id] {
				note.Media = append(note.Media, media.Asset)
				seen[id] = true
			}
		}
	}
	return nil
}

// ProjectNoteGetProjectDetail is the bounded restore payload for the designer
// workspace. Frozen version bodies stay behind the exact share/member check.
func (s *Service) ProjectNoteGetProjectDetail(ctx context.Context, scope Scope, projectID string) (ProjectNoteProjectDetail, error) {
	out := ProjectNoteProjectDetail{
		Members:       []ProjectNoteMember{},
		Notes:         []ProjectNote{},
		Versions:      []ProjectNoteVersionSummary{},
		Shares:        []ProjectNoteShare{},
		Feedbacks:     []ProjectNoteFeedback{},
		Resolutions:   []ProjectNoteFeedbackResolution{},
		Confirmations: []ProjectNoteConfirmation{},
	}
	err := s.readQueryTransaction(ctx, func(r Repository) error {
		project, err := s.projectNoteManaged(r, scope, projectID)
		if err != nil {
			return err
		}
		out.Project = project
		counts, err := projectNoteCountsFor(r, project.Owner, project.ID)
		if err != nil {
			return err
		}
		out.PackageDeliveryCount, out.UnresolvedFeedbackCount, out.ActiveMemberCount = counts.Deliveries, counts.Feedbacks, counts.Members
		if rows, truncated, err := projectNoteDetailRows(r, projectNoteMemberKind, projectID); err != nil {
			return err
		} else {
			out.Truncated.Members = truncated
			for _, row := range rows {
				var value ProjectNoteMember
				if json.Unmarshal(row.Payload, &value) != nil {
					return ErrUnavailable
				}
				out.Members = append(out.Members, value)
			}
		}
		if rows, truncated, err := projectNoteDetailRows(r, projectNoteKind, projectID); err != nil {
			return err
		} else {
			out.Truncated.Notes = truncated
			for _, row := range rows {
				var note ProjectNote
				if json.Unmarshal(row.Payload, &note) != nil {
					return ErrUnavailable
				}
				out.Notes = append(out.Notes, note)
			}
			if err := projectNoteAttachDraftAssets(r, project, out.Notes); err != nil {
				return err
			}
		}
		if rows, truncated, err := projectNoteDetailRows(r, projectNoteVersionKind, projectID); err != nil {
			return err
		} else {
			out.Truncated.Versions = truncated
			for _, row := range rows {
				var value ProjectNoteVersion
				if json.Unmarshal(row.Payload, &value) != nil {
					return ErrUnavailable
				}
				mediaCount := len(value.Media)
				if value.Cover != nil {
					mediaCount++
				}
				out.Versions = append(out.Versions, ProjectNoteVersionSummary{ID: value.ID, NoteID: value.NoteID, Revision: value.Revision, Title: value.Title, FrozenAt: value.FrozenAt, MediaCount: mediaCount})
			}
		}
		if rows, truncated, err := projectNoteDetailRows(r, projectNoteShareKind, projectID); err != nil {
			return err
		} else {
			out.Truncated.Shares = truncated
			for _, row := range rows {
				var value projectNoteShareRecord
				if json.Unmarshal(row.Payload, &value) != nil || value.ID == "" {
					return ErrUnavailable
				}
				value.Token, value.Replayed = "", false
				out.Shares = append(out.Shares, value.ProjectNoteShare)
			}
		}
		if rows, truncated, err := projectNoteDetailRows(r, projectNoteFeedbackKind, projectID); err != nil {
			return err
		} else {
			out.Truncated.Feedbacks = truncated
			for _, row := range rows {
				var value ProjectNoteFeedback
				if json.Unmarshal(row.Payload, &value) != nil {
					return ErrUnavailable
				}
				out.Feedbacks = append(out.Feedbacks, value)
			}
		}
		if rows, truncated, err := projectNoteDetailRows(r, projectNoteFeedbackResolutionKind, projectID); err != nil {
			return err
		} else {
			out.Truncated.Resolutions = truncated
			for _, row := range rows {
				var value ProjectNoteFeedbackResolution
				if json.Unmarshal(row.Payload, &value) != nil {
					return ErrUnavailable
				}
				out.Resolutions = append(out.Resolutions, value)
			}
		}
		if rows, truncated, err := projectNoteDetailRows(r, projectNoteConfirmKind, projectID); err != nil {
			return err
		} else {
			out.Truncated.Confirmations = truncated
			for _, row := range rows {
				var value ProjectNoteConfirmation
				if json.Unmarshal(row.Payload, &value) != nil {
					return ErrUnavailable
				}
				out.Confirmations = append(out.Confirmations, value)
			}
		}
		return nil
	})
	return out, err
}

func (s *Service) ProjectNoteInviteMember(ctx context.Context, scope Scope, projectID string, actor int64) (ProjectNoteMember, error) {
	var out ProjectNoteMember
	if actor <= 0 {
		return out, fail(400, "受邀账号无效")
	}
	err := s.transaction(ctx, func(r Repository) error {
		project, err := s.projectNoteManaged(r, scope, projectID)
		if err != nil {
			return err
		}
		out, err = s.projectNoteInviteMemberIn(r, project, actor)
		return err
	})
	return out, err
}

func (s *Service) projectNoteInviteMemberIn(r Repository, project ProjectNoteProject, actor int64) (ProjectNoteMember, error) {
	return s.projectNoteJoinMemberIn(r, project, actor, project.DesignerID, "")
}

// projectNoteJoinMemberIn 建立成员关系并记录归因：邀请人、来源邀请、加入时间。
func (s *Service) projectNoteJoinMemberIn(r Repository, project ProjectNoteProject, actor, inviterID int64, invitationID string) (ProjectNoteMember, error) {
	now := s.Now().UTC()
	id := projectNoteMemberID(project.ID, actor)
	if old, err := decode[ProjectNoteMember](r, projectNoteMemberKind, id); err == nil {
		old.Active, old.RevokedAt = true, time.Time{}
		if inviterID > 0 {
			old.InviterID = inviterID
		}
		if invitationID != "" {
			old.InvitationID = invitationID
		}
		if old.JoinedAt.IsZero() {
			old.JoinedAt = now
		}
		return old, r.Put(projectNoteRecord(projectNoteMemberKind, id, project.Owner, now, old, projectNoteActorKey(actor), project.ID, project.ID, ""))
	} else if !errors.Is(err, ErrNotFound) {
		return ProjectNoteMember{}, err
	}
	member := ProjectNoteMember{ID: id, ProjectID: project.ID, ActorID: actor, Active: true, InvitedAt: now, InviterID: inviterID, InvitationID: invitationID, JoinedAt: now}
	return member, r.Insert(projectNoteRecord(projectNoteMemberKind, id, project.Owner, now, member, projectNoteActorKey(actor), project.ID, project.ID, ""))
}

func (s *Service) ProjectNoteRevokeMember(ctx context.Context, scope Scope, projectID string, actor int64) error {
	return s.transaction(ctx, func(r Repository) error {
		project, err := s.projectNoteManaged(r, scope, projectID)
		if err != nil {
			return err
		}
		id := projectNoteMemberID(projectID, actor)
		member, err := projectNoteRequired[ProjectNoteMember](r, projectNoteMemberKind, id, "项目成员不存在")
		if err != nil {
			return err
		}
		member.Active, member.RevokedAt = false, s.Now().UTC()
		if err = r.Put(projectNoteRecord(projectNoteMemberKind, id, project.Owner, member.RevokedAt, member, projectNoteActorKey(actor), projectID, projectID, "")); err != nil {
			return err
		}
		if project.ConfirmerID == actor {
			project.ConfirmerID = 0
			project.Revision++
			project.UpdatedAt = member.RevokedAt
			return r.Put(projectNoteRecord(projectNoteProjectKind, project.ID, project.Owner, project.UpdatedAt, project, projectNoteActorKey(project.DesignerID), "", project.ID, ""))
		}
		return nil
	})
}

func (s *Service) ProjectNoteSetConfirmer(ctx context.Context, scope Scope, projectID string, actor int64) error {
	return s.transaction(ctx, func(r Repository) error {
		project, err := s.projectNoteManaged(r, scope, projectID)
		if err != nil {
			return err
		}
		if _, err = projectNoteLoadMember(r, projectID, actor); err != nil {
			return fail(400, "确认人必须是有效项目成员")
		}
		if project.ConfirmerID == actor {
			return nil
		}
		project.ConfirmerID, project.UpdatedAt = actor, s.Now().UTC()
		project.Revision++
		return r.Put(projectNoteRecord(projectNoteProjectKind, project.ID, project.Owner, project.UpdatedAt, project, projectNoteActorKey(project.DesignerID), "", project.ID, ""))
	})
}

func (s *Service) projectNoteValidateDraft(scope Scope, owner string, draft ProjectNoteDraft) (ProjectNoteDraft, error) {
	validated, err := s.validateDraft(scope, Draft{Title: draft.Title, Body: draft.Body, BodyFormat: draft.BodyFormat, Rights: "own", Owner: owner, CoverID: draft.CoverID, MediaIDs: draft.MediaIDs})
	if err != nil {
		return draft, err
	}
	if validated.BodyFormat == "article_v2" && len(draft.MediaIDs) > 0 {
		attachments := make([]string, 0, len(draft.MediaIDs))
		seen := map[string]bool{}
		for _, id := range draft.MediaIDs {
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			attachments = append(attachments, id)
		}
		validated.MediaIDs = attachments
	}
	draft.Title, draft.Body, draft.BodyFormat = strings.TrimSpace(validated.Title), validated.Body, validated.BodyFormat
	draft.CoverID, draft.MediaIDs = validated.CoverID, append([]string(nil), validated.MediaIDs...)
	return draft, nil
}

func (s *Service) ProjectNoteCreateNote(ctx context.Context, scope Scope, projectID string, draft ProjectNoteDraft) (ProjectNote, error) {
	var out ProjectNote
	if draft.OperationID != "" && !validID(draft.OperationID) {
		return out, fail(400, "创建操作标识无效")
	}
	err := s.transaction(ctx, func(r Repository) error {
		project, err := s.projectNoteManaged(r, scope, projectID)
		if err != nil {
			return err
		}
		draft, err = s.projectNoteValidateDraft(scope, project.Owner, draft)
		if err != nil {
			return err
		}
		requestID := projectNoteCreationID(scope.Actor, project.ID, draft.OperationID)
		fingerprint := hash(string(marshal(draft)))
		if requestID != "" {
			receipt, err := decode[projectNoteCreation](r, projectNoteCreationKind, requestID)
			if err == nil {
				if receipt.Fingerprint != fingerprint {
					return fail(409, "创建操作已用于其他笔记内容")
				}
				if receipt.Note.ProjectID != project.ID {
					return ErrUnavailable
				}
				current, err := projectNoteRequired[ProjectNote](r, projectNoteKind, receipt.Note.ID, "项目笔记不存在")
				if err != nil {
					return err
				}
				if current.ProjectID != project.ID {
					return ErrUnavailable
				}
				if err = projectNoteRequireActive(r, current.ID); err != nil {
					return err
				}
				out = receipt.Note
				return nil
			} else if !errors.Is(err, ErrNotFound) {
				return err
			}
		}
		if _, _, err = projectNoteSnapshotAssets(r, project.ID, project.Owner, draft); err != nil {
			return err
		}
		now := s.Now().UTC()
		out = ProjectNote{ID: opaque(), ProjectID: projectID, Revision: 1, Title: draft.Title, Body: draft.Body, BodyFormat: draft.BodyFormat, CoverID: draft.CoverID, MediaIDs: draft.MediaIDs, CreatedAt: now, UpdatedAt: now}
		if err := r.Insert(projectNoteRecord(projectNoteKind, out.ID, project.Owner, now, out, projectNoteActorKey(project.DesignerID), projectID, projectID, "")); err != nil {
			return err
		}
		if requestID == "" {
			return nil
		}
		return r.Insert(projectNoteRecord(projectNoteCreationKind, requestID, project.Owner, now,
			projectNoteCreation{Fingerprint: fingerprint, Note: out}, projectNoteActorKey(scope.Actor), project.ID, project.ID, ""))
	})
	return out, err
}

func (s *Service) ProjectNoteSaveNote(ctx context.Context, scope Scope, noteID string, draft ProjectNoteDraft, expectedRevision int) (ProjectNote, error) {
	var out ProjectNote
	err := s.transaction(ctx, func(r Repository) error {
		note, err := projectNoteRequired[ProjectNote](r, projectNoteKind, noteID, "项目笔记不存在")
		if err != nil {
			return err
		}
		project, err := s.projectNoteManaged(r, scope, note.ProjectID)
		if err != nil {
			return err
		}
		if err = projectNoteRequireActive(r, note.ID); err != nil {
			return err
		}
		if note.Revision != expectedRevision {
			return fail(409, "项目笔记已更新，请重新读取")
		}
		draft, err = s.projectNoteValidateDraft(scope, project.Owner, draft)
		if err != nil {
			return err
		}
		if _, _, err = projectNoteSnapshotAssets(r, project.ID, project.Owner, draft); err != nil {
			return err
		}
		current, hasCurrent, err := projectNoteCurrentVersion(r, project)
		if err != nil {
			return err
		}
		note.Revision++
		note.Title, note.Body, note.BodyFormat = draft.Title, draft.Body, draft.BodyFormat
		note.CoverID, note.MediaIDs, note.UpdatedAt = draft.CoverID, draft.MediaIDs, s.Now().UTC()
		out = note
		if err = r.Put(projectNoteRecord(projectNoteKind, note.ID, project.Owner, note.UpdatedAt, note, projectNoteActorKey(project.DesignerID), project.ID, project.ID, "")); err != nil {
			return err
		}
		if !hasCurrent || current.NoteID != note.ID {
			hasLiveShare, err := projectNoteHasActiveLiveShare(r, project, note.ID, s.Now())
			if err != nil {
				return err
			}
			if hasLiveShare {
				_, err = s.projectNoteLiveFreezeVersionIn(r, project, note.ID, note.Revision)
				return err
			}
			return nil
		}
		hasLiveShare, err := projectNoteHasActiveLiveShare(r, project, note.ID, s.Now())
		if err != nil {
			return err
		}
		if !hasLiveShare {
			if !projectStatusAllows(project.Status, ProjectNoteProjectStatusRevising, projectDraftChanged) {
				return nil
			}
			project.CurrentVersionID = current.ID
			project.Status = ProjectNoteProjectStatusRevising
			project.Revision++
			project.UpdatedAt = note.UpdatedAt
			if err = r.Put(projectNoteRecord(projectNoteProjectKind, project.ID, project.Owner, project.UpdatedAt, project, projectNoteActorKey(project.DesignerID), "", project.ID, "")); err != nil {
				return err
			}
			return nil
		}
		_, err = s.projectNoteLiveFreezeVersionIn(r, project, note.ID, note.Revision)
		return err
	})
	return out, err
}

func projectNoteSnapshotAssets(r Repository, projectID, owner string, draft ProjectNoteDraft) (*Asset, []Asset, error) {
	refs := map[string]string{}
	if draft.BodyFormat == "article_v2" {
		var err error
		refs, err = articleMediaReferences(draft.Body)
		if err != nil {
			return nil, nil, err
		}
	}
	ids := append(append([]string(nil), draft.MediaIDs...), draft.CoverID)
	seen := map[string]bool{}
	media := []Asset{}
	var cover *Asset
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		row, err := r.Get(projectNoteMediaKind, id)
		if errors.Is(err, ErrNotFound) || err == nil && row.Owner != owner {
			return nil, nil, fail(404, "媒体不可访问")
		}
		if err != nil {
			return nil, nil, err
		}
		var privateMedia ProjectNoteMedia
		if json.Unmarshal(row.Payload, &privateMedia) != nil {
			return nil, nil, ErrUnavailable
		}
		if privateMedia.ProjectID != projectID || privateMedia.Owner != owner {
			return nil, nil, fail(404, "媒体不可访问")
		}
		asset := privateMedia.Asset
		if id == draft.CoverID {
			if asset.Kind != "image" {
				return nil, nil, fail(400, "封面必须是图片")
			}
			copy := asset
			cover = &copy
		}
		if expected := refs[id]; expected != "" && expected != asset.Kind {
			return nil, nil, fail(400, "原排版正文媒体类型与授权文件不符")
		}
		media = append(media, asset)
	}
	return cover, media, nil
}

func projectNoteBuildVersionSnapshot(r Repository, project ProjectNoteProject, noteID string, expectedRevision int, now time.Time) (ProjectNoteVersion, error) {
	note, err := projectNoteRequired[ProjectNote](r, projectNoteKind, noteID, "项目笔记不存在")
	if err != nil {
		return ProjectNoteVersion{}, err
	}
	if err = projectNoteRequireActive(r, note.ID); err != nil {
		return ProjectNoteVersion{}, err
	}
	if note.Revision != expectedRevision {
		return ProjectNoteVersion{}, fail(409, "项目笔记已更新，请重新读取")
	}
	// 没有视频的视频草稿可以保存，但不能冻结成版本：版本是发给客户的东西，和内容创作的规则一样。
	if incompleteVideoDraft(note.Body, note.BodyFormat) {
		return ProjectNoteVersion{}, fail(400, "视频还没有上传，添加视频后才能发送")
	}
	cover, media, err := projectNoteSnapshotAssets(r, project.ID, project.Owner, ProjectNoteDraft{Body: note.Body, BodyFormat: note.BodyFormat, CoverID: note.CoverID, MediaIDs: note.MediaIDs})
	if err != nil {
		return ProjectNoteVersion{}, err
	}
	out := ProjectNoteVersion{
		ID: opaque(), ProjectID: project.ID, NoteID: note.ID, Revision: note.Revision,
		Title: note.Title, Body: note.Body, BodyFormat: note.BodyFormat,
		ProjectSnapshot: ProjectNoteProjectSnapshot{
			Name: project.Name, Location: project.Location, BuildingArea: project.BuildingArea,
			Floors: project.Floors, Style: project.Style, Revision: project.Revision,
		},
		Cover: cover, Media: media, FrozenAt: now,
	}
	return out, nil
}

func (s *Service) projectNoteVersionSnapshot(r Repository, project ProjectNoteProject, noteID string, expectedRevision int) (ProjectNoteVersion, ProjectNoteProject, ProjectNote, error) {
	note, err := projectNoteRequired[ProjectNote](r, projectNoteKind, noteID, "项目笔记不存在")
	if err != nil {
		return ProjectNoteVersion{}, project, ProjectNote{}, err
	}
	out, err := projectNoteBuildVersionSnapshot(r, project, noteID, expectedRevision, s.Now().UTC())
	if err != nil {
		return ProjectNoteVersion{}, project, note, err
	}
	return out, project, note, nil
}

func (s *Service) projectNoteInsertVersion(r Repository, project ProjectNoteProject, version ProjectNoteVersion) error {
	return r.Insert(projectNoteRecord(projectNoteVersionKind, version.ID, project.Owner, version.FrozenAt, version, projectNoteActorKey(project.DesignerID), project.ID, version.NoteID, ""))
}

func (s *Service) projectNoteLiveFreezeVersionIn(r Repository, project ProjectNoteProject, noteID string, expectedRevision int) (ProjectNoteVersion, error) {
	out, project, _, err := s.projectNoteVersionSnapshot(r, project, noteID, expectedRevision)
	if err != nil {
		return ProjectNoteVersion{}, err
	}
	now := s.Now().UTC()
	if err = projectNoteRequireLiveShareQuota(r, project, now); err != nil {
		return ProjectNoteVersion{}, err
	}
	if err = s.projectNoteInsertVersion(r, project, out); err != nil {
		return ProjectNoteVersion{}, err
	}
	if s.projectNoteLiveSharingEnabled() {
		if err = projectNoteAdvanceLiveLinks(r, project, out, now); err != nil {
			return ProjectNoteVersion{}, err
		}
	}
	return out, nil
}

func (s *Service) projectNoteFreezeVersionIn(r Repository, scope Scope, noteID string, expectedRevision int) (ProjectNoteVersion, error) {
	note, err := projectNoteRequired[ProjectNote](r, projectNoteKind, noteID, "项目笔记不存在")
	if err != nil {
		return ProjectNoteVersion{}, err
	}
	project, err := s.projectNoteManaged(r, scope, note.ProjectID)
	if err != nil {
		return ProjectNoteVersion{}, err
	}
	out, project, note, err := s.projectNoteVersionSnapshot(r, project, noteID, expectedRevision)
	if err != nil {
		return ProjectNoteVersion{}, err
	}
	now := out.FrozenAt
	if err = projectNoteRequireLiveShareQuota(r, project, now); err != nil {
		return ProjectNoteVersion{}, err
	}
	if err = s.projectNoteInsertVersion(r, project, out); err != nil {
		return ProjectNoteVersion{}, err
	}
	if s.projectNoteLiveSharingEnabled() {
		if err = projectNoteAdvanceLiveLinks(r, project, out, now); err != nil {
			return out, err
		}
	}
	if project.Status == ProjectNoteProjectStatusConfirmed {
		offer := projectNoteProposal{ApprovedID: project.CurrentVersionID, OfferedID: out.ID, ProjectRevision: project.Revision}
		err := r.Put(projectNoteRecord(projectNoteProposalKind, project.ID, project.Owner, now, offer, projectNoteActorKey(project.DesignerID), project.ID, out.ID, ""))
		return out, err
	}
	// Archived versions remain readable but cannot change project state.
	if !projectStatusAllows(project.Status, ProjectNoteProjectStatusRevising, projectDraftChanged) {
		return out, nil
	}
	project.CurrentVersionID = out.ID
	project.Status = ProjectNoteProjectStatusRevising
	project.Revision++
	project.UpdatedAt = now
	if err = r.Put(projectNoteRecord(projectNoteProjectKind, project.ID, project.Owner, now, project, projectNoteActorKey(project.DesignerID), "", project.ID, "")); err != nil {
		return out, err
	}
	return out, nil
}

func (s *Service) ProjectNoteFreezeVersion(ctx context.Context, scope Scope, noteID string, expectedRevision int) (ProjectNoteVersion, error) {
	var out ProjectNoteVersion
	err := s.transaction(ctx, func(r Repository) error {
		var err error
		out, err = s.projectNoteFreezeVersionIn(r, scope, noteID, expectedRevision)
		return err
	})
	return out, err
}

func (s *Service) ProjectNoteCreateShare(ctx context.Context, scope Scope, versionID string, expiry time.Time, key string) (ProjectNoteShare, error) {
	return s.projectNoteCreateShare(ctx, scope, versionID, expiry, key, false)
}

func (s *Service) ProjectNoteCreateLiveShare(ctx context.Context, scope Scope, versionID string, expiry time.Time, key string) (ProjectNoteShare, error) {
	if err := s.projectNoteRequireLiveSharingEnabled(); err != nil {
		return ProjectNoteShare{}, err
	}
	return s.projectNoteCreateShare(ctx, scope, versionID, expiry, key, true)
}

func (s *Service) projectNoteCreateShare(ctx context.Context, scope Scope, versionID string, expiry time.Time, key string, live bool) (ProjectNoteShare, error) {
	var out ProjectNoteShare
	if !validID(key) || !expiry.After(s.Now()) {
		return out, fail(400, "分享有效期或幂等标识无效")
	}
	err := s.transaction(ctx, func(r Repository) error {
		version, err := projectNoteRequired[ProjectNoteVersion](r, projectNoteVersionKind, versionID, "项目笔记版本不存在")
		if err != nil {
			return err
		}
		project, err := s.projectNoteManaged(r, scope, version.ProjectID)
		if err != nil {
			return err
		}
		requestID := "request:" + hash(fmt.Sprintf("%d:%s:%s", scope.Actor, versionID, key))
		if request, readErr := decode[projectNoteShareRequest](r, projectNoteShareKind, requestID); readErr == nil {
			record, getErr := decode[projectNoteShareRecord](r, projectNoteShareKind, request.ShareRecordID)
			if getErr != nil {
				return getErr
			}
			requestMode := request.Mode
			if requestMode == "" {
				requestMode = projectNoteShareModeName(record.Live)
			}
			if request.VersionID != versionID || requestMode != projectNoteShareModeName(live) || !request.ExpiresAt.Equal(expiry.UTC()) {
				return fail(409, "分享幂等标识已用于其他请求")
			}
			out = record.ProjectNoteShare
			out.Replayed = true
			return nil
		} else if !errors.Is(readErr, ErrNotFound) {
			return readErr
		}
		if err = projectNoteRequireActive(r, version.NoteID); err != nil {
			return err
		}
		if live {
			if err = projectNoteRequireLiveShareQuota(r, project, s.Now()); err != nil {
				return err
			}
		}
		token, now := opaque(), s.Now().UTC()
		recordID := hash(token)
		stored := projectNoteShareRecord{ProjectNoteShare: ProjectNoteShare{ID: opaque(), ProjectID: project.ID, VersionID: version.ID, NoteID: version.NoteID, Live: live, SharerID: scope.Actor, ExpiresAt: expiry.UTC(), CreatedAt: now}, TokenHash: recordID}
		if err = r.Insert(projectNoteRecord(projectNoteShareKind, recordID, project.Owner, now, stored, projectNoteActorKey(scope.Actor), project.ID, version.ID, stored.ID)); err != nil {
			return err
		}
		if err = r.Insert(projectNoteRecord(projectNoteShareKind, requestID, project.Owner, now, projectNoteShareRequest{ShareRecordID: recordID, VersionID: versionID, Mode: projectNoteShareModeName(live), ExpiresAt: expiry.UTC()}, projectNoteActorKey(scope.Actor), "", version.ID, "")); err != nil {
			return err
		}
		if live {
			liveVersionID, err := projectNoteLiveVersionIDAtShareCreation(r, project, version)
			if err != nil {
				return err
			}
			if err = projectNoteInsertLiveLink(r, project, stored.ProjectNoteShare, now, liveVersionID); err != nil {
				return err
			}
		}
		out = stored.ProjectNoteShare
		out.Token = token
		return nil
	})
	return out, err
}

func projectNoteShareByID(r Repository, owner, shareID string) (Record, projectNoteShareRecord, error) {
	rows, err := pageRecords(r, projectNoteShareKind, RecordQuery{Owners: []string{owner}, Shares: []string{shareID}, Limit: 2})
	if err != nil {
		return Record{}, projectNoteShareRecord{}, err
	}
	if len(rows) != 1 {
		return Record{}, projectNoteShareRecord{}, fail(404, "分享不存在")
	}
	var share projectNoteShareRecord
	if json.Unmarshal(rows[0].Payload, &share) != nil || share.ID != shareID {
		return Record{}, share, ErrUnavailable
	}
	return rows[0], share, nil
}

func projectNoteResolveLegacyShareNote(r Repository, project ProjectNoteProject, share ProjectNoteShare) (string, error) {
	if share.NoteID != "" || share.Live {
		return share.NoteID, nil
	}
	var version ProjectNoteVersion
	if err := projectNoteRequiredVersion(r, project, share.VersionID, &version); err != nil {
		return "", err
	}
	return version.NoteID, nil
}

func projectNoteShareModeName(live bool) string {
	if live {
		return "live"
	}
	return "fixed"
}

func (s *Service) ProjectNoteRevokeShare(ctx context.Context, scope Scope, shareID string) error {
	if err := s.authorized(scope); err != nil {
		return err
	}
	return s.transaction(ctx, func(r Repository) error {
		for _, owner := range scope.Owners {
			row, share, err := projectNoteShareByID(r, owner, shareID)
			if err != nil {
				var missing *Error
				if errors.As(err, &missing) && missing.Status == 404 {
					continue
				}
				return err
			}
			project, err := s.projectNoteManaged(r, scope, share.ProjectID)
			if err != nil {
				return err
			}
			if err = r.Remove(projectNoteLiveLinkKind, projectNoteLiveLinkID(share.NoteID, share.ID)); err != nil && !errors.Is(err, ErrNotFound) {
				return err
			}
			share.Revoked = true
			return r.Put(projectNoteRecord(projectNoteShareKind, row.ID, project.Owner, s.Now().UTC(), share, row.Visitor, row.Session, row.Content, row.Share))
		}
		return fail(404, "分享不存在")
	})
}

func (s *Service) projectNoteReadShareIn(ctx context.Context, r Repository, token string, actor int64) (ProjectNoteShareView, projectNoteShareRecord, error) {
	var out ProjectNoteShareView
	if !validID(token) {
		return out, projectNoteShareRecord{}, fail(404, "分享不存在或已失效")
	}
	share, err := decode[projectNoteShareRecord](r, projectNoteShareKind, hash(token))
	if errors.Is(err, ErrNotFound) {
		return out, share, fail(404, "分享不存在或已失效")
	}
	if err != nil {
		return out, share, err
	}
	if share.TokenHash != hash(token) || share.Revoked || !s.Now().Before(share.ExpiresAt) {
		return out, share, fail(404, "分享不存在或已失效")
	}
	project, err := projectNoteLoadProject(r, share.ProjectID)
	if err != nil {
		return out, share, err
	}
	// 方案分享链接本身就是访问凭据：登录用户拿到有效链接即可查看，无需项目成员身份或审批。
	if actor <= 0 {
		return out, share, fail(401, "请先登录")
	}
	if err = s.projectNoteGrant(ctx, r, project); err != nil {
		return out, share, err
	}
	var version ProjectNoteVersion
	if share.NoteID == "" && !share.Live {
		share.NoteID, err = projectNoteResolveLegacyShareNote(r, project, share.ProjectNoteShare)
		if err != nil {
			return out, share, err
		}
	}
	liveEnabled := s.projectNoteLiveSharingEnabled()
	if share.Live {
		if err = projectNoteRequireActive(r, share.NoteID); err != nil {
			return out, share, err
		}
		if liveEnabled {
			version, err = projectNoteLatestLiveVersion(r, project, share.ProjectNoteShare)
			if err != nil {
				return out, share, err
			}
		} else {
			if err = projectNoteRequiredVersion(r, project, share.VersionID, &version); err != nil {
				return out, share, err
			}
		}
	} else {
		if err = projectNoteRequiredVersion(r, project, share.VersionID, &version); err != nil {
			return out, share, err
		}
	}
	if version.ProjectID != project.ID || version.NoteID != share.NoteID || (!liveEnabled || !share.Live) && version.ID != share.VersionID {
		return out, share, ErrUnavailable
	}
	publicShare := share.ProjectNoteShare
	publicShare.Token = ""
	if !liveEnabled {
		publicShare.Live = false
	}
	out = ProjectNoteShareView{Project: project, Share: publicShare, Version: version}
	return out, share, nil
}

func (s *Service) ProjectNoteReadShare(ctx context.Context, token string, actor int64) (ProjectNoteShareView, error) {
	var out ProjectNoteShareView
	err := s.readQueryTransaction(ctx, func(r Repository) error {
		view, _, err := s.projectNoteReadShareIn(ctx, r, token, actor)
		if err != nil {
			return err
		}
		view.Feedbacks = []ProjectNoteFeedback{}
		view.Resolutions = []ProjectNoteFeedbackResolution{}
		rows, err := pageRecords(r, projectNoteFeedbackKind, RecordQuery{Content: view.Version.ID, Descending: true, Limit: 51})
		if err != nil {
			return err
		}
		if len(rows) > 50 {
			view.ActivityTruncated = true
			rows = rows[:50]
		}
		for _, row := range rows {
			var feedback ProjectNoteFeedback
			if json.Unmarshal(row.Payload, &feedback) != nil || feedback.VersionID != view.Version.ID {
				return ErrUnavailable
			}
			view.Feedbacks = append(view.Feedbacks, feedback.forReader())
		}
		rows, err = pageRecords(r, projectNoteFeedbackResolutionKind, RecordQuery{Content: view.Version.ID, Descending: true, Limit: 51})
		if err != nil {
			return err
		}
		if len(rows) > 50 {
			view.ActivityTruncated = true
			rows = rows[:50]
		}
		for _, row := range rows {
			var resolution ProjectNoteFeedbackResolution
			if json.Unmarshal(row.Payload, &resolution) != nil {
				return ErrUnavailable
			}
			view.Resolutions = append(view.Resolutions, resolution)
		}
		rows, err = pageRecords(r, projectNoteConfirmKind, RecordQuery{Content: view.Version.ID, Limit: 2})
		if err != nil {
			return err
		}
		if len(rows) > 1 {
			return ErrUnavailable
		}
		if len(rows) == 1 {
			var confirmation ProjectNoteConfirmation
			if json.Unmarshal(rows[0].Payload, &confirmation) != nil || confirmation.VersionID != view.Version.ID {
				return ErrUnavailable
			}
			view.Confirmation = &confirmation
		}
		if view.Confirmation == nil && view.Project.ConfirmerID == actor {
			if _, memberErr := projectNoteLoadMember(r, view.Project.ID, actor); memberErr == nil {
				view.CanConfirm = true
			}
		}
		if view.LikeCount, err = projectNoteLikeCount(r, view.Version.ID); err != nil {
			return err
		}
		if view.Liked, err = projectNoteLiked(r, view.Version.ID, actor); err != nil {
			return err
		}
		out = view
		return nil
	})
	return out, err
}

func projectNoteExpectedVersionID(expectedVersionID *string) (string, error) {
	if expectedVersionID == nil {
		return "", nil
	}
	if !validID(*expectedVersionID) {
		return "", fail(400, "展示版本标识无效")
	}
	return *expectedVersionID, nil
}

func ValidProjectNoteOperationID(value string) bool { return validID(value) }

func (s *Service) ProjectNoteOpenShare(ctx context.Context, token string, actor int64, eventID string) (ProjectNoteOpenFact, error) {
	return s.ProjectNoteOpenShareWithVersion(ctx, token, actor, eventID, nil)
}

func (s *Service) ProjectNoteOpenShareWithVersion(ctx context.Context, token string, actor int64, eventID string, expectedVersionID *string) (ProjectNoteOpenFact, error) {
	identity := &ProjectNoteInteractionIdentity{ActorID: actor, OperationID: eventID}
	return s.ProjectNoteOpenShareWithVersionAndIdentity(ctx, token, actor, eventID, expectedVersionID, identity)
}

func (s *Service) ProjectNoteOpenShareWithVersionAndIdentity(ctx context.Context, token string, actor int64, eventID string, expectedVersionID *string, identity *ProjectNoteInteractionIdentity) (ProjectNoteOpenFact, error) {
	var out ProjectNoteOpenFact
	if !validID(eventID) {
		return out, fail(400, "浏览事件标识无效")
	}
	displayedVersionID, err := projectNoteExpectedVersionID(expectedVersionID)
	if err != nil {
		return out, err
	}
	var operation ProjectNoteInteractionIdentity
	err = s.transaction(ctx, func(r Repository) error {
		view, stored, err := s.projectNoteReadShareIn(ctx, r, token, actor)
		if err != nil {
			return err
		}
		if err = s.projectNoteRequireLiveInteraction(stored); err != nil {
			return err
		}
		operation, err = projectNoteRequireInteractionIdentity(stored.Live, actor, identity)
		if err != nil {
			return err
		}
		if stored.Live && displayedVersionID == "" {
			return fail(400, "实时链接回执必须绑定展示版本")
		}
		if displayedVersionID != "" && displayedVersionID != view.Version.ID {
			return fail(409, "方案版本已更新，请重新打开后再提交")
		}
		if _, err = r.Get("deletion", projectNoteActorKey(actor)); err == nil {
			return fail(410, "访问记录已删除")
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		if old, readErr := decode[ProjectNoteOpenFact](r, projectNoteOpenKind, eventID); readErr == nil {
			if old.ShareID != view.Share.ID || old.ActorID != actor {
				return fail(409, "浏览事件标识已用于其他访问")
			}
			if stored.Live && old.OperationID != operation.OperationID {
				return fail(409, "浏览事件尝试标识已用于其他请求")
			}
			if old.VersionID != view.Version.ID {
				return fail(409, "方案版本已更新，请重新打开后再提交")
			}
			out = old
			return nil
		} else if !errors.Is(readErr, ErrNotFound) {
			return readErr
		}
		now := s.Now().UTC()
		out = ProjectNoteOpenFact{ID: eventID, ProjectID: view.Project.ID, NoteID: view.Version.NoteID, VersionID: view.Version.ID, ShareID: view.Share.ID, ActorID: actor, OperationID: operation.OperationID, ActualSharerID: stored.SharerID, Notify: actor != stored.SharerID, OpenedAt: now}
		// 原笔记退场后固定快照仍可读，但不再接受新的主动回执，也不为它排队提醒；
		// 已提交的历史回执不受影响。
		if out.Notify {
			if active, err := projectNoteReminderActive(r, out.NoteID); err != nil {
				return err
			} else if !active {
				return fail(410, "当前方案无法发送阅读回执")
			}
		}
		if err = r.Insert(projectNoteRecord(projectNoteOpenKind, eventID, view.Project.Owner, now, out, projectNoteActorKey(actor), "", view.Version.ID, view.Share.ID)); err != nil {
			return err
		}
		if !out.Notify || !s.Config.Enabled || !s.NoticeRules.BrowseEnabled {
			return nil
		}
		notice := NoticeEvent{ID: eventID, Kind: "project_note_open", Owner: view.Project.Owner, RecipientID: stored.SharerID, VisitorKey: projectNoteActorKey(actor), ShareID: view.Share.ID, ProjectID: view.Project.ID, ContentID: view.Version.ID, Route: ProjectNoteNoticeRoute, OccurredAt: now}
		noticeRow := record("notice_event", eventID, view.Project.Owner, now, notice)
		noticeRow.Visitor, noticeRow.Content, noticeRow.Share = notice.VisitorKey, notice.ContentID, notice.ShareID
		if err = r.Insert(noticeRow); err != nil {
			return err
		}
		if s.OnNoticeEvent != nil {
			return s.OnNoticeEvent(sourceReadContext(ctx, r), notice)
		}
		return nil
	})
	return out, err
}

// ProjectNoteNoticeEligible rechecks the private-project grant immediately
// before an inbox row or external delivery is materialized.
func (s *Service) ProjectNoteNoticeEligible(ctx context.Context, eventID string, recipient int64, owners ...string) (bool, error) {
	if !validID(eventID) || recipient <= 0 || !s.Config.Enabled {
		return false, nil
	}
	eligible := false
	err := s.readTransaction(ctx, func(r Repository) error {
		notice, err := decode[NoticeEvent](r, "notice_event", eventID)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		allowedOwner := len(owners) == 0
		for _, owner := range owners {
			if owner == notice.Owner {
				allowedOwner = true
				break
			}
		}
		if !allowedOwner || notice.RecipientID != recipient {
			return nil
		}
		if notice.Kind == ProjectNoteJoinRequestNoticeKind {
			eligible, err = s.projectNoteJoinNoticeEligible(ctx, r, notice, recipient)
			return err
		}
		if notice.Kind == ProjectPackageReceiptNoticeKind {
			receiptRows, receiptErr := pageRecords(r, projectPackageReceiptKind, RecordQuery{Owners: []string{notice.Owner}, Sessions: []string{notice.ProjectID}, VisitorKeys: []string{notice.VisitorKey}, Shares: []string{notice.ShareID}, Content: notice.ContentID, ExactVisitors: true, Limit: 2})
			if receiptErr != nil {
				return receiptErr
			}
			if len(receiptRows) == 0 {
				return nil
			}
			var receipt ProjectPackageReceipt
			if json.Unmarshal(receiptRows[0].Payload, &receipt) != nil || projectPackageReceiptNoticeID(receipt) != notice.ID || receipt.DeliveryID != notice.ShareID || receipt.ProjectID != notice.ProjectID || receipt.VersionID != notice.ContentID || projectNoteActorKey(receipt.ActorID) != notice.VisitorKey {
				return nil
			}
			_, delivery, deliveryErr := projectPackageDeliveryByID(r, notice.Owner, receipt.DeliveryID)
			if deliveryErr != nil {
				var missing *Error
				if errors.As(deliveryErr, &missing) && missing.Status == 404 {
					return nil
				}
				return deliveryErr
			}
			if delivery.ProjectID != receipt.ProjectID || !projectPackageHasVersion(delivery.Items, receipt.VersionID) {
				return nil
			}
			project, projectErr := projectNoteLoadProject(r, receipt.ProjectID)
			if projectErr != nil {
				var missing *Error
				if errors.As(projectErr, &missing) && missing.Status == 404 {
					return nil
				}
				return projectErr
			}
			if project.Owner != notice.Owner || project.DesignerID != recipient {
				return nil
			}
			if grantErr := s.projectNoteGrant(ctx, r, project); grantErr != nil {
				var denied *Error
				if errors.As(grantErr, &denied) && (denied.Status == 401 || denied.Status == 403 || denied.Status == 404) {
					return nil
				}
				return grantErr
			}
			eligible = true
			return nil
		}
		if notice.Kind == ProjectNoteFeedbackNoticeKind {
			feedbackID, ok := projectNoteFeedbackIDFromNotice(eventID)
			if !ok {
				return nil
			}
			feedback, feedbackErr := decode[ProjectNoteFeedback](r, projectNoteFeedbackKind, feedbackID)
			if errors.Is(feedbackErr, ErrNotFound) {
				return nil
			}
			if feedbackErr != nil {
				return feedbackErr
			}
			if feedback.ProjectID != notice.ProjectID || feedback.VersionID != notice.ContentID || feedback.ShareID != notice.ShareID || projectNoteActorKey(feedback.ActorID) != notice.VisitorKey {
				return nil
			}
			project, projectErr := projectNoteLoadProject(r, feedback.ProjectID)
			if projectErr != nil {
				var missing *Error
				if errors.As(projectErr, &missing) && missing.Status == 404 {
					return nil
				}
				return projectErr
			}
			if project.Owner != notice.Owner || project.DesignerID != recipient {
				return nil
			}
			if grantErr := s.projectNoteGrant(ctx, r, project); grantErr != nil {
				var denied *Error
				if errors.As(grantErr, &denied) && (denied.Status == 401 || denied.Status == 403 || denied.Status == 404) {
					return nil
				}
				return grantErr
			}
			eligible = true
			return nil
		}
		if notice.Kind != "project_note_open" {
			return nil
		}
		eligible, _, err = s.projectNoteOpenNoticeIn(ctx, r, notice, recipient)
		return err
	})
	return eligible, err
}

// projectNoteOpenNoticeIn rechecks a project_note_open notice against its explicit
// receipt or its automatic view, immediately before an inbox row or an external
// delivery is materialized. It returns the title of the opened version so the
// share's sender can be told who opened what.
func (s *Service) projectNoteOpenNoticeIn(ctx context.Context, r Repository, notice NoticeEvent, recipient int64) (bool, string, error) {
	if !s.NoticeRules.BrowseEnabled {
		return false, "", nil
	}
	var actor, sharer int64
	var shareID, noteID, versionID, projectID, title string
	var revision int
	view, err := decode[ProjectNoteViewFact](r, projectNoteViewKind, notice.ID)
	switch {
	case err == nil:
		actor, sharer, shareID, noteID, versionID, projectID, title, revision = view.ActorID, view.SharerID, view.ShareID, view.NoteID, view.VersionID, view.ProjectID, view.Title, view.Revision
		if !view.Notify {
			return false, "", nil
		}
	case errors.Is(err, ErrNotFound):
		opened, err := decode[ProjectNoteOpenFact](r, projectNoteOpenKind, notice.ID)
		if errors.Is(err, ErrNotFound) {
			return false, "", nil
		}
		if err != nil {
			return false, "", err
		}
		actor, sharer, shareID, noteID, versionID, projectID = opened.ActorID, opened.ActualSharerID, opened.ShareID, opened.NoteID, opened.VersionID, opened.ProjectID
		if !opened.Notify {
			return false, "", nil
		}
		// A receipt stores no title; the frozen version still has it.
		if version, err := decode[ProjectNoteVersion](r, projectNoteVersionKind, versionID); err == nil {
			title, revision = version.Title, version.Revision
		} else if !errors.Is(err, ErrNotFound) {
			return false, "", err
		}
	default:
		return false, "", err
	}
	if sharer != recipient || actor == recipient || actor <= 0 || shareID != notice.ShareID || versionID != notice.ContentID || projectID != notice.ProjectID || projectNoteActorKey(actor) != notice.VisitorKey {
		return false, "", nil
	}
	if _, err = r.Get("deletion", projectNoteActorKey(actor)); err == nil {
		return false, "", nil
	} else if !errors.Is(err, ErrNotFound) {
		return false, "", err
	}
	_, share, err := projectNoteShareByID(r, notice.Owner, shareID)
	switch {
	case err == nil:
		if share.Revoked || !s.Now().Before(share.ExpiresAt) || share.SharerID != recipient || share.ProjectID != projectID {
			return false, "", nil
		}
		project, err := projectNoteLoadProject(r, projectID)
		if err != nil {
			if projectNoteMissing(err) {
				return false, "", nil
			}
			return false, "", err
		}
		// Shares created before live links carry no note; the pinned version still names it.
		shareNoteID, err := projectNoteResolveLegacyShareNote(r, project, share.ProjectNoteShare)
		if err != nil {
			if projectNoteMissing(err) {
				return false, "", nil
			}
			return false, "", err
		}
		if shareNoteID == "" || noteID != shareNoteID {
			return false, "", nil
		}
		if err := projectNoteRequireActive(r, shareNoteID); err != nil {
			if projectNoteMissing(err) {
				return false, "", nil
			}
			return false, "", err
		}
		if share.Live {
			// A live link follows its note's latest version, so the receipt is matched by
			// note and its version only has to still exist.
			var version ProjectNoteVersion
			if err := projectNoteRequiredVersion(r, project, versionID, &version); err != nil {
				if projectNoteMissing(err) {
					return false, "", nil
				}
				return false, "", err
			}
			if version.NoteID != shareNoteID {
				return false, "", nil
			}
		} else if share.VersionID != versionID {
			return false, "", nil
		}
	case projectNoteMissing(err):
		// A package delivery is not a note share; its versions are viewed the same way.
		_, delivery, err := projectPackageDeliveryByID(r, notice.Owner, shareID)
		if projectNoteMissing(err) {
			return false, "", nil
		}
		if err != nil {
			return false, "", err
		}
		if delivery.Revoked || !s.Now().Before(delivery.ExpiresAt) || delivery.SharerID != recipient || delivery.ProjectID != projectID || !projectPackageHasVersion(delivery.Items, versionID) {
			return false, "", nil
		}
		// 版本的原笔记退场后，历史快照仍可读，但它的提醒对象已随之退场。
		if active, err := projectPackageReceiptActive(r, projectID, versionID); !active {
			return false, "", err
		}
	default:
		return false, "", err
	}
	open, err := s.projectNoteNoticeProjectOpen(ctx, r, projectID, notice.Owner)
	if !open {
		return false, "", err
	}
	if revision > 1 {
		title += " V" + strconv.Itoa(revision)
	}
	return true, title, nil
}

func projectNoteMissing(err error) bool {
	var missing *Error
	return errors.As(err, &missing) && missing.Status == 404
}

// projectNoteReminderActive reports whether a note can still receive reminder
// projections. A deleted note keeps its frozen snapshots readable but has no
// active management target, so its reminders stop without failing the read.
func projectNoteReminderActive(r Repository, noteID string) (bool, error) {
	err := projectNoteRequireActive(r, noteID)
	if projectNoteMissing(err) {
		return false, nil
	}
	return err == nil, err
}

// projectNoteNoticeProjectOpen rechecks that the project still belongs to the
// notice's owner and that its designer grant still holds.
func (s *Service) projectNoteNoticeProjectOpen(ctx context.Context, r Repository, projectID, owner string) (bool, error) {
	project, err := projectNoteLoadProject(r, projectID)
	if projectNoteMissing(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if project.Owner != owner {
		return false, nil
	}
	if err = s.projectNoteGrant(ctx, r, project); err != nil {
		var denied *Error
		if errors.As(err, &denied) && (denied.Status == 401 || denied.Status == 403 || denied.Status == 404) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func projectNoteValidSatisfaction(satisfaction string) bool {
	return satisfaction == "" || satisfaction == ProjectNoteSatisfactionVerySatisfied || satisfaction == ProjectNoteSatisfactionNeedsAdjustment || satisfaction == ProjectNoteSatisfactionUnsatisfied
}

func (s *Service) ProjectNoteAddFeedback(ctx context.Context, token string, actor int64, text, key string) (ProjectNoteFeedback, error) {
	return s.ProjectNoteAddFeedbackWithSatisfactionAndVersion(ctx, token, actor, text, "", key, nil)
}

func (s *Service) ProjectNoteAddFeedbackWithSatisfaction(ctx context.Context, token string, actor int64, text, satisfaction, key string) (ProjectNoteFeedback, error) {
	return s.ProjectNoteAddFeedbackWithSatisfactionAndVersion(ctx, token, actor, text, satisfaction, key, nil)
}

func (s *Service) ProjectNoteAddFeedbackWithSatisfactionAndVersion(ctx context.Context, token string, actor int64, text, satisfaction, key string, expectedVersionID *string) (ProjectNoteFeedback, error) {
	identity := &ProjectNoteInteractionIdentity{ActorID: actor, OperationID: hash("feedback-attempt:" + key)}
	return s.ProjectNoteAddFeedbackWithSatisfactionVersionAndIdentity(ctx, token, actor, text, satisfaction, key, expectedVersionID, identity)
}

func (s *Service) ProjectNoteAddFeedbackWithSatisfactionVersionAndIdentity(ctx context.Context, token string, actor int64, text, satisfaction, key string, expectedVersionID *string, identity *ProjectNoteInteractionIdentity) (ProjectNoteFeedback, error) {
	var out ProjectNoteFeedback
	text = strings.TrimSpace(text)
	satisfaction = strings.TrimSpace(satisfaction)
	if text == "" || len(text) > 4000 || !projectNoteValidSatisfaction(satisfaction) || !validID(key) {
		return out, fail(400, "反馈内容或幂等标识无效")
	}
	displayedVersionID, err := projectNoteExpectedVersionID(expectedVersionID)
	if err != nil {
		return out, err
	}
	var operation ProjectNoteInteractionIdentity
	apply := func(r Repository, write bool) error {
		view, storedShare, err := s.projectNoteReadShareIn(ctx, r, token, actor)
		if err != nil {
			return err
		}
		if err = s.projectNoteRequireLiveInteraction(storedShare); err != nil {
			return err
		}
		operation, err = projectNoteRequireInteractionIdentity(storedShare.Live, actor, identity)
		if err != nil {
			return err
		}
		if storedShare.Live && displayedVersionID == "" {
			return fail(400, "实时链接反馈必须绑定展示版本")
		}
		if displayedVersionID != "" && displayedVersionID != view.Version.ID {
			return fail(409, "方案版本已更新，请重新打开后再提交")
		}
		id := hash(fmt.Sprintf("feedback:%s:%d:%s", view.Share.ID, actor, key))
		if old, readErr := decode[ProjectNoteFeedback](r, projectNoteFeedbackKind, id); readErr == nil {
			if old.Text != text || old.Satisfaction != satisfaction || old.VersionID != view.Version.ID || (storedShare.Live && old.OperationID != operation.OperationID) {
				return fail(409, "反馈幂等标识已用于其他内容")
			}
			out = old.forReader()
			return nil
		} else if !errors.Is(readErr, ErrNotFound) {
			return readErr
		}
		if !write {
			return nil
		}
		now := s.Now().UTC()
		out = ProjectNoteFeedback{ID: id, ProjectID: view.Project.ID, VersionID: view.Version.ID, ShareID: view.Share.ID, ActorID: actor, OperationID: operation.OperationID, Text: text, Satisfaction: satisfaction, CreatedAt: now}
		return s.saveProjectFeedback(ctx, r, view.Project, out)
	}
	if s.ModerateComment != nil {
		if err := s.readTransaction(ctx, func(r Repository) error { return apply(r, false) }); err != nil || out.ID != "" {
			return out, err
		}
		if err := s.ModerateComment(ctx, actor, text); err != nil {
			return out, err
		}
	}
	err = s.transaction(ctx, func(r Repository) error { return apply(r, true) })
	return out, err
}

// 键里带版本：一个账号对同一版本只计一次，换哪条链接打开都一样，计数因此等于赞过的账号数。
func projectNoteLikeID(versionID string, actor int64) string {
	return hash(fmt.Sprintf("note-like:%s:%d", versionID, actor))
}

func projectNoteLikeCount(r Repository, versionID string) (int, error) {
	rows, err := pageRecords(r, projectNoteLikeKind, RecordQuery{Content: versionID, Limit: projectNoteLikeLimit + 1})
	if err != nil {
		return 0, err
	}
	return min(len(rows), projectNoteLikeLimit), nil
}

func projectNoteLiked(r Repository, versionID string, actor int64) (bool, error) {
	_, err := decode[ProjectNoteLike](r, projectNoteLikeKind, projectNoteLikeID(versionID, actor))
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

func (s *Service) ProjectNoteSetShareLike(ctx context.Context, token string, actor int64, active bool, key string, expectedVersionID *string) (ProjectNoteLikeState, error) {
	identity := &ProjectNoteInteractionIdentity{ActorID: actor, OperationID: hash("like-attempt:" + key)}
	return s.ProjectNoteSetShareLikeWithIdentity(ctx, token, actor, active, key, expectedVersionID, identity)
}

// 赞是按状态置位或取消，本身幂等；幂等标识只做格式校验，保持与反馈、确认接口一致的请求形状。
func (s *Service) ProjectNoteSetShareLikeWithIdentity(ctx context.Context, token string, actor int64, active bool, key string, expectedVersionID *string, identity *ProjectNoteInteractionIdentity) (ProjectNoteLikeState, error) {
	var out ProjectNoteLikeState
	if !validID(key) {
		return out, fail(400, "点赞幂等标识无效")
	}
	displayedVersionID, err := projectNoteExpectedVersionID(expectedVersionID)
	if err != nil {
		return out, err
	}
	err = s.transaction(ctx, func(r Repository) error {
		view, storedShare, err := s.projectNoteReadShareIn(ctx, r, token, actor)
		if err != nil {
			return err
		}
		if err = s.projectNoteRequireLiveInteraction(storedShare); err != nil {
			return err
		}
		if _, err = projectNoteRequireInteractionIdentity(storedShare.Live, actor, identity); err != nil {
			return err
		}
		if storedShare.Live && displayedVersionID == "" {
			return fail(400, "实时链接点赞必须绑定展示版本")
		}
		if displayedVersionID != "" && displayedVersionID != view.Version.ID {
			return fail(409, "方案版本已更新，请重新打开后再点赞")
		}
		liked, err := projectNoteLiked(r, view.Version.ID, actor)
		if err != nil {
			return err
		}
		if active != liked {
			// 用覆盖写而不是插入：同一账号连点两次时后到的事务等前者提交后写成同一行，不会报重复键。
			now := s.Now().UTC()
			like := ProjectNoteLike{ID: projectNoteLikeID(view.Version.ID, actor), ProjectID: view.Project.ID, VersionID: view.Version.ID, ShareID: view.Share.ID, ActorID: actor, LikedAt: now}
			if active {
				err = r.Put(projectNoteRecord(projectNoteLikeKind, like.ID, view.Project.Owner, now, like, projectNoteActorKey(actor), view.Project.ID, view.Version.ID, view.Share.ID))
			} else {
				err = r.Remove(projectNoteLikeKind, like.ID)
			}
			if err != nil {
				return err
			}
		}
		out.Active = active
		out.Count, err = projectNoteLikeCount(r, view.Version.ID)
		return err
	})
	return out, err
}

func (s *Service) ProjectNoteResolveFeedback(ctx context.Context, scope Scope, feedbackID, reply, key string) (ProjectNoteFeedbackResolution, error) {
	var out ProjectNoteFeedbackResolution
	reply = strings.TrimSpace(reply)
	if reply == "" || len(reply) > 4000 || !validID(key) {
		return out, fail(400, "处理回复或幂等标识无效")
	}
	apply := func(r Repository, write bool) error {
		feedback, err := projectNoteRequired[ProjectNoteFeedback](r, projectNoteFeedbackKind, feedbackID, "反馈不存在")
		if err != nil {
			return err
		}
		project, err := s.projectNoteManaged(r, scope, feedback.ProjectID)
		if err != nil {
			return err
		}
		id := hash("resolution:" + feedback.ID)
		if old, readErr := decode[ProjectNoteFeedbackResolution](r, projectNoteFeedbackResolutionKind, id); readErr == nil {
			if old.Reply != reply {
				return fail(409, "反馈已处理")
			}
			out = old
			return nil
		} else if !errors.Is(readErr, ErrNotFound) {
			return readErr
		}
		if !write {
			return nil
		}
		now := s.Now().UTC()
		out = ProjectNoteFeedbackResolution{ID: id, FeedbackID: feedback.ID, DesignerID: scope.Actor, Reply: reply, ResolvedAt: now}
		if err = r.Insert(projectNoteRecord(projectNoteFeedbackResolutionKind, id, project.Owner, now, out, projectNoteActorKey(scope.Actor), project.ID, feedback.VersionID, feedback.ShareID)); err != nil {
			return err
		}
		feedback.Resolved, feedback.ResolvedAt, feedback.Reply = true, now, reply
		return r.Put(projectNoteRecord(projectNoteFeedbackKind, feedback.ID, project.Owner, feedback.CreatedAt, feedback, projectNoteActorKey(feedback.ActorID), project.ID, feedback.VersionID, feedback.ShareID))
	}
	if s.ModerateComment != nil {
		if err := s.readTransaction(ctx, func(r Repository) error { return apply(r, false) }); err != nil || out.ID != "" {
			return out, err
		}
		if err := s.ModerateComment(ctx, scope.Actor, reply); err != nil {
			return out, err
		}
	}
	err := s.transaction(ctx, func(r Repository) error { return apply(r, true) })
	return out, err
}

func (s *Service) projectNoteMarkCurrentVersionConfirmed(r Repository, project ProjectNoteProject, versionID string, at time.Time) error {
	current, drivesStatus, err := projectNoteVersionDrivesStatus(r, project, versionID)
	if err != nil || !drivesStatus {
		return err
	}
	if project.Status == ProjectNoteProjectStatusConfirmed && project.CurrentVersionID == current.ID {
		return nil
	}
	// 归档态（仿真稿步骤⑥）是终态：业主确认不能把已归档项目拉回工作流，
	// 需设计师先取消归档（codex 四轮 P1：确认入口绕过状态机）。
	if !projectStatusAllows(project.Status, ProjectNoteProjectStatusConfirmed, projectOwnerConfirmation) {
		return fail(409, "项目已归档，如需继续确认请先取消归档")
	}
	project.CurrentVersionID = current.ID
	project.Status = ProjectNoteProjectStatusConfirmed
	project.Revision++
	project.UpdatedAt = at
	return r.Put(projectNoteRecord(projectNoteProjectKind, project.ID, project.Owner, at, project, projectNoteActorKey(project.DesignerID), "", project.ID, ""))
}

func (s *Service) ProjectNoteConfirmShare(ctx context.Context, token string, actor int64, key, expectedVersionID string) (ProjectNoteConfirmation, error) {
	return s.ProjectNoteConfirmShareWithVersion(ctx, token, actor, key, &expectedVersionID)
}

func (s *Service) ProjectNoteConfirmShareWithVersion(ctx context.Context, token string, actor int64, key string, expectedVersionID *string) (ProjectNoteConfirmation, error) {
	identity := &ProjectNoteInteractionIdentity{ActorID: actor, OperationID: hash("confirm-attempt:" + key)}
	return s.ProjectNoteConfirmShareWithVersionAndIdentity(ctx, token, actor, key, expectedVersionID, identity)
}

func (s *Service) ProjectNoteConfirmShareWithVersionAndIdentity(ctx context.Context, token string, actor int64, key string, expectedVersionID *string, identity *ProjectNoteInteractionIdentity) (ProjectNoteConfirmation, error) {
	var out ProjectNoteConfirmation
	if !validID(key) {
		return out, fail(400, "确认幂等标识无效")
	}
	expected, err := projectNoteExpectedVersionID(expectedVersionID)
	if err != nil {
		return out, err
	}
	var operation ProjectNoteInteractionIdentity
	err = s.transaction(ctx, func(r Repository) error {
		view, storedShare, err := s.projectNoteReadShareIn(ctx, r, token, actor)
		if err != nil {
			return err
		}
		if err = s.projectNoteRequireLiveInteraction(storedShare); err != nil {
			return err
		}
		operation, err = projectNoteRequireInteractionIdentity(storedShare.Live, actor, identity)
		if err != nil {
			return err
		}
		if storedShare.Live && expected == "" {
			return fail(400, "实时链接确认必须绑定展示版本")
		}
		if expected != "" && view.Version.ID != expected {
			return fail(409, "方案版本已更新，请重新打开后再确认")
		}
		if view.Project.ConfirmerID != actor {
			return fail(403, "仅指定业主可确认方案")
		}
		if _, err = projectNoteLoadMember(r, view.Project.ID, actor); err != nil {
			return err
		}
		id := hash(fmt.Sprintf("confirm:%s:%s", view.Project.ID, view.Version.ID))
		requestID := "request:" + hash(fmt.Sprintf("confirm:%d:%s", actor, key))
		if request, readErr := decode[projectNoteConfirmationRequest](r, projectNoteConfirmKind, requestID); readErr == nil {
			if request.ProjectID != view.Project.ID || request.VersionID != view.Version.ID || request.ActorID != actor || request.ConfirmationID != id || (storedShare.Live && request.OperationID != operation.OperationID) {
				return fail(409, "确认幂等标识已用于其他请求")
			}
			stored, storedErr := decode[projectNoteConfirmationRecord](r, projectNoteConfirmKind, id)
			if storedErr != nil {
				return storedErr
			}
			out = stored.ProjectNoteConfirmation
			return nil // Replaying a receipt must not undo a later change request.
		} else if !errors.Is(readErr, ErrNotFound) {
			return readErr
		}
		if stored, readErr := decode[projectNoteConfirmationRecord](r, projectNoteConfirmKind, id); readErr == nil {
			if stored.ConfirmerID != actor {
				return fail(409, "当前版本已由原指定业主确认")
			}
			request := projectNoteConfirmationRequest{ConfirmationID: id, ProjectID: view.Project.ID, VersionID: view.Version.ID, ActorID: actor, OperationID: operation.OperationID}
			if err = r.Insert(projectNoteRecord(projectNoteConfirmKind, requestID, view.Project.Owner, s.Now().UTC(), request, projectNoteActorKey(actor), "", "", "")); err != nil {
				return err
			}
			out = stored.ProjectNoteConfirmation
			return s.projectNoteMarkCurrentVersionConfirmed(r, view.Project, view.Version.ID, s.Now().UTC())
		} else if !errors.Is(readErr, ErrNotFound) {
			return readErr
		}
		now := s.Now().UTC()
		out = ProjectNoteConfirmation{ID: id, ProjectID: view.Project.ID, VersionID: view.Version.ID, ConfirmerID: actor, ConfirmedAt: now}
		stored := projectNoteConfirmationRecord{ProjectNoteConfirmation: out, FirstKeyHash: hash(key)}
		if err = r.Insert(projectNoteRecord(projectNoteConfirmKind, id, view.Project.Owner, now, stored, projectNoteActorKey(actor), view.Project.ID, view.Version.ID, view.Share.ID)); err != nil {
			return err
		}
		request := projectNoteConfirmationRequest{ConfirmationID: id, ProjectID: view.Project.ID, VersionID: view.Version.ID, ActorID: actor, OperationID: operation.OperationID}
		if err = r.Insert(projectNoteRecord(projectNoteConfirmKind, requestID, view.Project.Owner, now, request, projectNoteActorKey(actor), "", "", "")); err != nil {
			return err
		}
		return s.projectNoteMarkCurrentVersionConfirmed(r, view.Project, view.Version.ID, now)
	})
	return out, err
}

func (s *Service) ProjectNoteReadShareMedia(ctx context.Context, token string, actor int64, assetID string) (Asset, error) {
	identity := &ProjectNoteInteractionIdentity{ActorID: actor, OperationID: hash("media-read:" + assetID)}
	return s.ProjectNoteReadShareMediaWithIdentity(ctx, token, actor, assetID, nil, identity)
}

func (s *Service) ProjectNoteReadShareMediaWithIdentity(ctx context.Context, token string, actor int64, assetID string, expectedVersionID *string, identity *ProjectNoteInteractionIdentity) (Asset, error) {
	var out Asset
	err := s.readTransaction(ctx, func(r Repository) error {
		view, storedShare, err := s.projectNoteReadShareIn(ctx, r, token, actor)
		if err != nil {
			return err
		}
		expected := ""
		if expectedVersionID != nil {
			if expected, err = projectNoteExpectedVersionID(expectedVersionID); err != nil {
				return err
			}
		}
		if _, err = projectNoteRequireInteractionIdentity(storedShare.Live, actor, identity); err != nil {
			return err
		}
		if storedShare.Live && expected == "" {
			return fail(400, "实时媒体读取必须绑定展示版本")
		}
		if expected != "" && expected != view.Version.ID {
			return fail(409, "方案版本已更新，请重新打开后再加载媒体")
		}
		if view.Version.Cover != nil && view.Version.Cover.ID == assetID {
			out = *view.Version.Cover
			return nil
		}
		for _, asset := range view.Version.Media {
			if asset.ID == assetID {
				out = asset
				return nil
			}
		}
		return fail(404, "媒体不可访问")
	})
	return out, err
}
