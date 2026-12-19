package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var (
	ErrToolDefinition    = errors.New("agent tool definition invalid")
	ErrToolResultInvalid = errors.New("agent tool result invalid")
)

// runMaxToolSteps keeps a run inside the detail page's 16 visible steps:
// three fixed steps plus at most 13 tool calls.
const runMaxToolSteps = 13

// toolDefaultTimeout bounds one Advance of a tool that sets no timeout;
// toolMaxTimeout is the longest any tool call may block a worker.
const (
	toolDefaultTimeout = 30 * time.Second
	toolMaxTimeout     = 15 * time.Minute
)

var runToolName = regexp.MustCompile(`^[a-z][a-z0-9_]{2,31}$`)

// ToolSpec describes a registered tool beyond its model-facing definition.
type ToolSpec struct {
	Label      string        // 步骤在执行进度里显示的中文名
	ChildTasks bool          // 工具经子任务执行，完成时必须带回子任务号
	Timeout    time.Duration // 单次 Advance 的操作时限，零表示默认 30 秒
}

type registeredTool struct {
	definition ToolDefinition
	spec       ToolSpec
	runtime    Tool
}

// ToolRegistry is the only ToolRuntime wired in production. A registered tool
// stays executable for every run that froze it; Enable only decides what new
// runs are offered, so turning a tool off never strands an in-flight run.
type ToolRegistry struct {
	mu      sync.RWMutex
	tools   []registeredTool
	enabled map[string]bool
}

func NewToolRegistry() *ToolRegistry {
	return &ToolRegistry{enabled: map[string]bool{}}
}

func (r *ToolRegistry) Register(runtime Tool, spec ToolSpec) error {
	if runtime == nil {
		return ErrToolDefinition
	}
	defs := runtime.Definitions()
	if len(defs) != 1 {
		return ErrToolDefinition
	}
	def, label := defs[0], spec.Label
	if !runToolName.MatchString(def.Name) || label == "" || strings.TrimSpace(label) != label || !utf8.ValidString(label) || utf8.RuneCountInString(label) > 16 ||
		spec.Timeout < 0 || spec.Timeout > toolMaxTimeout || spec.Timeout > 0 && spec.Timeout < time.Second {
		return ErrToolDefinition
	}
	// Reuse the request boundary's strict-schema rules so a registered tool
	// can always be sent to the provider.
	_, schemas, err := buildResponsesParams(ResponsesRequest{ModelID: "validate", InputItems: []json.RawMessage{json.RawMessage(`{"type":"message","role":"user","content":"validate tool definition"}`)}, Tools: defs})
	if err != nil || len(schemas) != 1 {
		return ErrToolDefinition
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, tool := range r.tools {
		if tool.definition.Name == def.Name {
			return ErrToolDefinition
		}
	}
	r.tools = append(r.tools, registeredTool{definition: def, spec: spec, runtime: runtime})
	return nil
}

// Enable replaces the set offered to new runs and returns the names that are
// not registered, so wiring can log them.
func (r *ToolRegistry) Enable(names ...string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	enabled, unknown, seen := map[string]bool{}, []string{}, map[string]bool{}
	for _, name := range names {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if r.lookup(name) == nil {
			unknown = append(unknown, name)
			continue
		}
		enabled[name] = true
	}
	r.enabled = enabled
	return unknown
}

// Definitions lists the enabled tools in registration order.
func (r *ToolRegistry) Definitions() []ToolDefinition {
	r.mu.RLock()
	defer r.mu.RUnlock()
	defs := make([]ToolDefinition, 0, len(r.tools))
	for _, tool := range r.tools {
		if r.enabled[tool.definition.Name] {
			defs = append(defs, tool.definition)
		}
	}
	return defs
}

func (r *ToolRegistry) Serves(frozen []RunToolDefinition) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, old := range frozen {
		tool := r.lookup(old.Name)
		if tool == nil {
			return false
		}
		image, isImage := tool.runtime.(*ImageToolRuntime)
		if isImage && (image == nil || image.draw == nil || image.artifacts == nil) {
			return false
		}
		// The image runtime still parses the original arguments. Keep the
		// frozen schema for validation and never add tools to a run.
		if !sameToolSchema(tool.definition.Parameters, old.Parameters) &&
			(!isImage || !sameToolSchema(old.Parameters, json.RawMessage(originalImageToolParameters))) {
			return false
		}
	}
	return true
}

func (r *ToolRegistry) StepName(code string) string {
	name, _, ok := parseRunToolStep(code)
	if !ok {
		return ""
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if tool := r.lookup(name); tool != nil {
		return tool.spec.Label
	}
	return ""
}

// Timeout returns how long one Advance of the named tool may take.
func (r *ToolRegistry) Timeout(name string) time.Duration {
	r.mu.RLock()
	defer r.mu.RUnlock()
	tool := r.lookup(name)
	if tool == nil {
		return 0
	}
	if tool.spec.Timeout > 0 {
		return tool.spec.Timeout
	}
	return toolDefaultTimeout
}

func (r *ToolRegistry) Advance(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
	r.mu.RLock()
	tool := r.lookup(in.Call.Name)
	r.mu.RUnlock()
	if tool == nil || ctx == nil {
		return ToolOutcome{}, ErrUnavailable
	}
	out, err := tool.runtime.Advance(ctx, in)
	if err == nil && tool.spec.ChildTasks && out.Status == "completed" && out.ChildTaskNo == "" {
		return ToolOutcome{}, ErrToolResultInvalid
	}
	return out, err
}

// lookup must be called with mu held.
func (r *ToolRegistry) lookup(name string) *registeredTool {
	for i := range r.tools {
		if r.tools[i].definition.Name == name {
			return &r.tools[i]
		}
	}
	return nil
}

// toolDefinitionsServed reports whether every tool frozen into a run is still
// offered under the same name and schema.
func toolDefinitionsServed(current []ToolDefinition, frozen []RunToolDefinition) bool {
	if len(frozen) > len(current) {
		return false
	}
	for _, old := range frozen {
		found := false
		for _, def := range current {
			if def.Name == old.Name && sameToolSchema(def.Parameters, old.Parameters) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// Schemas are compared as parsed JSON so formatting never strands a run.
func sameToolSchema(a, b json.RawMessage) bool {
	left, err := responsesJSONObject(a, 16<<10)
	if err != nil {
		return false
	}
	right, err := responsesJSONObject(b, 16<<10)
	if err != nil {
		return false
	}
	x, _ := json.Marshal(left)
	y, _ := json.Marshal(right)
	return bytes.Equal(x, y)
}

// parseRunToolStep splits a step code such as "analyze_plan_2" into its tool
// name and call sequence. Fixed step codes never end in a number.
func parseRunToolStep(code string) (string, int, bool) {
	i := strings.LastIndexByte(code, '_')
	if i <= 0 || i+1 >= len(code) || len(code)-i-1 > 2 || code[i+1] < '1' || code[i+1] > '9' {
		return "", 0, false
	}
	n, err := strconv.Atoi(code[i+1:])
	if err != nil || n < 1 || n > runMaxToolSteps {
		return "", 0, false
	}
	return code[:i], n, true
}
