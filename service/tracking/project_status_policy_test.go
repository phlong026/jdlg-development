package tracking

import (
	"testing"
	"time"
)

func TestConfirmedProjectOnlyConfirmerMayReopen(t *testing.T) {
	for _, action := range []string{"initial", "revising", "draft", "video", "freeze", "archive", "archived-draft", "archived-freeze"} {
		t.Run(action, func(t *testing.T) {
			ctx := t.Context()
			s, designer, _ := projectNoteFixture(t)
			project, note, version, share := seedProjectNote(t, s, designer, 101)
			if err := s.ProjectNoteSetConfirmer(ctx, designer, project.ID, 101); err != nil {
				t.Fatal(err)
			}
			receipt, err := s.ProjectNoteConfirmShare(ctx, share.Token, 101, "owner-confirmed-current", version.ID)
			if err != nil {
				t.Fatal(err)
			}
			get := func() ProjectNoteProject {
				t.Helper()
				p, err := s.ProjectNoteGetProject(ctx, designer, project.ID)
				if err != nil {
					t.Fatal(err)
				}
				return p
			}
			update := func(target string) error {
				t.Helper()
				p := get()
				_, err := s.ProjectNoteUpdateProject(ctx, designer, p.ID, ProjectNoteProjectUpdate{ExpectedRevision: p.Revision, Status: &target, Name: stringPointer("变更")})
				return err
			}
			if action == "archive" || action == "archived-draft" || action == "archived-freeze" {
				if err = update("archived"); err != nil {
					t.Fatal(err)
				}
				if get().Status != "archived" {
					t.Fatal("archive did not take effect")
				}
			}
			before := get()
			switch action {
			case "initial", "revising":
				if err = update(action); err == nil {
					t.Errorf("designer reset a confirmed project to %s", action)
				}
			case "draft", "archived-draft":
				saved, err := s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "仍可保存草稿", Body: "保留确认回执", BodyFormat: "plain"}, note.Revision)
				if err != nil || saved.Revision != note.Revision+1 {
					t.Fatalf("draft not saved: %v", err)
				}
			case "video":
				video := Asset{ID: "private-video-0001", Kind: "video", MIME: "video/mp4", URL: projectNoteMediaURL(project.ID, "private-video-0001"), Width: 1280, Height: 720}
				op, _, err := s.ProjectNotePrepareMedia(ctx, designer, project.ID, video, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "ai_video_studio")
				if err != nil {
					t.Fatal(err)
				}
				if _, err = s.ProjectNoteFinalizeMedia(ctx, designer, project.ID, video.ID, op); err != nil {
					t.Fatal(err)
				}
				input := AIVideoStudioProjectNoteAdoption{DraftInstanceID: "note-draft-0001", SourceMediaID: "studio-media-0001", SourceTaskID: "studio-task-0001", ProjectID: project.ID, NoteID: note.ID, ExpectedRevision: note.Revision, InsertAt: 1, MediaID: video.ID}
				saved, err := s.AdoptAIVideoStudioProjectNote(ctx, designer, input)
				if err != nil || saved.Revision != note.Revision+1 {
					t.Fatalf("video not saved: %v", err)
				}
			case "freeze", "archived-freeze":
				newer, err := s.ProjectNoteFreezeVersion(ctx, designer, note.ID, note.Revision)
				if err != nil || newer.ID == version.ID {
					t.Fatalf("independent snapshot failed: %v", err)
				}
			case "archive":
				if err = update("initial"); err == nil {
					t.Fatal("archive jumped to initial")
				}
				if err = update("revising"); err != nil {
					t.Fatal(err)
				}
				if get().Status != "revising" {
					t.Fatal("failed to reopen archive")
				}
			}
			after := get()
			if action != "archive" && (after.Status != before.Status || after.CurrentVersionID != before.CurrentVersionID || after.Revision != before.Revision || after.Name != before.Name) {
				t.Errorf("protected state changed %s/%d -> %s/%d", before.Status, before.Revision, after.Status, after.Revision)
			}
			replay, err := s.ProjectNoteConfirmShare(ctx, share.Token, 101, "owner-confirmed-current", version.ID)
			if err != nil || replay.ID != receipt.ID || replay.ConfirmedAt != receipt.ConfirmedAt || get().Status != after.Status {
				t.Fatalf("receipt changed on replay: %v", err)
			}
		})
	}
}

func TestConfirmedProjectExplicitReplacementRequiresLatestOwnerDecision(t *testing.T) {
	ctx := t.Context()
	s, designer, _ := projectNoteFixture(t)
	project, _, a, shareA := seedProjectNote(t, s, designer, 101)
	if err := s.ProjectNoteSetConfirmer(ctx, designer, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	receipt, err := s.ProjectNoteConfirmShare(ctx, shareA.Token, 101, "owner-first-approval", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	get := func() ProjectNoteProject {
		t.Helper()
		p, err := s.ProjectNoteGetProject(ctx, designer, project.ID)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	approved := get()
	freeze := func(title string) (string, string) {
		t.Helper()
		n, err := s.ProjectNoteCreateNote(ctx, designer, project.ID, ProjectNoteDraft{Title: title, Body: title, BodyFormat: "plain"})
		if err != nil {
			t.Fatal(err)
		}
		v, err := s.ProjectNoteFreezeVersion(ctx, designer, n.ID, n.Revision)
		if err != nil {
			t.Fatal(err)
		}
		link, err := s.ProjectNoteCreateShare(ctx, designer, v.ID, s.Now().Add(time.Hour), "link-for-"+title)
		if err != nil {
			t.Fatal(err)
		}
		return link.Token, v.ID
	}
	b, bID := freeze("proposal-b")
	c, cID := freeze("proposal-c")
	if _, err := s.ProjectNoteConfirmShare(ctx, c, 202, "wrong-account-confirm", cID); err == nil {
		t.Fatal("non-confirmer approved proposal")
	}
	if _, err := s.ProjectNoteConfirmShare(ctx, b, 101, "approve-old-b", bID); err != nil {
		t.Fatal(err)
	}
	if p := get(); p.CurrentVersionID != a.ID || p.Status != "confirmed" || p.Revision != approved.Revision {
		t.Fatal("older proposal replaced current confirmation")
	}
	if _, err := s.ProjectNoteConfirmShare(ctx, c, 101, "approve-current-c", cID); err != nil {
		t.Fatal(err)
	}
	if p := get(); p.CurrentVersionID != cID || p.Status != "confirmed" || p.Revision != approved.Revision+1 {
		t.Fatal("explicit owner confirmation did not select the latest proposal")
	}
	if old, err := s.ProjectNoteConfirmShare(ctx, shareA.Token, 101, "owner-first-approval", a.ID); err != nil || old.ID != receipt.ID || get().CurrentVersionID != cID {
		t.Fatal("historical receipt changed selection", err)
	}
}
