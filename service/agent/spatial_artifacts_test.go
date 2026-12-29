package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"service/model"
)

func spatialArtifactFixture(t *testing.T) (*QueryService, *queryRepoFixture, designGoal, *querySignerFixture) {
	t.Helper()
	service, record, g, signer := designQueryFixture(t)
	repo := service.repo.(*queryRepoFixture)
	g.Items = g.Items[:2]
	g.Document = publishedDesignNo
	g.Quote.Code = "1234567890"
	original := record.DesignArtifacts[0]
	original.Record.Artifact.ArtifactNo = "art_" + strings.Repeat("6", 32)
	g.Items[1].ArtifactID, g.Items[1].RunID = original.Record.Artifact.ArtifactNo, original.Record.Artifact.RunID
	record.DesignArtifacts = append(record.DesignArtifacts, original)
	candidate := record.Artifacts[0]
	g.Spatial = &spatialState{Status: "rechecking", Total: 1, Checked: 1, Limit: 1, Attempts: 1, Issues: []spatialIssue{{TargetID: g.Items[1].ID, Status: "repairing", Candidate: candidate.Record.Artifact.ArtifactNo, RunID: record.Run.ID, Execution: "internal"}}}
	record.Messages[0].ContentText = "空间核验 " + strings.Repeat("a", 32) + " 1 20"
	record.Run.IsCurrent = true
	record.Run.Status = model.AgentRunStatusExecutingTool
	repo.detail.Runs[0] = record.Run
	repo.detail.Conversation.LastRunID = record.Run.ID
	repo.list.Items[0].LastRunID = record.Run.ID
	return service, repo, g, signer
}

func TestSpatialArtifactsPrivateUntilPublication(t *testing.T) {
	for _, status := range []string{"awaiting_receipt", "rechecking", "needs_review", "publishing", "completed", "no_goal"} {
		t.Run(status, func(t *testing.T) {
			s, repo, g, signer := spatialArtifactFixture(t)
			current := repo.snapshot
			original := g.Items[1].ArtifactID
			switch status {
			case "awaiting_receipt":
				g.Spatial.Status = "repairing"
				g.Spatial.Issues[0].Candidate = ""
			case "needs_review":
				g.Spatial.Status = status
				g.Spatial.Issues[0].Status = "unresolved"
				current.Run.Status = model.AgentRunStatusCompleted
			case "publishing", "completed":
				g.Spatial.Status = "publishing"
				g.Spatial.Issues[0].Status = "repaired"
				g.Spatial.Repaired = 1
				if status == "completed" {
					if err := g.applySpatialCandidates(); err != nil {
						t.Fatal(err)
					}
					g.Spatial.Status = status
					current.Run.Status = model.AgentRunStatusCompleted
				}
			case "no_goal":
				g = designGoal{}
			}
			v := queryDesignRun(t, s, current, g)
			if status == "completed" {
				if len(v.Artifacts) != 1 || v.DesignProgress == nil || v.DesignProgress.Completed != 2 || v.DesignProgress.Items[1].Artifact == nil || v.DesignProgress.Items[1].Artifact.ArtifactID != v.Artifacts[0].ArtifactID {
					t.Fatalf("published repair missing: %+v %+v", v.Artifacts, v.DesignProgress)
				}
				return
			}
			if len(v.Artifacts) > 0 {
				t.Fatal("candidate escaped into ordinary results before publication")
			}
			if status == "no_goal" {
				if len(signer.keys) != 0 {
					t.Fatal("signed unverified candidate without a receipt")
				}
				return
			}
			if v.DesignProgress == nil || v.DesignProgress.Completed != 2 || v.DesignProgress.Items[1].Artifact == nil || v.DesignProgress.Items[1].Artifact.ArtifactID != original || len(signer.keys) != 2 {
				t.Fatalf("original or number of signed previews changed: %+v %d", v.DesignProgress, len(signer.keys))
			}
		})
	}
}

func TestSpatialArtifactsHistoryPreservesOrdinaryTurns(t *testing.T) {
	service, repo, g, signer := spatialArtifactFixture(t)
	raw, _ := json.Marshal(g)
	detail := repo.detail
	detail.Conversation.DesignGoal = raw
	repo.list.Items[0].DesignGoal = raw
	prior := repo.snapshot.DesignArtifacts[1]
	priorRun := detail.Runs[0]
	priorRun.ID, priorRun.TaskNo, priorRun.Status = prior.Record.Artifact.RunID, prior.TaskNo, model.AgentRunStatusCompleted
	detail.Runs = append(detail.Runs, priorRun)
	detail.Messages = append(detail.Messages, model.AgentQueryMessage{Role: "user", TaskNo: prior.TaskNo, ContentText: "生成原图", SequenceNo: 3}, model.AgentQueryMessage{Role: "assistant", TaskNo: prior.TaskNo, ContentText: "已完成", SequenceNo: 4})
	detail.Artifacts = append(detail.Artifacts, prior)
	ctx := context.Background()
	history, err := service.Conversation(ctx, 41, detail.Conversation.ConversationNo, "", 3)
	if err != nil || len(history.Artifacts) != 1 || history.Artifacts[0].ArtifactID != prior.Record.Artifact.ArtifactNo || history.Conversation.CoverArtifact != nil || len(signer.keys) != 1 {
		t.Fatalf("unsafe history: shown=%d signed=%d cover=%v err=%v", len(history.Artifacts), len(signer.keys), history.Conversation.CoverArtifact != nil, err)
	}
	list, err := service.Conversations(ctx, 41, "", 3)
	if err != nil || len(list.Items) != 1 || list.Items[0].CoverArtifact != nil || len(signer.keys) != 1 {
		t.Fatalf("unsafe cover err=%v", err)
	}
}

func TestSpatialArtifactsOrdinaryUserTextDoesNotHideImages(t *testing.T) {
	for _, prompt := range []string{"继续核验空间", "重新编排方案册", "空间核验 普通聊天", "继续整套出图"} {
		s, repo, _, _ := queryFixture()
		repo.snapshot.Messages[0].ContentText = prompt
		snapshot, err := s.RunSnapshot(context.Background(), 41, repo.snapshot.Run.TaskNo)
		if err != nil || len(snapshot.Artifacts) != 1 {
			t.Fatalf("ordinary prompt %q lost its image", prompt)
		}
		detail, err := s.Conversation(context.Background(), 41, repo.snapshot.Run.ConversationNo, "", 3)
		if err != nil || len(detail.Artifacts) != 1 || detail.Conversation.CoverArtifact == nil {
			t.Fatalf("ordinary prompt %q lost its history", prompt)
		}
	}
}

func TestSpatialArtifactsContinuationAndHistoricalCoverRequireVerification(t *testing.T) {
	for _, auto := range []bool{false, true} {
		s, repo, _, signer := queryFixture()
		repo.snapshot.Messages[0].ContentText = "继续核验空间"
		for _, a := range []*model.AgentQueryArtifact{&repo.snapshot.Artifacts[0], &repo.detail.Artifacts[0], repo.detail.Conversation.CoverArtifact, repo.list.Items[0].CoverArtifact} {
			if auto {
				a.SpatialContinuation = true
			} else {
				a.SpatialCommand = "空间核验 " + strings.Repeat("b", 32) + " 1 5"
			}
		}
		ctx := context.Background()
		snapshot, err := s.RunSnapshot(ctx, 41, repo.snapshot.Run.TaskNo)
		if err != nil || len(snapshot.Artifacts) > 0 {
			t.Fatal("missing receipt exposed candidate", err)
		}
		history, err := s.Conversation(ctx, 41, repo.snapshot.Run.ConversationNo, "", 3)
		if err != nil || len(history.Artifacts) > 0 || history.Conversation.CoverArtifact != nil {
			t.Fatal("history exposed candidate after a new goal", err)
		}
		page, err := s.Conversations(ctx, 41, "", 3)
		if err != nil || len(page.Items) != 1 || page.Items[0].CoverArtifact != nil || len(signer.keys) != 0 {
			t.Fatal("cover exposed unpublished candidate", err)
		}
	}
}

func TestSpatialArtifactsPublishedInNextBatchRetainAcceptedVersion(t *testing.T) {
	s, repo, g, _ := spatialArtifactFixture(t)
	g.Spatial.Status = "publishing"
	g.Spatial.Repaired = 1
	g.Spatial.Issues[0].Status = "repaired"
	if err := g.applySpatialCandidates(); err != nil {
		t.Fatal(err)
	}
	g.Spatial.Status = "completed"
	accepted := repo.snapshot.Artifacts[0]
	accepted.SpatialContinuation = true
	// The automatic continuation publishes the image in a later run. Its
	// generating run is still the origin for history, child and download.
	g.LastRun++
	repo.snapshot.Run.ID = g.LastRun
	repo.snapshot.Run.TaskNo = "run_" + strings.Repeat("d", 32)
	repo.snapshot.Run.Status = model.AgentRunStatusCompleted
	repo.snapshot.Artifacts = nil
	repo.snapshot.DesignArtifacts = append(repo.snapshot.DesignArtifacts, accepted)
	repo.snapshot.Messages = append([]model.AgentQueryMessage(nil), repo.snapshot.Messages...)
	for i := range repo.snapshot.Messages {
		repo.snapshot.Messages[i].TaskNo = repo.snapshot.Run.TaskNo
	}
	repo.snapshot.Messages[0].ContentText = "重新编排方案册"
	v := queryDesignRun(t, s, repo.snapshot, g)
	if len(v.Artifacts) != 0 || v.DesignProgress == nil || v.DesignProgress.Completed != 2 || v.DesignProgress.Items[1].Artifact == nil || v.DesignProgress.Items[1].Artifact.ArtifactID != accepted.Record.Artifact.ArtifactNo {
		t.Fatalf("prior-batch publication lost: %+v", v.DesignProgress)
	}
	repo.detail.Conversation.DesignGoal = repo.snapshot.DesignGoal
	repo.detail.Conversation.CoverArtifact = &accepted
	repo.detail.Artifacts = []model.AgentQueryArtifact{accepted}
	history, err := s.Conversation(context.Background(), 41, repo.detail.Conversation.ConversationNo, "", 3)
	if err != nil || len(history.Artifacts) != 1 || history.Conversation.CoverArtifact == nil {
		t.Fatal("approved revision hidden from history", err)
	}
}
