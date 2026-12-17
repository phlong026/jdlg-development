package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"
)

const AgentIntentMaxBytes = 8 << 10

// AgentIntentPlan records the user's requested outcome, not model reasoning or
// a claim that the requested work has already been completed.
type AgentIntentPlan struct {
	// Older plans predate domain routing and keep their original JSON.
	Domain            string   `json:"domain,omitempty"`
	Action            string   `json:"action"`
	Workflow          string   `json:"workflow"`
	Scope             string   `json:"scope"`
	Target            string   `json:"target"`
	AttachmentIDs     []string `json:"attachment_ids"`
	SourceArtifactID  string   `json:"source_artifact_id"`
	AnalysisOnly      bool     `json:"analysis_only"`
	PreserveStructure bool     `json:"preserve_structure"`
	ReuseStyle        bool     `json:"reuse_style"`
	Style             string   `json:"style"`
	Constraints       []string `json:"constraints"`
	ExpectedOutput    string   `json:"expected_output"`
	ExpectedCount     *int64   `json:"expected_count"`
	MissingInputs     []string `json:"missing_inputs"`
	Question          string   `json:"question"`
}

// Decision and Message are assigned by application policy after validating the
// plan. They are deliberately not part of the model's response schema.
type AgentIntentRecord struct {
	ImageQuote *AgentImageQuote `json:"image_quote,omitempty"`
	Version    int              `json:"version"`
	Plan       AgentIntentPlan  `json:"plan"`
	Decision   string           `json:"decision"`
	Message    string           `json:"message"`
}

var ErrAgentIntentInvalid = errors.New("invalid agent intent")
var agentIntentAttachmentID = regexp.MustCompile(`^att_[0-9a-f]{32}$`)

func agentIntentOneOf(value string, allowed ...string) bool {
	for _, candidate := range allowed {
		if value == candidate {
			return true
		}
	}
	return false
}

func agentIntentText(value string, limit int) bool {
	return len(value) <= limit && utf8.ValidString(value) && strings.IndexFunc(value, func(r rune) bool {
		return r < 32 && r != '\n' && r != '\t' || r == 127
	}) < 0
}

func ValidateAgentIntentPlan(p AgentIntentPlan) error {
	if !agentIntentOneOf(p.Domain, "", "architecture", "general") ||
		!agentIntentOneOf(p.Action, "analyze", "generate", "revise", "clarify") ||
		!agentIntentOneOf(p.Workflow, "general", "image", "floorplan_color", "room_render", "design_document", "general_document", "unknown") ||
		!agentIntentOneOf(p.Scope, "single", "selected", "all", "unspecified") ||
		!agentIntentOneOf(p.ExpectedOutput, "text", "image", "pdf", "unknown") ||
		!agentIntentText(p.Target, 512) || !agentIntentText(p.Style, 256) || !agentIntentText(p.Question, 768) ||
		len(p.AttachmentIDs) > 5 || len(p.Constraints) > 12 || len(p.MissingInputs) > 8 ||
		p.ExpectedCount != nil && (*p.ExpectedCount < 1 || *p.ExpectedCount > 1000) ||
		p.AnalysisOnly && p.Action != "analyze" && p.Action != "clarify" {
		return ErrAgentIntentInvalid
	}
	seen := map[string]bool{}
	for _, id := range p.AttachmentIDs {
		if !agentIntentAttachmentID.MatchString(id) || seen[id] {
			return ErrAgentIntentInvalid
		}
		seen[id] = true
	}
	if p.SourceArtifactID != "" && !agentArtifactNoPattern.MatchString(p.SourceArtifactID) {
		return ErrAgentIntentInvalid
	}
	for _, values := range [][]string{p.Constraints, p.MissingInputs} {
		for _, value := range values {
			if strings.TrimSpace(value) == "" || !agentIntentText(value, 512) {
				return ErrAgentIntentInvalid
			}
		}
	}
	if p.Action == "analyze" && p.ExpectedOutput != "text" {
		return ErrAgentIntentInvalid
	}
	return nil
}

// agentIntentExtendedWorkflow lists the batch workflows that execute through
// the frozen multi-tool set instead of the single image tool. Their execute
// records keep the generate-only, no-missing-input rules but drop the single
// image workflow's count and scope ceilings.
func agentIntentExtendedWorkflow(workflow string) bool {
	return workflow == "floorplan_color" || workflow == "room_render" || workflow == "design_document"
}

// A request to write or revise prose keeps its original action for follow-ups.
// It never grants permission to create or edit an image.
func (p AgentIntentPlan) TextReply() bool {
	return p.Action == "analyze" || (p.Workflow == "general" && p.ExpectedOutput == "text" &&
		(p.Action == "generate" || p.Action == "revise"))
}

func ValidateAgentIntentRecord(record AgentIntentRecord) error {
	if record.ImageQuote != nil && (!record.ImageQuote.Valid() || record.Plan.Workflow != "image" || record.Decision != "execute" || record.Plan.ExpectedCount == nil || *record.Plan.ExpectedCount != record.ImageQuote.Count) {
		return ErrAgentIntentInvalid
	}
	if record.Version != 1 || ValidateAgentIntentPlan(record.Plan) != nil ||
		!agentIntentOneOf(record.Decision, "answer", "execute", "clarify", "unsupported") ||
		!agentIntentText(record.Message, 2048) ||
		record.Decision == "answer" && (!record.Plan.TextReply() || len(record.Plan.MissingInputs) != 0 || record.Plan.SourceArtifactID != "") ||
		record.Decision == "execute" && (record.Plan.AnalysisOnly ||
			!agentIntentOneOf(record.Plan.Action, "generate", "revise") ||
			record.Plan.Workflow != "image" && record.Plan.Workflow != "general_document" && !agentIntentExtendedWorkflow(record.Plan.Workflow) ||
			record.Plan.Workflow == "general_document" && (record.Plan.Domain != "general" || record.Plan.ExpectedOutput != "pdf" ||
				len(record.Plan.MissingInputs) != 0 || record.Plan.SourceArtifactID != "" ||
				record.Plan.ExpectedCount != nil && *record.Plan.ExpectedCount != 1) ||
			record.Plan.Workflow == "image" && (record.Plan.ExpectedOutput != "image" ||
				record.Plan.Scope == "all" || len(record.Plan.MissingInputs) != 0 ||
				record.Plan.ExpectedCount == nil || *record.Plan.ExpectedCount > 3) ||
			agentIntentExtendedWorkflow(record.Plan.Workflow) && (record.Plan.Domain == "general" || record.Plan.Action != "generate" || len(record.Plan.MissingInputs) != 0)) {
		return ErrAgentIntentInvalid
	}
	return nil
}

func ParseAgentIntentRecord(raw string) (*AgentIntentRecord, error) {
	if len(raw) == 0 || len(raw) > AgentIntentMaxBytes || !utf8.ValidString(raw) {
		return nil, ErrAgentIntentInvalid
	}
	keys := json.NewDecoder(bytes.NewBufferString(raw))
	if agentIntentUniqueJSON(keys, 0) != nil {
		return nil, ErrAgentIntentInvalid
	}
	if _, err := keys.Token(); err != io.EOF {
		return nil, ErrAgentIntentInvalid
	}
	var record AgentIntentRecord
	d := json.NewDecoder(bytes.NewBufferString(raw))
	d.DisallowUnknownFields()
	if d.Decode(&record) != nil || d.Decode(new(any)) != io.EOF || ValidateAgentIntentRecord(record) != nil {
		return nil, ErrAgentIntentInvalid
	}
	return &record, nil
}

// encoding/json accepts duplicate names with last-value-wins semantics. Reject
// them before decoding a persisted decision, including inside its plan object.
func agentIntentUniqueJSON(d *json.Decoder, depth int) error {
	if depth > 8 {
		return ErrAgentIntentInvalid
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	delim, container := token.(json.Delim)
	if !container {
		return nil
	}
	seen := map[string]bool{}
	switch delim {
	case '{', '[':
		for d.More() {
			if delim == '{' {
				key, err := d.Token()
				name, ok := key.(string)
				if err != nil || !ok || seen[name] {
					return ErrAgentIntentInvalid
				}
				seen[name] = true
			}
			if err := agentIntentUniqueJSON(d, depth+1); err != nil {
				return err
			}
		}
		end, err := d.Token()
		if err != nil || delim == '{' && end != json.Delim('}') || delim == '[' && end != json.Delim(']') {
			return ErrAgentIntentInvalid
		}
		return nil
	default:
		return ErrAgentIntentInvalid
	}
}
