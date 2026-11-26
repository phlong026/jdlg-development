package agent

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"service/model"
)

func runCipherFixture(t *testing.T) (*RunContextCipher, model.AgentRunRecord, *RunExecutionContext) {
	t.Helper()
	c, err := NewRunContextCipher("key_1", map[string][]byte{"key_1": bytes.Repeat([]byte{0x31}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	id := int64(7)
	catalog := model.AgentModelCatalog{ID: 4, ModelCode: "design_pro", DisplayName: "设计 Pro", ProviderCode: "primary", APIConfigID: &id, ModelID: "fixture-model", CapabilityJSON: `["text","image_input","pdf_input","function_call"]`, IsEnabled: true, Currency: "USD", InputPricePerMillion: 1000000, CachedInputPricePerMillion: 200000, OutputPricePerMillion: 4000000}
	record := model.AgentRunRecord{Run: model.AgentRun{ID: 12, UserID: 42, ConversationID: 8, TaskNo: "run_" + strings.Repeat("1", 32), UserPrompt: "根据设计需求生成现代中式别墅", ModelCode: catalog.ModelCode, ModelID: catalog.ModelID, ProviderCode: catalog.ProviderCode}, ConversationNo: "conv_" + strings.Repeat("2", 32), Request: model.AgentRunRequestMeta{AttachmentIDs: []string{"att_" + strings.Repeat("3", 32)}, SourceArtifactID: "art_" + strings.Repeat("4", 32)}}
	state := &RunExecutionContext{Version: 1, Phase: RunPhaseModelReady, Selection: ModelSelection{Catalog: catalog, Capabilities: []string{"text", "image_input", "pdf_input", "function_call"}, ProviderFingerprint: strings.Repeat("f", 64)}, Prompt: record.Run.UserPrompt, SourceArtifactID: record.Request.SourceArtifactID, Attachments: []RunAttachmentRef{{ID: record.Request.AttachmentIDs[0], Name: "设计需求.pdf", MIMEType: "application/pdf", Kind: "pdf", Size: 1024, SHA256: strings.Repeat("a", 64)}}, History: []RunHistoryMessage{{Role: "user", Text: "保留院落"}}, Replay: []json.RawMessage{json.RawMessage(`{"type":"reasoning","id":"rs_fixture","encrypted_content":"opaque-provider-content"}`)}, Tools: []RunToolDefinition{{Name: "generate_image", Description: "生成效果图", Parameters: json.RawMessage(`{"type":"object"}`)}}}
	return c, record, state
}

func runCipherSeal(t *testing.T, c *RunContextCipher, record model.AgentRunRecord, state *RunExecutionContext) model.AgentRunRecord {
	t.Helper()
	var err error
	record.Run.ContextCiphertext, err = c.Seal(record, state)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func TestAgentRunContextRoundTripAndRandomNonce(t *testing.T) {
	c, record, state := runCipherFixture(t)
	first := runCipherSeal(t, c, record, state)
	second := runCipherSeal(t, c, record, state)
	if first.Run.ContextCiphertext == second.Run.ContextCiphertext {
		t.Fatal("checkpoint encryption reused a nonce")
	}
	for _, private := range []string{state.Prompt, "设计需求.pdf", "opaque-provider-content", "fixture-model", "generate_image"} {
		if strings.Contains(first.Run.ContextCiphertext, private) {
			t.Fatalf("checkpoint exposed private field %q", private)
		}
	}
	opened, err := c.Open(first)
	if err != nil || opened.Prompt != state.Prompt || string(opened.Replay[0]) != string(state.Replay[0]) || opened.Attachments[0] != state.Attachments[0] || opened.Selection.Catalog.OutputPricePerMillion != 4000000 {
		t.Fatalf("execution facts failed to survive restart: %+v %v", opened, err)
	}
	// Public Run serialization must not expose even the encrypted private state.
	public, _ := json.Marshal(first.Run)
	if bytes.Contains(public, []byte("context_ciphertext")) || bytes.Contains(public, []byte("opaque-provider")) {
		t.Fatal("private execution state exposed by Run JSON")
	}
}

func TestAgentRunContextIdentityAndRequestBinding(t *testing.T) {
	c, record, state := runCipherFixture(t)
	sealed := runCipherSeal(t, c, record, state)
	changes := map[string]func(*model.AgentRunRecord){
		"run ID":                   func(r *model.AgentRunRecord) { r.Run.ID++ },
		"owner":                    func(r *model.AgentRunRecord) { r.Run.UserID++ },
		"conversation database ID": func(r *model.AgentRunRecord) { r.Run.ConversationID++ },
		"task number":              func(r *model.AgentRunRecord) { r.Run.TaskNo += "x" },
		"conversation number":      func(r *model.AgentRunRecord) { r.ConversationNo += "x" },
		"prompt":                   func(r *model.AgentRunRecord) { r.Run.UserPrompt += " changed" },
		"model alias":              func(r *model.AgentRunRecord) { r.Run.ModelCode = "other" },
		"actual model":             func(r *model.AgentRunRecord) { r.Run.ModelID = "other" },
		"provider":                 func(r *model.AgentRunRecord) { r.Run.ProviderCode = "other" },
		"source artifact":          func(r *model.AgentRunRecord) { r.Request.SourceArtifactID = "" },
		"attachment references":    func(r *model.AgentRunRecord) { r.Request.AttachmentIDs = []string{"att_" + strings.Repeat("5", 32)} },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			modified := sealed
			change(&modified)
			if _, err := c.Open(modified); !errors.Is(err, ErrRunContextInvalid) {
				t.Fatalf("foreign or changed task checkpoint accepted: %v", err)
			}
		})
	}
}

func TestAgentRunContextKeyRotationAndMissingKey(t *testing.T) {
	c, record, state := runCipherFixture(t)
	sealed := runCipherSeal(t, c, record, state)
	rotated, err := NewRunContextCipher("key_2", map[string][]byte{"key_1": bytes.Repeat([]byte{0x31}, 32), "key_2": bytes.Repeat([]byte{0x32}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = rotated.Open(sealed); err != nil {
		t.Fatal("rotation lost an active run", err)
	}
	newRecord := runCipherSeal(t, rotated, record, state)
	var envelope runContextEnvelope
	_ = json.Unmarshal([]byte(newRecord.Run.ContextCiphertext), &envelope)
	if envelope.KeyID != "key_2" {
		t.Fatal("new checkpoints did not use current key")
	}
	missing, _ := NewRunContextCipher("key_2", map[string][]byte{"key_2": bytes.Repeat([]byte{0x32}, 32)})
	if _, err = missing.Open(sealed); !errors.Is(err, ErrRunContextKeyUnavailable) {
		t.Fatal("missing historical key must remain distinguishable for safe parking", err)
	}
	wrong, _ := NewRunContextCipher("key_1", map[string][]byte{"key_1": bytes.Repeat([]byte{0x33}, 32)})
	if _, err = wrong.Open(sealed); !errors.Is(err, ErrRunContextInvalid) {
		t.Fatal("wrong key accepted", err)
	}
	var unavailable *RunContextCipher
	if unavailable.Ready() {
		t.Fatal("nil cipher is ready")
	}
	if _, err = unavailable.Open(sealed); !errors.Is(err, ErrRunContextUnavailable) {
		t.Fatal("nil cipher did not fail closed")
	}
}

func TestAgentRunContextRejectsMalformedAndTamperedEnvelope(t *testing.T) {
	c, record, state := runCipherFixture(t)
	sealed := runCipherSeal(t, c, record, state)
	var envelope runContextEnvelope
	_ = json.Unmarshal([]byte(sealed.Run.ContextCiphertext), &envelope)
	data, _ := base64.StdEncoding.DecodeString(envelope.Data)
	data[len(data)-1] ^= 1
	envelope.Data = base64.StdEncoding.EncodeToString(data)
	tampered, _ := json.Marshal(envelope)
	for _, invalid := range []string{"", `{}`, sealed.Run.ContextCiphertext + `{}`, strings.TrimSuffix(sealed.Run.ContextCiphertext, "}") + `,"extra":true}`, string(tampered), strings.Repeat("x", (12<<20)+1)} {
		modified := sealed
		modified.Run.ContextCiphertext = invalid
		if _, err := c.Open(modified); !errors.Is(err, ErrRunContextInvalid) {
			t.Fatalf("malformed checkpoint accepted (%d bytes): %v", len(invalid), err)
		}
	}
}

func TestAgentRunContextPhaseAndSizeLimits(t *testing.T) {
	changes := map[string]func(*RunExecutionContext){
		"unsupported version":       func(s *RunExecutionContext) { s.Version = 2 },
		"unknown phase":             func(s *RunExecutionContext) { s.Phase = "finished" },
		"inflight without request":  func(s *RunExecutionContext) { s.Phase = RunPhaseModelInflight },
		"usage without result":      func(s *RunExecutionContext) { s.Phase = RunPhaseUsagePending; s.RequestSeq = 1 },
		"tool without calls":        func(s *RunExecutionContext) { s.Phase = RunPhaseToolPending },
		"finalizing without result": func(s *RunExecutionContext) { s.Phase = RunPhaseFinalizing },
		"ready with pending":        func(s *RunExecutionContext) { s.Pending = &RunResponseCheckpoint{} },
		"duplicate attachment":      func(s *RunExecutionContext) { s.Attachments = append(s.Attachments, s.Attachments[0]) },
		"raw file budget":           func(s *RunExecutionContext) { s.Attachments[0].Size = ResponsesMaxRawInputBytes + 1 },
		"visible budget":            func(s *RunExecutionContext) { s.VisibleText = strings.Repeat("x", ResponsesMaxTextBytes+1) },
		"history budget":            func(s *RunExecutionContext) { s.History[0].Text = strings.Repeat("x", (32<<10)+1) },
		"history role":              func(s *RunExecutionContext) { s.History[0].Role = "system" },
		"tool budget":               func(s *RunExecutionContext) { s.ToolCount = 4 },
		"request budget":            func(s *RunExecutionContext) { s.RequestSeq = 9 },
		"raw checkpoint budget": func(s *RunExecutionContext) {
			s.Replay = []json.RawMessage{json.RawMessage(`{"data":"` + strings.Repeat("x", RunContextMaxBytes) + `"}`)}
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			c, record, state := runCipherFixture(t)
			change(state)
			if _, err := c.Seal(record, state); !errors.Is(err, ErrRunContextInvalid) {
				t.Fatalf("invalid private state accepted: %v", err)
			}
		})
	}
}

func TestAgentRunContextPendingUsageBinding(t *testing.T) {
	c, record, state := runCipherFixture(t)
	state.Phase = RunPhaseUsagePending
	state.RequestSeq = 2
	prices := state.Selection.Catalog
	state.Pending = &RunResponseCheckpoint{ResponseID: "resp_fixture", Text: "结果", Status: "completed", Usage: ResponsesUsage{State: "valid", InputTokens: 100, OutputTokens: 20, TotalTokens: 120}, ToolCalls: []RunToolCall{{CallID: "call_fixture", Name: "generate_image", Arguments: json.RawMessage(`{"prompt":"villa"}`), Started: true, ChildTaskNo: "fixture-child"}}, UsageRecord: model.AgentModelUsage{RunID: record.Run.ID, UserID: record.Run.UserID, RequestSeq: 2, ProviderCode: record.Run.ProviderCode, ModelID: record.Run.ModelID, Currency: "USD", InputPricePerMillion: prices.InputPricePerMillion, CachedInputPricePerMillion: prices.CachedInputPricePerMillion, OutputPricePerMillion: prices.OutputPricePerMillion, RequestStatus: "success"}}
	sealed := runCipherSeal(t, c, record, state)
	opened, err := c.Open(sealed)
	if err != nil || opened.Pending.Usage.InputTokens != 100 || !opened.Pending.ToolCalls[0].Started || opened.Pending.ToolCalls[0].ChildTaskNo != "fixture-child" {
		t.Fatal("provider usage or tool recovery facts lost", err)
	}
	for _, change := range []func(*model.AgentModelUsage){func(u *model.AgentModelUsage) { u.RunID++ }, func(u *model.AgentModelUsage) { u.UserID++ }, func(u *model.AgentModelUsage) { u.RequestSeq++ }, func(u *model.AgentModelUsage) { u.ProviderCode = "other" }, func(u *model.AgentModelUsage) { u.ModelID = "other" }, func(u *model.AgentModelUsage) { u.InputPricePerMillion++ }, func(u *model.AgentModelUsage) { u.CachedInputPricePerMillion++ }, func(u *model.AgentModelUsage) { u.OutputPricePerMillion++ }, func(u *model.AgentModelUsage) { u.Currency = "CNY" }} {
		copyState := *state
		pending := *state.Pending
		copyState.Pending = &pending
		change(&pending.UsageRecord)
		modified := runCipherSeal(t, c, record, &copyState)
		if _, err = c.Open(modified); !errors.Is(err, ErrRunContextInvalid) {
			t.Fatal("cross-task or changed-price usage accepted", err)
		}
	}
}

func TestAgentRunContextEnvironmentRequiresDedicatedKeys(t *testing.T) {
	t.Setenv("AGENT_CONTEXT_CURRENT_KEY_ID", "key_1")
	t.Setenv("AGENT_CONTEXT_KEYS_JSON", "")
	if _, err := RunContextCipherFromEnvironment(); !errors.Is(err, ErrRunContextUnavailable) {
		t.Fatal("missing key fell back to an unrelated secret")
	}
	encoded, _ := json.Marshal(map[string]string{"key_1": base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x31}, 32))})
	t.Setenv("AGENT_CONTEXT_KEYS_JSON", string(encoded))
	if c, err := RunContextCipherFromEnvironment(); err != nil || !c.Ready() {
		t.Fatal("dedicated fixture key not accepted", err)
	}
	for _, bad := range []string{`{"key_1":"short"}`, `{"key_1":"!!!"}`, `null`, strings.Repeat("x", 2049)} {
		t.Setenv("AGENT_CONTEXT_KEYS_JSON", bad)
		if _, err := RunContextCipherFromEnvironment(); !errors.Is(err, ErrRunContextUnavailable) {
			t.Fatal("invalid key configuration accepted")
		}
	}
}
