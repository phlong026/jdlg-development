package agent

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"unicode/utf8"

	"service/model"
)

var ErrRunContextUnavailable = errors.New("agent execution encryption unavailable")
var ErrRunContextKeyUnavailable = errors.New("agent execution key unavailable")
var ErrRunContextInvalid = errors.New("invalid agent execution checkpoint")

var runContextKeyID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)

type RunContextCipher struct {
	current string
	keys    map[string]cipher.AEAD
}

type runContextEnvelope struct {
	Version int    `json:"version"`
	KeyID   string `json:"key_id"`
	Data    string `json:"data"`
}

func NewRunContextCipher(current string, keys map[string][]byte) (*RunContextCipher, error) {
	if !runContextKeyID.MatchString(current) || len(keys) == 0 || len(keys) > 4 {
		return nil, ErrRunContextUnavailable
	}
	c := &RunContextCipher{current: current, keys: make(map[string]cipher.AEAD)}
	for id, key := range keys {
		if !runContextKeyID.MatchString(id) || len(key) != 32 {
			return nil, ErrRunContextUnavailable
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, ErrRunContextUnavailable
		}
		aead, err := cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			return nil, ErrRunContextUnavailable
		}
		c.keys[id] = aead
	}
	if c.keys[current] == nil {
		return nil, ErrRunContextUnavailable
	}
	return c, nil
}

// Dedicated deployment secret, independent of provider and mini-program keys.
// No fallback to plaintext, generated keys or global authentication credentials.
func RunContextCipherFromEnvironment() (*RunContextCipher, error) {
	raw := os.Getenv("AGENT_CONTEXT_KEYS_JSON")
	if len(raw) == 0 || len(raw) > 2048 {
		return nil, ErrRunContextUnavailable
	}
	var encoded map[string]string
	if json.Unmarshal([]byte(raw), &encoded) != nil {
		return nil, ErrRunContextUnavailable
	}
	keys := make(map[string][]byte, len(encoded))
	for id, value := range encoded {
		key, err := base64.StdEncoding.Strict().DecodeString(value)
		if err != nil {
			return nil, ErrRunContextUnavailable
		}
		keys[id] = key
	}
	return NewRunContextCipher(os.Getenv("AGENT_CONTEXT_CURRENT_KEY_ID"), keys)
}

func (c *RunContextCipher) Ready() bool { return c != nil && c.keys[c.current] != nil }

func runContextAAD(record model.AgentRunRecord) ([]byte, error) {
	if record.Run.ID <= 0 || record.Run.UserID <= 0 || record.Run.ConversationID <= 0 || record.Run.TaskNo == "" || record.ConversationNo == "" {
		return nil, ErrRunContextInvalid
	}
	return []byte(fmt.Sprintf("jdlg-agent-execution:v1:%d:%d:%d:%s:%s", record.Run.UserID, record.Run.ConversationID, record.Run.ID, record.ConversationNo, record.Run.TaskNo)), nil
}

func (c *RunContextCipher) Seal(record model.AgentRunRecord, state *RunExecutionContext) (string, error) {
	if !c.Ready() {
		return "", ErrRunContextUnavailable
	}
	if err := validateRunExecutionContext(state); err != nil {
		return "", err
	}
	plain, err := json.Marshal(state)
	if err != nil || len(plain) > RunContextMaxBytes {
		return "", ErrRunContextInvalid
	}
	aad, err := runContextAAD(record)
	if err != nil {
		return "", err
	}
	sealed := c.keys[c.current].Seal(nil, nil, plain, aad)
	envelope, err := json.Marshal(runContextEnvelope{Version: 1, KeyID: c.current, Data: base64.StdEncoding.EncodeToString(sealed)})
	if err != nil {
		return "", ErrRunContextInvalid
	}
	return string(envelope), nil
}

func (c *RunContextCipher) Open(record model.AgentRunRecord) (*RunExecutionContext, error) {
	if !c.Ready() {
		return nil, ErrRunContextUnavailable
	}
	if len(record.Run.ContextCiphertext) == 0 || len(record.Run.ContextCiphertext) > 12<<20 {
		return nil, ErrRunContextInvalid
	}
	var envelope runContextEnvelope
	decoder := json.NewDecoder(bytes.NewBufferString(record.Run.ContextCiphertext))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&envelope) != nil || envelope.Version != 1 || !runContextKeyID.MatchString(envelope.KeyID) {
		return nil, ErrRunContextInvalid
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return nil, ErrRunContextInvalid
	}
	aead := c.keys[envelope.KeyID]
	if aead == nil {
		return nil, ErrRunContextKeyUnavailable
	}
	sealed, err := base64.StdEncoding.Strict().DecodeString(envelope.Data)
	if err != nil || len(sealed) > RunContextMaxBytes+aead.Overhead() {
		return nil, ErrRunContextInvalid
	}
	aad, err := runContextAAD(record)
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, nil, sealed, aad)
	if err != nil || len(plain) > RunContextMaxBytes {
		return nil, ErrRunContextInvalid
	}
	var state RunExecutionContext
	decoder = json.NewDecoder(bytes.NewReader(plain))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&state) != nil || validateRunExecutionContext(&state) != nil {
		return nil, ErrRunContextInvalid
	}
	if decoder.Decode(&extra) != io.EOF {
		return nil, ErrRunContextInvalid
	}
	if state.Selection.Catalog.ModelCode != record.Run.ModelCode || state.Selection.Catalog.ProviderCode != record.Run.ProviderCode || state.Selection.Catalog.ModelID != record.Run.ModelID || state.Prompt != record.Run.UserPrompt {
		return nil, ErrRunContextInvalid
	}
	if state.SourceArtifactID != record.Request.SourceArtifactID || len(state.Attachments) != len(record.Request.AttachmentIDs) {
		return nil, ErrRunContextInvalid
	}
	for i, ref := range state.Attachments {
		if ref.ID != record.Request.AttachmentIDs[i] {
			return nil, ErrRunContextInvalid
		}
	}
	prices := state.Selection.Catalog
	bound := func(u model.AgentModelUsage) bool {
		return u.RunID == record.Run.ID && u.UserID == record.Run.UserID && u.ModelID == record.Run.ModelID && u.ProviderCode == record.Run.ProviderCode &&
			u.InputPricePerMillion == prices.InputPricePerMillion && u.CachedInputPricePerMillion == prices.CachedInputPricePerMillion &&
			u.OutputPricePerMillion == prices.OutputPricePerMillion && u.Currency == prices.Currency
	}
	if state.Pending != nil {
		u := state.Pending.UsageRecord
		// A tool's own model calls move the sequence past the request that
		// issued the call; only such a run may carry that or an open journal.
		if !bound(u) || u.RequestSeq > state.RequestSeq || !runExtended(state.Tools) && (u.RequestSeq != state.RequestSeq || state.ToolModelCall != nil) {
			return nil, ErrRunContextInvalid
		}
	}
	if call := state.ToolModelCall; call != nil {
		fact := call.Fact
		if state.Phase != RunPhaseToolPending || state.Pending == nil || !bound(fact) || fact.RequestSeq != state.RequestSeq || fact.RequestSeq <= state.Pending.UsageRecord.RequestSeq ||
			!responsesSafeID(call.Purpose) || !call.Done && fact.RequestStatus != "usage_unknown" ||
			fact.RequestStatus == "usage_unknown" && (fact.InputTokens != 0 || fact.OutputTokens != 0 || fact.CachedInputTokens != 0 || fact.EstimatedCostMicroUSD != 0) {
			return nil, ErrRunContextInvalid
		}
	}
	return &state, nil
}

func validateRunExecutionContext(state *RunExecutionContext) error {
	if state == nil {
		return ErrRunContextInvalid
	}
	// An extended run may use the whole step budget; its enforcement limits
	// come from configuration, these ceilings only bound a corrupt checkpoint.
	maxTools, maxRequests := 3, 8
	if runExtended(state.Tools) {
		maxTools, maxRequests = runMaxToolSteps, runMaxModelRequests
	}
	if (state.Version != 1 && state.Version != 2) || len(state.Prompt) == 0 || len(state.Prompt) > 8<<10 || len(state.Attachments) > ResponsesMaxAttachments || len(state.VisibleText) > ResponsesMaxTextBytes || len(state.History) > 12 || len(state.Tools) > responsesMaxTools || len(state.Replay) > 256 || int(state.RequestSeq) > maxRequests || int(state.ToolCount) > maxTools || state.SafeRetryCount > 3 || state.ToolRetryCount > runMaxToolRetryBackoff || state.ToolIndex < 0 || state.ToolIndex > maxTools {
		return ErrRunContextInvalid
	}
	if state.Pending != nil {
		for _, tool := range state.Pending.ToolCalls {
			if !tool.validRoomCheckpoint(state.RoomChecks) {
				return ErrRunContextInvalid
			}
		}
	}
	if state.ToolModelCall != nil && state.ToolModelCall.RoomRetryable && !state.roomBackoffPending() {
		return ErrRunContextInvalid
	}
	if err := validateRunIntentContext(state); err != nil {
		return err
	}
	switch state.Phase {
	case RunPhaseReady, RunPhaseModelReady:
		if state.Pending != nil {
			return ErrRunContextInvalid
		}
	case RunPhaseModelInflight:
		if state.RequestSeq == 0 || state.Pending != nil {
			return ErrRunContextInvalid
		}
	case RunPhaseUsagePending:
		if state.RequestSeq == 0 || state.Pending == nil {
			return ErrRunContextInvalid
		}
	case RunPhaseToolPending:
		if state.Pending == nil || len(state.Pending.ToolCalls) == 0 || state.ToolIndex >= len(state.Pending.ToolCalls) || state.ToolCount == 0 {
			return ErrRunContextInvalid
		}
	case RunPhaseFinalizing:
		if state.Pending == nil || len(state.Pending.ToolCalls) != 0 || state.Pending.Error != nil || state.Pending.Status != "completed" {
			return ErrRunContextInvalid
		}
	default:
		return ErrRunContextInvalid
	}
	if _, err := validateCatalogEntry(&state.Selection.Catalog); err != nil || !state.Selection.Catalog.IsEnabled || state.Selection.Catalog.APIConfigID == nil || state.Selection.ProviderFingerprint == "" {
		return ErrRunContextInvalid
	}
	// Only a run with tools beyond the image tool hands failures back to the model.
	if state.ToolFailures > runMaxToolFailures || !runExtended(state.Tools) && (state.ToolFailures != 0 || state.ToolsClosed) {
		return ErrRunContextInvalid
	}
	var size uint64
	seen := map[string]bool{}
	for _, ref := range state.Attachments {
		if ref.ID == "" || seen[ref.ID] || ref.Size == 0 || ref.Size > ResponsesMaxRawInputBytes || len(ref.SHA256) != 64 {
			return ErrRunContextInvalid
		}
		size += ref.Size
		seen[ref.ID] = true
	}
	if size > ResponsesMaxRawInputBytes {
		return ErrRunContextInvalid
	}
	toolNames := map[string]bool{}
	for _, tool := range state.Tools {
		if _, err := responsesJSONObject(tool.Parameters, 16<<10); !runToolName.MatchString(tool.Name) || toolNames[tool.Name] || err != nil {
			return ErrRunContextInvalid
		}
		toolNames[tool.Name] = true
	}
	historyBytes := 0
	for _, message := range state.History {
		if (message.Role != "user" && message.Role != "assistant") || !utf8.ValidString(message.Text) {
			return ErrRunContextInvalid
		}
		historyBytes += len(message.Text)
	}
	if historyBytes > 32<<10 || len(state.SummaryJSON) > 8<<10 || len(state.SourceArtifactDescription) > 2048 {
		return ErrRunContextInvalid
	}
	return nil
}
