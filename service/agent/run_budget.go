package agent

import (
	"os"
	"strconv"
	"strings"
)

// runMaxModelRequests is the hard ceiling of the configurable request budget.
const runMaxModelRequests = 64

// runBudget bounds one run. It follows the tools the run froze at start, so
// an in-flight run keeps its limits when the switch is turned.
type runBudget struct {
	modelRequests int   // 每轮模型请求上限（含工具内部的模型调用）
	toolCalls     int   // 每轮工具调用上限
	safeRetries   int   // 模型服务限流时的安全重试上限
	outputTokens  int64 // 单次模型调用的输出上限
}

// runExtended reports whether the run froze any tool beyond the image tool.
func runExtended(frozen []RunToolDefinition) bool {
	for _, tool := range frozen {
		if tool.Name != "generate_image" {
			return true
		}
	}
	return false
}

// A run offering only the image tool keeps the shipped limits. Any other tool
// set reads the extended limits from the environment.
func runBudgetFor(frozen []RunToolDefinition) runBudget {
	if !runExtended(frozen) {
		return runBudget{modelRequests: 6, toolCalls: 3, safeRetries: 2, outputTokens: responsesDefaultTokens}
	}
	return runBudget{
		modelRequests: envInt(os.Getenv, "AGENT_RUN_MAX_MODEL_REQUESTS", 16, 1, runMaxModelRequests),
		toolCalls:     envInt(os.Getenv, "AGENT_RUN_MAX_TOOL_CALLS", 12, 1, runMaxToolSteps),
		safeRetries:   2,
		outputTokens:  int64(envInt(os.Getenv, "AGENT_RUN_MAX_OUTPUT_TOKENS", 8192, 1, responsesMaxTokens)),
	}
}

// runAdmissionLimits returns the per-user concurrent and daily run limits.
func runAdmissionLimits() (active, daily int) {
	return envInt(os.Getenv, "AGENT_RUNS_PER_USER_ACTIVE", 2, 1, 100), envInt(os.Getenv, "AGENT_RUNS_PER_USER_DAY", 20, 1, 100000)
}

// EnabledToolsFromEnvironment reads AGENT_TOOLS_ENABLED: a comma-separated
// list of extra tool names. Empty means only the shipped image tool.
func EnabledToolsFromEnvironment() map[string]bool {
	out := map[string]bool{}
	for _, name := range strings.Split(os.Getenv("AGENT_TOOLS_ENABLED"), ",") {
		if name = strings.TrimSpace(name); runToolName.MatchString(name) {
			out[name] = true
		}
	}
	return out
}

// EnabledToolNames returns the ordered list to give ToolRegistry.Enable; the
// image tool stays enabled so the default flow is unchanged.
func EnabledToolNames(extras map[string]bool) []string {
	names := []string{"generate_image"}
	for _, name := range []string{"read_document", "analyze_plan", "create_style", "save_section", "build_document", "build_report", "search_templates", "search_project_notes"} {
		if extras[name] {
			names = append(names, name)
		}
	}
	return names
}

// envInt reads a positive integer. Anything else is the default and values
// above max are clamped, so a typo can never remove a limit.
func envInt(getenv func(string) string, name string, fallback, min, max int) int {
	value, err := strconv.Atoi(strings.TrimSpace(getenv(name)))
	if err != nil || value < min {
		return fallback
	}
	if value > max {
		return max
	}
	return value
}
