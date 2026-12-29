package agent

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"service/component"
	"service/model"
)

const buildDocumentParameters = `{
  "type":"object",
  "properties":{
    "title":{"type":"string","minLength":1,"maxLength":128},
    "subtitle":{"type":["string","null"],"maxLength":128},
    "date":{"type":["string","null"],"maxLength":64}
  },
  "required":["title","subtitle","date"],
  "additionalProperties":false
}`

// ProposalRenderer turns a validated snapshot into a PDF. Production uses
// the Python ReportLab renderer; tests inject a fake.
type ProposalRenderer interface {
	Render(ctx context.Context, snapshot []byte, mode string) ([]byte, error)
}

type proposalSection struct {
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	TargetID string `json:"target_id,omitempty"`
	Content  string `json:"content"`
}

type proposalPage struct {
	Title      string          `json:"title"`
	Image      string          `json:"image,omitempty"`
	Note       string          `json:"note,omitempty"`
	ArtifactID string          `json:"artifact_id,omitempty"`
	TargetID   string          `json:"target_id,omitempty"`
	Purpose    string          `json:"purpose,omitempty"`
	PlanImage  string          `json:"plan_image,omitempty"`
	RoomBox    *analyzePlanBox `json:"room_box,omitempty"`
}

type documentPlanImage struct {
	ArtifactID string          `json:"artifact_id"`
	Purpose    string          `json:"purpose"`
	StepName   string          `json:"step_name"`
	TargetID   string          `json:"target_id"`
	PageKey    string          `json:"page_key,omitempty"`
	Source     string          `json:"source,omitempty"`
	Page       int             `json:"page,omitempty"`
	RoomBox    *analyzePlanBox `json:"room_box,omitempty"`
}

type documentPageIdentity struct {
	Key    string
	Source string
	Page   int
}

var proposalAssetKey = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
var errPlanGeometryReview = errors.New("彩平与冻结原始户型的空间或尺寸不一致，需重绘后再出册")

// proposalSnapshot is the contract shared with designproposalpdf/render.py.
type proposalSnapshot struct {
	Title      string                       `json:"title"`
	Subtitle   string                       `json:"subtitle,omitempty"`
	Date       string                       `json:"date,omitempty"`
	Draft      bool                         `json:"draft,omitempty"`
	Comparison bool                         `json:"comparison,omitempty"`
	Sections   []proposalSection            `json:"sections"`
	Pages      []proposalPage               `json:"pages"`
	Assets     map[string]map[string]string `json:"assets"`
}

// DocumentImageReader reads one owned result image for the document preview.
type DocumentImageReader interface {
	Read(ctx context.Context, userID, conversationID int64, artifactID string) ([]byte, error)
}

type buildDocumentArgs struct {
	title, subtitle, date string
}

// BuildDocumentTool assembles saved sections into one PDF and publishes it.
// Publication is injected so rendering, storage and DB registration remain
// testable and the model can never supply an object key or file URL.
type BuildDocumentTool struct {
	renderer ProposalRenderer
	// Publish stores the PDF + cover and registers the document record as the
	// run that holds the lease. Wired once in production; faked in tests.
	Publish func(ctx context.Context, in ToolInvocation, pdf []byte, title string) (*model.AgentDocument, error)
	// FindPublished returns this run's durable publication before mutable
	// assets are read or ReportLab is invoked. It makes a lost tool response a
	// read-only replay even though PDF bytes can contain varying metadata.
	FindPublished func(context.Context, int64, int64, int64) (*model.AgentDocument, error)
	FindParent    func(context.Context, int64, int64, string) (*model.AgentDocument, error)
	// Images and AssetRoot let the renderer see produced result images. Both
	// are optional only for documents whose snapshot has no selected image.
	Images DocumentImageReader
	// ImageSource is an alternative to Images that binds ownership at call
	// time; production uses it with the run's user/conversation.
	ImageSource func(context.Context, int64, int64, string) ([]byte, error)
	// RawImageSource is a private quality-gate reader. Production binds it to
	// an owned raw artifact reader; it is never used for PDF layout or exposed
	// in tool arguments. Tests and isolated replay may instead place original
	// result bytes in Images.
	RawImageSource func(context.Context, int64, int64, string) ([]byte, error)
	// InternalAssets reads the frozen source plan under the same user and
	// conversation when a room page has no selected color plan.
	InternalAssets InternalAssetStore
	AssetRoot      string
	// VerifyPlanGeometry is enabled only by the server for managed design
	// workflows. Model/user input cannot switch it on or select source objects.
	VerifyPlanGeometry bool
}

func NewBuildDocumentTool(renderer ProposalRenderer) *BuildDocumentTool {
	return &BuildDocumentTool{renderer: renderer}
}

func (*BuildDocumentTool) Definitions() []ToolDefinition {
	return []ToolDefinition{{Name: "build_document", Description: "把本会话已保存的图片和章节汇编为 PDF。正式设计方案须满足本次交付清单。用户明确要求草稿时，系统会标注草稿和缺项。title 是方案标题，subtitle 与 date 可选。重做后保留旧版本。", Parameters: json.RawMessage(buildDocumentParameters)}}
}

// BuildDocumentToolSpec bounds the renderer subprocess.
func BuildDocumentToolSpec() ToolSpec {
	return ToolSpec{Label: "汇编文档", Timeout: 2 * time.Minute}
}

func (t *BuildDocumentTool) parseArgs(raw json.RawMessage) (buildDocumentArgs, error) {
	var out buildDocumentArgs
	obj, err := responsesJSONObject(raw, 16<<10)
	if err != nil || len(obj) != 3 {
		return out, ErrToolResultInvalid
	}
	for name := range obj {
		switch name {
		case "title", "subtitle", "date":
		default:
			return out, ErrToolResultInvalid
		}
	}
	title, ok := obj["title"].(string)
	if !ok || title == "" || len(title) > 128 {
		return out, ErrToolResultInvalid
	}
	out.title = title
	if value, exists := obj["subtitle"]; exists && value != nil {
		if out.subtitle, ok = value.(string); !ok || len(out.subtitle) > 128 {
			return out, ErrToolResultInvalid
		}
	}
	if value, exists := obj["date"]; exists && value != nil {
		if out.date, ok = value.(string); !ok || len(out.date) > 64 {
			return out, ErrToolResultInvalid
		}
	}
	return out, nil
}

// prepareAssets writes owned result images under AssetRoot and returns the
// assets map the Python renderer expects. Advance uses the checked variant so
// a selected image can never silently disappear from a published document.
func (t *BuildDocumentTool) prepareAssets(ctx context.Context, state *model.AgentTaskState, root string, userID, conversationID int64) map[string]map[string]string {
	out, _ := t.prepareAssetsChecked(ctx, state, root, userID, conversationID)
	return out
}

func (t *BuildDocumentTool) prepareAssetsChecked(ctx context.Context, state *model.AgentTaskState, root string, userID, conversationID int64) (map[string]map[string]string, error) {
	out := map[string]map[string]string{}
	if t == nil || (t.Images == nil && t.ImageSource == nil) || root == "" || state == nil || len(state.Plan) == 0 {
		return out, nil
	}
	var plan struct {
		Images []struct {
			ArtifactID string `json:"artifact_id"`
		} `json:"images"`
	}
	if json.Unmarshal(state.Plan, &plan) != nil {
		return out, ErrToolResultInvalid
	}
	for _, image := range plan.Images {
		if image.ArtifactID == "" || len(image.ArtifactID) > 64 {
			continue
		}
		var data []byte
		var err error
		if t.ImageSource != nil {
			data, err = t.ImageSource(ctx, userID, conversationID, image.ArtifactID)
		} else {
			data, err = t.Images.Read(ctx, userID, conversationID, image.ArtifactID)
		}
		if err != nil || len(data) == 0 {
			return nil, ErrUnavailable
		}
		// The renderer's logical asset name is deliberately extension-free.
		// ReportLab still reads the PNG path, while the JSON key remains within
		// the renderer's strict identifier grammar.
		assetName := "artifact-" + image.ArtifactID
		path := filepath.Join(root, assetName+".png")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return nil, ErrUnavailable
		}
		out[assetName] = map[string]string{"path": path}
	}
	return out, nil
}

func (t *BuildDocumentTool) prepareDocumentAssets(ctx context.Context, state *model.AgentTaskState, root string, userID, conversationID int64, allowMissingFloor bool) (map[string]map[string]string, []string, error) {
	out, err := t.prepareAssetsChecked(ctx, state, root, userID, conversationID)
	if err != nil {
		return nil, nil, err
	}
	if state == nil || len(state.Plan) == 0 {
		return out, nil, nil
	}
	var plan struct {
		Images []documentPlanImage `json:"images"`
	}
	if err := json.Unmarshal(state.Plan, &plan); err != nil {
		return nil, nil, ErrToolResultInvalid
	}
	colorPlans := map[documentPageIdentity]bool{}
	roomPlans := map[documentPageIdentity]bool{}
	pageIdentities := map[string]documentPageIdentity{}
	for _, image := range plan.Images {
		if image.PageKey == "" {
			continue
		}
		if !proposalAssetKey.MatchString(image.PageKey) {
			return nil, nil, ErrToolResultInvalid
		}
		identity := documentPageIdentity{Key: image.PageKey, Source: image.Source, Page: image.Page}
		if prior, ok := pageIdentities[image.PageKey]; ok && conflictingDocumentPage(prior, identity) {
			return nil, nil, ErrToolResultInvalid
		}
		pageIdentities[image.PageKey] = mergeDocumentPageIdentity(pageIdentities[image.PageKey], identity)
		if image.Purpose == "color_plan" {
			colorPlans[identity] = true
		} else if image.Purpose == "room_render" {
			roomPlans[identity] = true
		}
	}
	goal, err := loadDesignGoal(state)
	if err != nil {
		return nil, nil, err
	}
	// A comparison always pairs each color plan with its own frozen source.
	// For room pages, reuse the same-floor color plan when available.
	comparison := floorComparison(goal.Intent)
	originals := roomPlans
	if comparison {
		originals = colorPlans
	}
	var missing []string
	for identity := range originals {
		if !comparison && colorPlans[identity] {
			continue
		}
		pageKey := identity.Key
		ref, ok := goal.PageAssets[pageKey]
		if !ok || t.InternalAssets == nil {
			missing = append(missing, pageKey)
			continue
		}
		data, readErr := t.InternalAssets.GetOwned(ctx, userID, conversationID, ref)
		if readErr != nil || len(data) == 0 {
			missing = append(missing, pageKey)
			continue
		}
		ext := ".png"
		if ref.MIMEType == "image/jpeg" {
			ext = ".jpg"
		}
		name := "floor-" + pageKey
		path := filepath.Join(root, name+ext)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return nil, nil, ErrUnavailable
		}
		out[name] = map[string]string{"path": path}
	}
	sort.Strings(missing)
	if len(missing) > 0 && (comparison || !allowMissingFloor) {
		return nil, missing, ErrUnavailable
	}
	return out, missing, nil
}

func (t *BuildDocumentTool) verifyPlanGeometry(ctx context.Context, state *model.AgentTaskState, userID, conversationID int64) error {
	return t.inspectPlans(ctx, state, userID, conversationID, nil)
}

func (t *BuildDocumentTool) inspectPlans(ctx context.Context, state *model.AgentTaskState, userID, conversationID int64, repair planFix) error {
	if t == nil || !t.VerifyPlanGeometry {
		return nil
	}
	if state == nil || len(state.Plan) == 0 {
		return nil
	}
	var plan struct {
		Images []documentPlanImage `json:"images"`
	}
	if err := json.Unmarshal(state.Plan, &plan); err != nil {
		return ErrToolResultInvalid
	}
	goal, err := loadDesignGoal(state)
	if err != nil {
		return err
	}
	for _, image := range plan.Images {
		if image.Purpose != "color_plan" {
			continue
		}
		if t.InternalAssets == nil {
			return ErrUnavailable
		}
		if image.ArtifactID == "" || !runArtifactID.MatchString(image.ArtifactID) || image.PageKey == "" || image.TargetID != image.PageKey || !proposalAssetKey.MatchString(image.PageKey) {
			return ErrToolResultInvalid
		}
		ref, ok := goal.PageAssets[image.PageKey]
		if !ok {
			return ErrUnavailable
		}
		source, err := t.InternalAssets.GetOwned(ctx, userID, conversationID, ref)
		if err != nil || len(source) == 0 {
			return ErrUnavailable
		}
		var result []byte
		if t.RawImageSource != nil {
			result, err = t.RawImageSource(ctx, userID, conversationID, image.ArtifactID)
		} else if t.Images != nil && t.ImageSource == nil {
			// Isolated replay uses an in-memory reader containing the frozen raw
			// results. Never fall back from a production preview source.
			result, err = t.Images.Read(ctx, userID, conversationID, image.ArtifactID)
		} else {
			return ErrUnavailable
		}
		if err != nil || len(result) == 0 {
			return ErrUnavailable
		}
		if _, err := component.CheckPlanGeometry(result, source); err != nil {
			if repair == nil {
				return errPlanGeometryReview
			}
			if err := repair(image, ref, source, result); err != nil {
				return err
			}
		}
	}
	return nil
}

// buildSnapshot projects the task progress into the renderer's contract.
// Images are filled in by Publish: no private object key is made by the model.
func (t *BuildDocumentTool) buildSnapshot(state *model.AgentTaskState, title string, assets map[string]map[string]string) (proposalSnapshot, error) {
	if state == nil || title == "" {
		return proposalSnapshot{}, ErrToolResultInvalid
	}
	goal, err := loadDesignGoal(state)
	if err != nil {
		return proposalSnapshot{}, err
	}
	out := proposalSnapshot{Title: title, Comparison: floorComparison(goal.Intent), Sections: []proposalSection{}, Pages: []proposalPage{}, Assets: assets}
	if len(state.Document) > 0 {
		var doc struct {
			Sections []proposalSection `json:"sections"`
		}
		if json.Unmarshal(state.Document, &doc) != nil {
			return proposalSnapshot{}, ErrToolResultInvalid
		}
		out.Sections = doc.Sections
		for i := range out.Sections {
			s := &out.Sections[i]
			// The stable room key is metadata. Keep the customer-facing heading.
			if s.Kind == "room_note" && s.TargetID != "" && roomTargetID(s.Title) == s.TargetID {
				s.Title = strings.TrimSpace(strings.TrimPrefix(s.Title, s.TargetID))
			}
		}
	}
	if len(state.Plan) > 0 {
		var plan struct {
			Pages []struct {
				Page      int    `json:"page"`
				FloorName string `json:"floor_name"`
				TitleText string `json:"title_text"`
			} `json:"pages"`
		}
		if json.Unmarshal(state.Plan, &plan) == nil {
			for _, page := range plan.Pages {
				name := page.FloorName
				if name == "" {
					name = page.TitleText
				}
				if name == "" {
					name = "第 " + itoa(page.Page) + " 层平面图"
				}
				out.Pages = append(out.Pages, proposalPage{Title: name})
			}
		}
	}
	if len(state.Plan) > 0 {
		var plan struct {
			Images []documentPlanImage `json:"images"`
		}
		if json.Unmarshal(state.Plan, &plan) == nil {
			colorPlans := map[documentPageIdentity]string{}
			for _, image := range plan.Images {
				name := "artifact-" + image.ArtifactID
				if image.Purpose == "color_plan" && image.PageKey != "" && assets[name] != nil {
					colorPlans[documentPageIdentity{Key: image.PageKey, Source: image.Source, Page: image.Page}] = name
				}
			}
			for _, image := range plan.Images {
				title := image.StepName
				if title == "" {
					title = "设计效果图"
				}
				page := proposalPage{Title: title, ArtifactID: image.ArtifactID, TargetID: image.TargetID, Purpose: image.Purpose}
				if assets != nil {
					if _, ok := assets["artifact-"+image.ArtifactID]; ok {
						page.Image = "artifact-" + image.ArtifactID
					}
				}
				if out.Comparison {
					page.PlanImage = "floor-" + image.PageKey
					if page.Image == "" || assets[page.PlanImage] == nil || image.Purpose != "color_plan" || image.TargetID != image.PageKey {
						return proposalSnapshot{}, ErrToolResultInvalid
					}
				} else if image.Purpose == "room_render" && proposalAssetKey.MatchString(image.PageKey) {
					page.PlanImage = colorPlans[documentPageIdentity{Key: image.PageKey, Source: image.Source, Page: image.Page}]
					if page.PlanImage == "" {
						if name := "floor-" + image.PageKey; assets[name] != nil {
							page.PlanImage = name
						}
					}
					if page.PlanImage != "" {
						page.RoomBox = validProposalRoomBox(image.RoomBox)
					}
				}
				out.Pages = append(out.Pages, page)
			}
		}
	}
	if len(out.Sections) == 0 && len(out.Pages) == 0 {
		return proposalSnapshot{}, ErrToolResultInvalid
	}
	return out, nil
}

// Pre-geometry booklets may have only a list of selected images. Check the
// original plan before filtering drops its source and page records. Drafts,
// page-by-page rendering and managed or revised plans always use the gate.
func (g designGoal) legacyBooklet(in ToolInvocation, state *model.AgentTaskState) bool {
	if state == nil || in.FrozenExecution || in.FrozenTarget != nil || in.SpatialParent != "" || in.SourceArtifactID != "" || len(in.AttachmentIDs) > 0 ||
		g.Intent.Workflow != "" && g.Intent.Workflow != "design_document" || g.Intent.PreserveStructure ||
		len(g.Intent.AttachmentIDs) > 0 || g.Intent.SourceArtifactID != "" ||
		len(g.Sources) > 0 || g.PageAssets != nil || g.RoomChecks || g.Spatial != nil || g.BookHeader != nil ||
		g.PlanRevision != 0 || g.PlanEditedRun != 0 || g.PendingPlans != nil || g.ExportedPlans != nil || g.FullBatch != nil {
		return false
	}
	for _, item := range g.Items {
		if item.Source != "" || item.Page != 0 || item.InputHash != "" || item.Revision != 0 || item.Previous != "" || item.Editing || item.Inspection != nil {
			return false
		}
	}
	var plan struct {
		Sources []json.RawMessage   `json:"sources"`
		Pages   []designPage        `json:"pages"`
		Images  []documentPlanImage `json:"images"`
	}
	if len(state.Plan) != 0 && json.Unmarshal(state.Plan, &plan) != nil || len(plan.Sources) != 0 {
		return false
	}
	for _, page := range plan.Pages {
		if page.Source != "" || page.Reference != (model.AgentInternalObject{}) {
			return false
		}
	}
	for _, image := range plan.Images {
		if image.Source != "" || image.Page != 0 || image.PageKey != "" {
			return false
		}
	}
	return true
}

func (t *BuildDocumentTool) Advance(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
	if t == nil || t.renderer == nil || t.Publish == nil || ctx == nil || in.Tasks == nil {
		return ToolOutcome{}, ErrUnavailable
	}
	run := in.Claim.Run
	if run.UserID <= 0 || run.ConversationID <= 0 {
		return ToolOutcome{}, ErrImageToolInvalid
	}
	args, err := t.parseArgs(in.Call.Arguments)
	if err != nil {
		return buildDocumentFailure("image_arguments_invalid"), nil
	}
	if t.FindPublished != nil {
		doc, findErr := t.FindPublished(ctx, run.UserID, run.ConversationID, run.ID)
		if findErr == nil && doc != nil {
			return completeDocumentFor(in, doc)
		}
		if findErr != nil && !errors.Is(findErr, model.ErrAgentDocumentNotFound) {
			if in.DraftGoalVersion != 0 {
				return ToolOutcome{}, findErr
			}
			return buildDocumentFailure("document_unavailable"), nil
		}
	}
	state, err := in.Tasks.Load(ctx, run.UserID, run.ConversationID)
	if err != nil {
		return ToolOutcome{}, err
	}
	if in.SpatialParent != "" {
		if t.FindParent != nil {
			parent, err := t.FindParent(ctx, run.UserID, run.ConversationID, in.SpatialParent)
			if err != nil || parent == nil || parent.DocumentNo != in.SpatialParent || parent.Title == "" {
				return buildDocumentFailure("document_unavailable"), nil
			}
			args.title = strings.TrimSuffix(parent.Title, reviewCopySuffix)
		}
		g, err := loadDesignGoal(state)
		if err != nil || g.LastRun != run.ID || g.Document != in.SpatialParent || g.applySpatialCandidates() != nil {
			return buildDocumentFailure("document_unavailable"), nil
		}
		copyState := *state
		if err := g.store(&copyState); err != nil {
			return ToolOutcome{}, err
		}
		state = &copyState
	}
	reviewNote := ""
	legacyBooklet := false
	if t.VerifyPlanGeometry && in.DraftGoalVersion == 0 {
		g, loadErr := loadDesignGoal(state)
		if loadErr != nil {
			return buildDocumentFailure("document_unavailable"), nil
		}
		unmeasured, sourceErr := g.bookletSourceReview(state)
		if sourceErr != nil {
			return ToolOutcome{Status: "failed", ErrorCode: "document_unavailable", ErrorMessage: "原图版本、尺寸或房间定位已变化，请重新核对后出册。"}, nil
		}
		reviewNote = g.editionReviewNote(unmeasured)
		legacyBooklet = g.legacyBooklet(in, state)
	}
	var managedImages int
	if in.DraftGoalVersion != 0 {
		state, managedImages, err = draftDocumentState(state, in.DraftGoalVersion)
		args.title = draftDocumentTitle(args.title)
	} else {
		state, err = filterDesignDocumentState(state)
		if err == nil {
			managedImages, err = managedDocumentImageCount(state)
		}
	}
	if err != nil {
		return buildDocumentFailure("document_unavailable"), nil
	}
	plannedImages, err := plannedDocumentImageCount(state)
	if err != nil {
		return buildDocumentFailure("document_unavailable"), nil
	}
	if plannedImages > managedImages {
		managedImages = plannedImages
	}
	if managedImages > 0 && (t.AssetRoot == "" || (t.Images == nil && t.ImageSource == nil)) {
		return buildDocumentFailure("document_unavailable"), nil
	}
	assetRoot := t.AssetRoot
	var cleanup string
	if assetRoot != "" {
		assetRoot, err = os.MkdirTemp(assetRoot, "proposal-assets-")
		if err != nil {
			return buildDocumentFailure("document_unavailable"), nil
		}
		cleanup = assetRoot
		defer os.RemoveAll(cleanup)
	}
	assets, missingPlans, err := t.prepareDocumentAssets(ctx, state, assetRoot, run.UserID, run.ConversationID, in.DraftGoalVersion != 0)
	if err != nil {
		return buildDocumentFailure("document_unavailable"), nil
	}
	var edition *planEdition
	if !legacyBooklet {
		edition, err = t.preparePlanEdition(ctx, in, state, assetRoot)
	}
	if err != nil {
		if errors.Is(err, errPlanGeometryReview) {
			return ToolOutcome{Status: "failed", ErrorCode: "document_unavailable", ErrorMessage: err.Error()}, nil
		}
		return buildDocumentFailure("document_unavailable"), nil
	}
	if managedImages > 0 && documentArtifactAssetCount(assets) != managedImages {
		return buildDocumentFailure("document_unavailable"), nil
	}
	if len(missingPlans) > 0 && in.DraftGoalVersion != 0 {
		if err := appendDraftMissingPlans(state, missingPlans); err != nil {
			return buildDocumentFailure("document_unavailable"), nil
		}
	}
	snap, err := t.buildSnapshot(state, args.title, assets)
	if err != nil {
		return buildDocumentFailure("image_arguments_invalid"), nil
	}
	snap.Subtitle, snap.Date = args.subtitle, args.date
	snap.Draft = in.DraftGoalVersion != 0
	if reviewNote != "" {
		// Keep the cover's full title and original subtitle. The owner's file
		// list also labels this version before the document is opened.
		args.title = markedDocumentTitle(args.title, reviewCopySuffix)
		markBookReview(&snap, reviewNote)
	}
	encoded, err := json.Marshal(snap)
	if err != nil {
		return ToolOutcome{}, err
	}
	pdf, err := t.renderer.Render(ctx, encoded, proposalRenderMode)
	if err != nil || len(pdf) == 0 {
		return buildDocumentFailure("document_unavailable"), nil
	}
	if edition != nil {
		if err := edition.stage(ctx, in, state); err != nil {
			return ToolOutcome{}, err
		}
	}
	doc, err := t.Publish(ctx, in, pdf, args.title)
	if (err != nil || doc == nil) && t.FindPublished != nil {
		// Publishing the bytes and saving the step are separate boundaries.
		// Read the durable run receipt if the caller lost the commit reply.
		doc, err = t.FindPublished(ctx, run.UserID, run.ConversationID, run.ID)
		if err != nil && !errors.Is(err, model.ErrAgentDocumentNotFound) {
			return ToolOutcome{}, err
		}
	}
	if err != nil || doc == nil {
		return buildDocumentFailure("document_unavailable"), nil
	}
	return completeDocumentFor(in, doc)
}

func documentArtifactAssetCount(assets map[string]map[string]string) int {
	count := 0
	for name := range assets {
		if strings.HasPrefix(name, "artifact-") {
			count++
		}
	}
	return count
}

func validProposalRoomBox(box *analyzePlanBox) *analyzePlanBox {
	if box == nil || math.IsNaN(box.X) || math.IsNaN(box.Y) || math.IsNaN(box.Width) || math.IsNaN(box.Height) ||
		math.IsInf(box.X, 0) || math.IsInf(box.Y, 0) || math.IsInf(box.Width, 0) || math.IsInf(box.Height, 0) ||
		box.X < 0 || box.Y < 0 || box.Width <= 0 || box.Height <= 0 || box.X+box.Width > 100 || box.Y+box.Height > 100 {
		return nil
	}
	copy := *box
	return &copy
}

func conflictingDocumentPage(a, b documentPageIdentity) bool {
	return a.Source != "" && b.Source != "" && a.Source != b.Source || a.Page > 0 && b.Page > 0 && a.Page != b.Page
}

func mergeDocumentPageIdentity(a, b documentPageIdentity) documentPageIdentity {
	if a.Key == "" {
		return b
	}
	if a.Source == "" {
		a.Source = b.Source
	}
	if a.Page == 0 {
		a.Page = b.Page
	}
	return a
}

func plannedDocumentImageCount(state *model.AgentTaskState) (int, error) {
	if state == nil || len(state.Plan) == 0 {
		return 0, nil
	}
	var plan struct {
		Images []struct {
			ArtifactID string `json:"artifact_id"`
		} `json:"images"`
	}
	if err := json.Unmarshal(state.Plan, &plan); err != nil {
		return 0, err
	}
	seen := make(map[string]bool, len(plan.Images))
	for _, image := range plan.Images {
		if !runArtifactID.MatchString(image.ArtifactID) || seen[image.ArtifactID] {
			return 0, ErrToolResultInvalid
		}
		seen[image.ArtifactID] = true
	}
	return len(plan.Images), nil
}

func managedDocumentImageCount(state *model.AgentTaskState) (int, error) {
	goal, err := loadDesignGoal(state)
	if err != nil {
		return 0, err
	}
	if goal.Version == 0 {
		return 0, nil // Legacy text-only documents remain compatible.
	}
	if len(goal.Items) == 0 {
		return 0, ErrToolResultInvalid
	}
	return len(goal.Items), nil
}

const reviewCopySuffix = "（复核版）"

// A retry may recover only the same document purpose, never another parent.
func completeDocumentFor(in ToolInvocation, doc *model.AgentDocument) (ToolOutcome, error) {
	run := in.Claim.Run
	if doc == nil || doc.ParentDocumentNo != in.SpatialParent || in.SpatialParent != "" && doc.DocumentNo == in.SpatialParent ||
		doc.RunID != 0 && doc.RunID != run.ID || doc.UserID != 0 && doc.UserID != run.UserID || doc.ConversationID != 0 && doc.ConversationID != run.ConversationID ||
		strings.HasSuffix(doc.Title, "（草稿）") != (in.DraftGoalVersion != 0) {
		return buildDocumentFailure("document_unavailable"), nil
	}
	return buildDocumentComplete(doc)
}

func buildDocumentComplete(doc *model.AgentDocument) (ToolOutcome, error) {
	if doc == nil || doc.DocumentNo == "" {
		return buildDocumentFailure("document_unavailable"), nil
	}
	out, err := json.Marshal(map[string]any{"document_no": doc.DocumentNo, "version_no": doc.VersionNo, "title": doc.Title})
	if err != nil {
		return ToolOutcome{}, err
	}
	return ToolOutcome{Status: "completed", Output: out}, nil
}

const proposalRenderMode = "full"

func buildDocumentFailure(code string) ToolOutcome {
	return ToolOutcome{Status: "failed", ErrorCode: code, ErrorMessage: runProcessorMessage(code)}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := []byte{}
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}
