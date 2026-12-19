package model

import (
	"encoding/json"
	"testing"
)

func TestGeneralDocumentIntentRecordIsExplicitAndIndependent(t *testing.T) {
	base := AgentIntentRecord{Version: 1, Decision: "execute", Plan: AgentIntentPlan{
		Domain: "general", Action: "generate", Workflow: "general_document", ExpectedOutput: "pdf", Scope: "single",
	}}
	raw, _ := json.Marshal(base)
	if got, err := ParseAgentIntentRecord(string(raw)); err != nil || got.MayHaveDesignProgress() {
		t.Fatalf("ordinary report should be an independent executable goal: %v", err)
	}
	for name, mutate := range map[string]func(*AgentIntentPlan){
		"domain":   func(p *AgentIntentPlan) { p.Domain = "architecture" },
		"legacy":   func(p *AgentIntentPlan) { p.Domain = "" },
		"text":     func(p *AgentIntentPlan) { p.ExpectedOutput = "text" },
		"missing":  func(p *AgentIntentPlan) { p.MissingInputs = []string{"报告原文"} },
		"source":   func(p *AgentIntentPlan) { p.SourceArtifactID = "art_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" },
		"multiple": func(p *AgentIntentPlan) { v := int64(2); p.ExpectedCount = &v },
	} {
		bad := base
		mutate(&bad.Plan)
		if ValidateAgentIntentRecord(bad) == nil {
			t.Errorf("accepted %s as an execution", name)
		}
	}
}
