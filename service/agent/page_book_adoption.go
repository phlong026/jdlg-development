package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	"service/model"
)

// Local drafts predate the authenticated shared journal. A matching owner
// and a well-formed digest do not prove which task supplied the images.
// This check is read-only with respect to the draft, storage and database.
func (s *PageBookService) verifyLegacy(ctx context.Context, r model.AgentQueryRun, dir string, b bookState) error {
	if s.source == nil || !bookDigest(b.Binding) || b.Shared || b.View.Archived || b.Owner != r.UserID || b.View.TaskNo != r.TaskNo || s.directory(r) != dir {
		return ErrProposalPDFInvalid
	}
	now, source, err := s.editionSource(ctx, r, b.Binding)
	if err != nil {
		return err
	}
	if source == nil || bookBinding(now) != b.Binding {
		return model.ErrAgentRunConflict
	}
	if !b.matchesLegacyOutline(now) {
		return ErrProposalPDFInvalid
	}
	if b.Source != nil {
		if len(b.Assets) != 0 || len(b.Snapshot.Assets) != 0 || b.View.Done != 0 {
			return ErrProposalPDFInvalid
		}
		want, err := json.Marshal(source)
		if err != nil {
			return err
		}
		got, err := json.Marshal(b.Source)
		if err != nil || !bytes.Equal(got, want) {
			return model.ErrAgentRunConflict
		}
		return nil
	}
	// After staging, the old journal no longer contains Source. Recreate the
	// trusted assets separately, without overwriting even one unsynced byte.
	if s.prepare == nil || len(b.Assets) == 0 || len(b.Snapshot.Assets) != len(b.Assets) {
		return ErrProposalPDFInvalid
	}
	assetsDir := filepath.Join(dir, "assets")
	if info, err := os.Lstat(assetsDir); err != nil || !info.IsDir() {
		return ErrProposalPDFInvalid
	}
	tmp, err := os.MkdirTemp(dir, ".verify-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	verified, err := s.prepare(ctx, r, source, tmp)
	if err != nil {
		return err
	}
	if len(verified) != len(b.Assets) {
		return ErrProposalPDFInvalid
	}
	for key, sum := range b.Assets {
		path := b.Snapshot.Assets[key]["path"]
		if !proposalAssetKey.MatchString(key) || !bookDigest(sum) || filepath.Dir(path) != assetsDir || verified[key]["path"] == "" {
			return ErrProposalPDFInvalid
		}
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
			return ErrProposalPDFInvalid
		}
		for _, p := range []string{path, verified[key]["path"]} {
			if h, err := bookFileHash(p, ""); err != nil || h != sum {
				return ErrProposalPDFInvalid
			}
		}
	}
	return nil
}

func (b bookState) matchesLegacyOutline(now proposalSnapshot) bool {
	v := b.View
	candidate := b.Snapshot
	if v.Revision < 1 || v.Current < 0 || v.Current > v.Total || b.Single < 0 || b.Single > v.Total || len(candidate.Sections) != len(now.Sections) {
		return false
	}
	switch v.Status {
	case "outline", "running", "paused", "failed", "ready", "merging", "completed":
	default:
		return false
	}
	// Only section text can be edited. Reconstruct the immutable input without
	// mutating either the editable snapshot or its independently stored view.
	candidate.Assets = nil
	candidate.Sections = slices.Clone(candidate.Sections)
	edited := 0
	for i, part := range candidate.Sections {
		if original := now.Sections[i].Content; part.Content != original {
			if !validBookEdit(part.Content) {
				return false
			}
			edited++
			candidate.Sections[i].Content = original
		}
	}
	if edited >= v.Revision || bookBinding(candidate) != b.Binding {
		return false
	}
	outline, err := bookOutline(v.TaskNo, b.Snapshot)
	if err != nil || outline.Title != v.Title || outline.ReviewNote != v.ReviewNote || outline.Total != v.Total {
		return false
	}
	passed := 0
	for i, want := range outline.Pages {
		p := v.Pages[i]
		if p.Number != want.Number || p.Title != want.Title || p.TargetID != want.TargetID || p.Kind != want.Kind || !slices.Equal(p.Sections, want.Sections) {
			return false
		}
		switch p.Status {
		case "passed":
			if p.Version < 1 || len(p.Checks) == 0 {
				return false
			}
			passed++
		case "pending", "running", "failed":
			if p.Locked {
				return false
			}
		default:
			return false
		}
	}
	return passed == v.Done && (passed == v.Total || v.Status != "ready" && v.Status != "merging" && v.Status != "completed")
}
