package model

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func checkpointIntentFixture() AgentIntentRecord {
	return AgentIntentRecord{Version: 1, Decision: "answer", Message: "本次只分析需求，不生成图片。", Plan: AgentIntentPlan{
		Action: "analyze", Workflow: "general", Scope: "unspecified", Target: "分析设计需求", AnalysisOnly: true,
		AttachmentIDs: []string{}, Constraints: []string{"不执行绘图"}, ExpectedOutput: "text", MissingInputs: []string{},
	}}
}

func TestAgentRunCheckpointIntentValidationAndEncodedLimit(t *testing.T) {
	valid := checkpointIntentFixture()
	encoded, err := agentRunIntentJSON(&valid)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseAgentIntentRecord(encoded)
	if err != nil || !reflect.DeepEqual(parsed, &valid) {
		t.Fatalf("validated intent did not round trip: %v", err)
	}
	if encoded, err := agentRunIntentJSON(nil); err != nil || encoded != "" {
		t.Fatal("legacy checkpoint without an intent was rejected")
	}
	for _, test := range []struct {
		name string
		edit func(*AgentIntentRecord)
	}{
		{"unvalidated_version", func(r *AgentIntentRecord) { r.Version = 99 }},
		{"unknown_action", func(r *AgentIntentRecord) { r.Plan.Action = "execute_shell" }},
		{"analysis_cannot_execute", func(r *AgentIntentRecord) { r.Decision = "execute" }},
		{"foreign_path_as_source", func(r *AgentIntentRecord) { r.Plan.SourceArtifactID = "private/object/path" }},
		// The semantic field fits its own limit but JSON escaping exceeds 8 KiB.
		{"encoded_limit", func(r *AgentIntentRecord) { r.Message = strings.Repeat("<", 2048) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			intent := checkpointIntentFixture()
			test.edit(&intent)
			if test.name == "encoded_limit" {
				raw, _ := json.Marshal(intent)
				if ValidateAgentIntentRecord(intent) != nil || len(raw) <= AgentIntentMaxBytes {
					t.Fatal("fixture must exceed the encoded limit without failing field validation")
				}
			}
			cp := AgentRunCheckpoint{Status: AgentRunStatusUnderstanding, Intent: &intent}
			if err := validateAgentRunCheckpoint(cp); !errors.Is(err, ErrAgentRunInvalid) {
				t.Fatalf("unsafe intent accepted: %v", err)
			}
		})
	}
}

func TestAgentQueryRunDoesNotSerializeRawIntent(t *testing.T) {
	raw, err := json.Marshal(AgentQueryRun{DesignBriefJSON: "PRIVATE_INTENT_JSON"})
	if err != nil || strings.Contains(string(raw), "PRIVATE_INTENT_JSON") || strings.Contains(string(raw), "DesignBriefJSON") {
		t.Fatal("internal intent bytes have a public JSON contract")
	}
}
