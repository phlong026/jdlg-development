package tracking

import (
	"context"
	"testing"
	"time"
)

func TestProjectNoteLiveSharingGateAndRollbackRecovery(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, note, firstVersion, _ := seedProjectNote(t, s, designer, 101)

	disabled := ProjectNoteLiveSharingValue(false)
	enabled := ProjectNoteLiveSharingValue(true)
	s.Config.ProjectNoteLiveSharing = disabled
	if _, err := s.ProjectNoteCreateLiveShare(ctx, designer, firstVersion.ID, s.Now().Add(time.Hour), "gate-live-key"); err == nil {
		t.Fatal("disabled gate issued a live share")
	}
	fixed, err := s.ProjectNoteCreateShare(ctx, designer, firstVersion.ID, s.Now().Add(time.Hour), "gate-fixed-key")
	if err != nil || fixed.Live {
		t.Fatalf("disabled-gate fixed share = %#v err=%v", fixed, err)
	}

	s.Config.ProjectNoteLiveSharing = enabled
	live, err := s.ProjectNoteCreateLiveShare(ctx, designer, firstVersion.ID, s.Now().Add(time.Hour), "gate-rollback-live-key")
	if err != nil || !live.Live {
		t.Fatalf("enabled-gate live share = %#v err=%v", live, err)
	}
	before, err := s.ProjectNoteGetProject(ctx, designer, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.Config.ProjectNoteLiveSharing = disabled
	if _, err = s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "二版", Body: "二版正文", BodyFormat: "plain"}, note.Revision); err != nil {
		t.Fatal(err)
	}
	fixedView, err := s.ProjectNoteReadShare(ctx, fixed.Token, 101)
	if err != nil || fixedView.Version.ID != firstVersion.ID || fixedView.Share.Live {
		t.Fatalf("fixed share followed live pointer: view=%#v err=%v", fixedView, err)
	}
	rolledBack, err := s.ProjectNoteReadShare(ctx, live.Token, 101)
	if err != nil || rolledBack.Version.ID != firstVersion.ID || rolledBack.Share.Live {
		t.Fatalf("rollback view = %#v err=%v", rolledBack, err)
	}
	for _, expected := range []*string{nil, &firstVersion.ID} {
		if _, err = s.ProjectNoteAddFeedbackWithSatisfactionAndVersion(ctx, live.Token, 101, "回退互动", "", "gate-rollback-feedback", expected); err == nil {
			t.Fatal("rollback live share accepted an interaction")
		}
	}
	if _, err = s.ProjectNoteCatchUpLiveShares(ctx, designer, project.ID); err == nil {
		t.Fatal("catch-up ran while the release gate was disabled")
	}

	s.Config.ProjectNoteLiveSharing = enabled
	recovered, err := s.ProjectNoteCatchUpLiveShares(ctx, designer, project.ID)
	if err != nil || recovered.Updated != 1 {
		t.Fatalf("catch-up result = %#v err=%v", recovered, err)
	}
	liveView, err := s.ProjectNoteReadShare(ctx, live.Token, 101)
	if err != nil || liveView.Version.ID == firstVersion.ID || liveView.Version.Revision != note.Revision+1 || !liveView.Share.Live {
		t.Fatalf("recovered live view = %#v err=%v", liveView, err)
	}
	after, err := s.ProjectNoteGetProject(ctx, designer, project.ID)
	if err != nil || after.CurrentVersionID != before.CurrentVersionID || after.Status != before.Status || after.Revision != before.Revision {
		t.Fatalf("catch-up changed project state: before=%#v after=%#v err=%v", before, after, err)
	}
}

func TestProjectNoteLiveConfigDefaultsFailClosed(t *testing.T) {
	t.Setenv(ProjectNoteLiveSharingEnv, "")
	if *LoadConfigProjectNoteLiveSharing() {
		t.Fatal("omitted live-sharing environment opened the release gate")
	}
	t.Setenv(ProjectNoteLiveSharingEnv, "true")
	if !*LoadConfigProjectNoteLiveSharing() {
		t.Fatal("explicit true did not open the release gate")
	}
}
