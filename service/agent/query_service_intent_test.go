package agent

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"service/model"
)

func queryIntentFixture(t *testing.T) (model.AgentIntentRecord, string) {
	t.Helper()
	intent := model.AgentIntentRecord{Version: 1, Decision: "answer", Message: "本次只分析，不执行绘图。", Plan: model.AgentIntentPlan{
		Action: "analyze", Workflow: "general", Scope: "unspecified", Target: "分析需求", AnalysisOnly: true,
		AttachmentIDs: []string{}, Constraints: []string{"仅分析"}, ExpectedOutput: "text", MissingInputs: []string{},
	}}
	raw, err := json.Marshal(intent)
	if err != nil || model.ValidateAgentIntentRecord(intent) != nil {
		t.Fatal("invalid test intent")
	}
	return intent, string(raw)
}

func TestAgentQueryTextDoesNotAttachOldDesignDocuments(t *testing.T) {
	service, repo, _, _ := queryFixture()
	store := &queryDocumentsFixture{}
	service.SetDocuments(store)
	intent, _ := queryIntentFixture(t)
	intent.Plan.Domain = "general"
	raw, err := json.Marshal(intent)
	if err != nil {
		t.Fatal(err)
	}
	repo.snapshot.Run.DesignBriefJSON = string(raw)
	view, err := service.RunSnapshot(context.Background(), 41, repo.snapshot.Run.TaskNo)
	if err != nil || view.Intent == nil || view.Intent.Plan.Domain != "general" || store.userID != 0 || len(view.Documents) != 0 {
		t.Fatalf("ordinary text queried the design document store: user=%d err=%v", store.userID, err)
	}
}

func TestAgentQueryValidatedIntentSurvivesTerminalAndHistory(t *testing.T) {
	service, repo, _, _ := queryFixture()
	intent, raw := queryIntentFixture(t)
	repo.snapshot.Run.DesignBriefJSON = raw
	repo.detail.Runs[0].DesignBriefJSON = raw
	view, err := service.RunSnapshot(context.Background(), 41, repo.snapshot.Run.TaskNo)
	if err != nil || !reflect.DeepEqual(view.Intent, &intent) || view.Status != model.AgentRunStatusCompleted {
		t.Fatalf("terminal public intent: %v", err)
	}
	history, err := service.Conversation(context.Background(), 41, repo.snapshot.Run.ConversationNo, "", 3)
	if err != nil || len(history.Runs) != 1 || !reflect.DeepEqual(history.Runs[0].Intent, &intent) {
		t.Fatalf("history public intent: %v", err)
	}
	encoded, err := json.Marshal(view)
	if err != nil || !strings.Contains(string(encoded), `"intent":`) || strings.Contains(string(encoded), "design_brief_json") || strings.Contains(string(encoded), "DesignBriefJSON") {
		t.Fatal("public intent contract missing or raw field exposed")
	}
}

func TestAgentQueryLegacyOrMaliciousIntentIsOmitted(t *testing.T) {
	_, valid := queryIntentFixture(t)
	for _, test := range []struct{ name, raw string }{
		{"empty", ""},
		{"legacy", `{"private_notes":"INTENT_PRIVATE_SECRET"}`},
		{"null", "null"},
		{"duplicate_decision", strings.Replace(valid, `"decision":"answer"`, `"decision":"execute","decision":"answer"`, 1)},
		{"duplicate_nested_action", strings.Replace(valid, `"action":"analyze"`, `"action":"generate","action":"analyze"`, 1)},
		{"invalid_utf8", strings.Replace(valid, "分析需求", string([]byte{0xff}), 1)},
		{"invalid_json", "INTENT_PRIVATE_SECRET"},
		{"unknown_field", strings.TrimSuffix(valid, "}") + `,"provider_key":"INTENT_PRIVATE_SECRET"}`},
		{"trailing_document", valid + ` {"private":"INTENT_PRIVATE_SECRET"}`},
		{"invalid_version", strings.Replace(valid, `"version":1`, `"version":99`, 1)},
		{"invalid_decision", strings.Replace(valid, `"decision":"answer"`, `"decision":"execute"`, 1)},
		{"invalid_source", strings.Replace(valid, `"source_artifact_id":""`, `"source_artifact_id":"INTENT_PRIVATE_SECRET"`, 1)},
		{"oversized", strings.Repeat("INTENT_PRIVATE_SECRET", model.AgentIntentMaxBytes)},
	} {
		t.Run(test.name, func(t *testing.T) {
			service, repo, _, _ := queryFixture()
			repo.snapshot.Run.DesignBriefJSON = test.raw
			repo.detail.Runs[0].DesignBriefJSON = test.raw
			view, err := service.RunSnapshot(context.Background(), 41, repo.snapshot.Run.TaskNo)
			if err != nil || view.Intent != nil || view.AssistantMessage.ContentText == "" {
				t.Fatalf("invalid legacy intent broke readable snapshot: %v", err)
			}
			history, err := service.Conversation(context.Background(), 41, repo.snapshot.Run.ConversationNo, "", 3)
			if err != nil || len(history.Runs) != 1 || history.Runs[0].Intent != nil {
				t.Fatalf("invalid legacy intent broke history: %v", err)
			}
			encoded, err := json.Marshal(view)
			if err != nil || strings.Contains(string(encoded), `"intent":`) || strings.Contains(string(encoded), "INTENT_PRIVATE_SECRET") {
				t.Fatal("invalid historical intent escaped to the public view")
			}
		})
	}
}

func TestAgentQueryIntentBusinessErrorsRemainExplicit(t *testing.T) {
	for _, code := range []string{"intent_invalid", "intent_tool_forbidden", "workflow_unavailable"} {
		t.Run(code, func(t *testing.T) {
			service, repo, _, _ := queryFixture()
			repo.snapshot.Run.Status = model.AgentRunStatusFailed
			repo.snapshot.Run.ErrorCode = code
			view, err := service.RunSnapshot(context.Background(), 41, repo.snapshot.Run.TaskNo)
			if err != nil || view.ErrorCode != code || view.ErrorMessage == "" || view.Retryable {
				t.Fatalf("intent failure lost its bounded business meaning: %v", err)
			}
		})
	}
}
