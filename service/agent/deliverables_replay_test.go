package agent

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"unicode"

	"service/model"
)

var ErrPackageLimit = errors.New("deliverable package exceeds capacity")

type deliverableReader interface {
	Get(context.Context, string, int64) ([]byte, error)
}

// The four-floor replay verifies the complete package independently. No
// package download is registered by the page-book service.
type DeliverableService struct {
	Queries     *QueryService
	Images, PDF deliverableReader
	Assets      InternalAssetStore
	Docs        interface {
		GetOwned(context.Context, int64, int64, string) (*model.AgentDocument, error)
	}
}

// The ID and version prefix distinguish two rooms with the same name.
// No label can introduce a path segment, control character or traversal.
func packageLabel(label string) string {
	var out strings.Builder
	for _, r := range label {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || r == '·' || r == '-' {
			out.WriteRune(r)
		}
		if out.Len() >= 96 {
			break
		}
	}
	return out.String()
}

// Write to a private temporary file. The caller sends it only after Close
// has successfully finalized the ZIP, so no partial bundle is downloadable.
func (s DeliverableService) Write(ctx context.Context, out io.Writer, owner int64, task, page string) error {
	if owner <= 0 || !runTaskID.MatchString(task) || s.Queries == nil || s.Images == nil {
		return model.ErrAgentRunInvalid
	}
	r, err := s.Queries.repo.OwnedRunSnapshot(ctx, owner, task)
	if err != nil {
		return err
	}
	if r == nil || r.Run.UserID != owner || r.Run.TaskNo != task {
		return model.ErrAgentRunNotFound
	}
	intent, _ := model.ParseAgentIntentRecord(r.Run.DesignBriefJSON)
	var g designGoal
	if r.Run.Status != model.AgentRunStatusCompleted || !intent.MayHaveDesignProgress() || json.Unmarshal(r.DesignGoal, &g) != nil ||
		g.LastRun != r.Run.ID || g.Version < 1 || g.Version > g.LastRun || !designWorkflow(g.Intent.Workflow) || g.SelectionPending ||
		len(g.Items) == 0 || len(g.Items) > model.MaxAgentQueryDesignItems || !g.imagesReady() {
		return model.ErrAgentRunConflict
	}
	sources := map[string]model.AgentQueryArtifact{}
	for _, group := range [][]model.AgentQueryArtifact{r.Artifacts, r.DesignArtifacts} {
		for _, a := range group {
			sources[a.Record.Artifact.ArtifactNo] = a
		}
	}
	if r.SourceArtifact != nil {
		sources[r.SourceArtifact.Record.Artifact.ArtifactNo] = *r.SourceArtifact
	}
	// A private replacement is not a deliverable. This workflow never
	// promotes repair candidates, even when an older goal contains one.
	private := map[string]bool{}
	if g.Spatial != nil {
		for _, issue := range g.Spatial.Issues {
			if issue.Candidate != "" {
				private[issue.Candidate] = true
			}
		}
	}
	z := zip.NewWriter(out)
	var total int64
	write := func(name string, data []byte) error {
		total += int64(len(data))
		if total > 180<<20 {
			return ErrPackageLimit
		}
		h := &zip.FileHeader{Name: name, Method: zip.Store, Modified: r.Run.UpdatedAt}
		w, err := z.CreateHeader(h)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	seen := map[string]bool{}
	count := 0
	for _, t := range g.Items {
		if !t.matchesSource(g.Sources) || seen[t.ID] || seen[t.ArtifactID] || t.Editing {
			return model.ErrAgentRunConflict
		}
		seen[t.ID], seen[t.ArtifactID] = true, true
		if page != "" && page != t.pageKey() {
			continue
		}
		a, ok := sources[t.ArtifactID]
		if !ok || a.Record.Artifact.RunID > r.Run.ID || private[t.ArtifactID] || t.RunID != 0 && a.Record.Artifact.RunID != t.RunID {
			return model.ErrAgentArtifactNotFound
		}
		if _, err = s.Queries.artifact(ctx, owner, r.Run.ConversationID, 0, a); err != nil {
			return err
		}
		obj := a.Record.Metadata.Raw
		if total+obj.Size > 180<<20 {
			return ErrPackageLimit
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		raw, err := s.Images.Get(ctx, obj.ObjectKey, obj.Size)
		if err != nil || int64(len(raw)) != obj.Size || fmt.Sprintf("%x", sha256.Sum256(raw)) != obj.SHA256 {
			return ErrUnavailable
		}
		name := fmt.Sprintf("%s/%s-%s-v%d%s", t.pageKey(), t.ID, packageLabel(t.Label), a.Record.Artifact.VersionNo, path.Ext(obj.ObjectKey))
		corrected, err := exportedPlan(ctx, s.Assets, owner, r.Run.ConversationID, &g, t, obj.SHA256)
		if err != nil {
			return err
		}
		if corrected != nil {
			name = strings.TrimSuffix(name, path.Ext(name)) + "-校正.png"
			raw = corrected
		}
		if err = write(name, raw); err != nil {
			return err
		}
		count++
	}
	if count == 0 {
		return model.ErrAgentRunNotFound
	}
	if page == "" && designPDF(g.Intent) {
		if !model.IsAgentDocumentNo(g.Document) || s.Docs == nil || s.PDF == nil {
			return model.ErrAgentRunConflict
		}
		doc, err := s.Docs.GetOwned(ctx, owner, r.Run.ConversationID, g.Document)
		if err != nil || doc == nil || doc.DocumentNo != g.Document || doc.UserID != owner || doc.ConversationID != r.Run.ConversationID || doc.RunID <= 0 || doc.RunID > r.Run.ID || doc.VersionNo < 1 || !doc.OwnsPDF() {
			return model.ErrAgentRunConflict
		}
		if g.ExportedPlans != nil && doc.RunID != g.ExportedPlans.RunID {
			return model.ErrAgentRunConflict
		}
		pdf, err := s.PDF.Get(ctx, doc.ObjectKey, model.AgentDocumentMaxPDFBytes)
		suffix := proposalObjectPrefix(owner, doc.ConversationID, doc.RunID) + fmt.Sprintf("%x.pdf", sha256.Sum256(pdf))
		if err != nil || !bytes.HasPrefix(pdf, []byte("%PDF-")) || !strings.HasSuffix("/"+doc.ObjectKey, "/"+suffix) {
			return ErrUnavailable
		}
		if err = write(fmt.Sprintf("设计方案-v%d.pdf", doc.VersionNo), pdf); err != nil {
			return err
		}
	}
	return z.Close()
}
