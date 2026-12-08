package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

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
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Content string `json:"content"`
}

type proposalPage struct {
	Title      string `json:"title"`
	Image      string `json:"image,omitempty"`
	Note       string `json:"note,omitempty"`
	ArtifactID string `json:"artifact_id,omitempty"`
}

// proposalSnapshot is the contract shared with designproposalpdf/render.py.
type proposalSnapshot struct {
	Title    string                       `json:"title"`
	Subtitle string                       `json:"subtitle,omitempty"`
	Date     string                       `json:"date,omitempty"`
	Sections []proposalSection            `json:"sections"`
	Pages    []proposalPage               `json:"pages"`
	Assets   map[string]map[string]string `json:"assets"`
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
	// Images and AssetRoot let the renderer see produced result images. Both
	// optional: without them the document still assembles its text sections.
	Images DocumentImageReader
	// ImageSource is an alternative to Images that binds ownership at call
	// time; production uses it with the run's user/conversation.
	ImageSource func(context.Context, int64, int64, string) ([]byte, error)
	AssetRoot   string
}

func NewBuildDocumentTool(renderer ProposalRenderer) *BuildDocumentTool {
	return &BuildDocumentTool{renderer: renderer}
}

func (*BuildDocumentTool) Definitions() []ToolDefinition {
	return []ToolDefinition{{Name: "build_document", Description: "把本会话已经保存的章节和图片成果汇编成一份 PDF 方案册。title 是方案标题，subtitle 与 date 可选。只收录已有的内容，缺少的部分留空；重做后再汇编会保留旧版本。", Parameters: json.RawMessage(buildDocumentParameters)}}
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
// assets map the Python renderer expects. A missing image is skipped, never
// fatal: the text sections still form a document.
func (t *BuildDocumentTool) prepareAssets(ctx context.Context, state *model.AgentTaskState, root string, userID, conversationID int64) map[string]map[string]string {
	out := map[string]map[string]string{}
	if t == nil || (t.Images == nil && t.ImageSource == nil) || root == "" || state == nil || len(state.Plan) == 0 {
		return out
	}
	var plan struct {
		Images []struct {
			ArtifactID string `json:"artifact_id"`
		} `json:"images"`
	}
	if json.Unmarshal(state.Plan, &plan) != nil {
		return out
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
			continue
		}
		name := "artifact-" + image.ArtifactID + ".png"
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			continue
		}
		out[name] = map[string]string{"path": path}
	}
	return out
}

// buildSnapshot projects the task progress into the renderer's contract.
// Images are filled in by Publish: no private object key is made by the model.
func (t *BuildDocumentTool) buildSnapshot(state *model.AgentTaskState, title string, assets map[string]map[string]string) (proposalSnapshot, error) {
	if state == nil || title == "" {
		return proposalSnapshot{}, ErrToolResultInvalid
	}
	out := proposalSnapshot{Title: title, Sections: []proposalSection{}, Pages: []proposalPage{}, Assets: assets}
	if len(state.Document) > 0 {
		var doc struct {
			Sections []proposalSection `json:"sections"`
		}
		if json.Unmarshal(state.Document, &doc) != nil {
			return proposalSnapshot{}, ErrToolResultInvalid
		}
		out.Sections = doc.Sections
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
			Images []struct {
				ArtifactID string `json:"artifact_id"`
				Purpose    string `json:"purpose"`
				StepName   string `json:"step_name"`
			} `json:"images"`
		}
		if json.Unmarshal(state.Plan, &plan) == nil {
			for _, image := range plan.Images {
				title := image.StepName
				if title == "" {
					title = "设计效果图"
				}
				page := proposalPage{Title: title, ArtifactID: image.ArtifactID}
				if assets != nil {
					if _, ok := assets["artifact-"+image.ArtifactID+".png"]; ok {
						page.Image = "artifact-" + image.ArtifactID + ".png"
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
	state, err := in.Tasks.Load(ctx, run.UserID, run.ConversationID)
	if err != nil {
		return ToolOutcome{}, err
	}
	assets := t.prepareAssets(ctx, state, t.AssetRoot, run.UserID, run.ConversationID)
	snap, err := t.buildSnapshot(state, args.title, assets)
	if err != nil {
		return buildDocumentFailure("image_arguments_invalid"), nil
	}
	snap.Subtitle, snap.Date = args.subtitle, args.date
	encoded, err := json.Marshal(snap)
	if err != nil {
		return ToolOutcome{}, err
	}
	pdf, err := t.renderer.Render(ctx, encoded, proposalRenderMode)
	if err != nil || len(pdf) == 0 {
		return buildDocumentFailure("document_unavailable"), nil
	}
	doc, err := t.Publish(ctx, in, pdf, args.title)
	if err != nil || doc == nil {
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
