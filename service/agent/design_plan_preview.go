package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"image"
	"log"
	"net/http"
	"strings"
	"time"

	cos "github.com/tencentyun/cos-go-sdk-v5"
	"service/model"
)

func (g *designGoal) needsPlanPreview(t DesignTarget) bool {
	if t.Kind != "room_render" || containsDesignID(g.PlanPreviews, t.pageKey()) {
		return false
	}
	for _, item := range g.Items {
		if item.Kind == "color_plan" && item.ID == t.pageKey() && item.ArtifactID != "" {
			return false
		}
	}
	return true
}

// A source PDF is immutable. Only the user-facing derivative gets a signed
// URL, never an object from the worker's /internal/ namespace.
func (s *COSAttachmentStorage) planPreviewKey(userID, conversationID int64, t DesignTarget) string {
	if !s.Ready() || userID <= 0 || conversationID <= 0 || !runAttachmentID.MatchString(t.Source) || t.Page < 1 || t.Page > 500 {
		return ""
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%s/%d", userID, conversationID, t.Source, t.Page)))
	return strings.TrimPrefix(fmt.Sprintf("%s/agent/plan-previews/%x.png", s.prefix, sum), "/")
}

// A missing PDF page or a storage timeout must not undo a paid room result.
// Do this once per selected page, outside DB locks and never on a GET.
func prepareDesignPlanPreview(ctx context.Context, in ToolInvocation) bool {
	if in.DesignTarget == nil || !in.DesignTarget.previewPage {
		return false
	}
	store, ok := in.Assets.(interface {
		savePlanPreview(context.Context, int64, int64, DesignTarget) error
	})
	if !ok {
		return false
	}
	if end, ok := ctx.Deadline(); ok && time.Until(end) < 4*time.Second {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	run := in.Claim.Run
	if err := store.savePlanPreview(ctx, run.UserID, run.ConversationID, *in.DesignTarget); err != nil {
		log.Printf("[甲第助手] 房间定位预览暂不可用 type=%T", err)
		return false
	}
	return true
}

func (s *COSInternalAssetStorage) savePlanPreview(ctx context.Context, userID, conversationID int64, t DesignTarget) error {
	key := s.base.planPreviewKey(userID, conversationID, t)
	if key == "" || t.Kind != "room_render" || t.Reference.MIMEType != "image/png" {
		return ErrUnavailable
	}
	source, err := s.GetOwned(ctx, userID, conversationID, t.Reference)
	if err != nil {
		return err
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(source))
	if err != nil || format != "png" || cfg.Width > readDocumentPageEdge || cfg.Height > readDocumentPageEdge {
		return ErrUnavailable
	}
	preview, _, err := thumbnailAtEdge(source, "image/png", 512)
	if err != nil {
		return err
	}
	_, err = s.base.client.Object.Put(ctx, key, bytes.NewReader(preview), &cos.ObjectPutOptions{
		ACLHeaderOptions:       &cos.ACLHeaderOptions{XCosACL: "private"},
		ObjectPutHeaderOptions: &cos.ObjectPutHeaderOptions{ContentType: "image/png", ContentLength: int64(len(preview)), CacheControl: "private, no-store"},
	})
	return err
}

func (s *QueryService) planPreviewURLs(ctx context.Context, record *model.AgentRunSnapshotRecord, g *designGoal, p *QueryDesignProgress) map[string]string {
	storage, ok := s.attachments.(*COSAttachmentStorage)
	if !ok || len(g.PlanPreviews) == 0 || len(record.DesignSources) == 0 {
		return nil
	}
	byID := map[string]bool{}
	for _, item := range p.Items {
		if item.Kind == "color_plan" && item.Artifact != nil && item.Artifact.PreviewURL != "" {
			byID[item.ID] = true
		}
	}
	plans := map[string]string{}
	for i, t := range g.Items {
		id := t.pageKey()
		if t.Kind != "room_render" || p.Items[i].Artifact == nil || byID[id] || !record.DesignSources[t.Source] || !containsDesignID(g.PlanPreviews, id) {
			continue
		}
		byID[id] = true
		key := storage.planPreviewKey(record.Run.UserID, record.Run.ConversationID, t)
		if key == "" {
			continue
		}
		url, err := storage.client.Object.GetPresignedURL2(ctx, http.MethodGet, key, 5*time.Minute, nil, true)
		if err != nil || url == nil || url.Scheme != "https" || len(url.String()) > 8192 {
			continue
		}
		plans[id] = url.String()
	}
	return plans
}
