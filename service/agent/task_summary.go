package agent

import (
	"encoding/json"

	"service/model"
)

// TaskSummary is safe for both the conversation list and subscription worker.
// A completed worker turn may have stopped to request the next confirmation.
type TaskSummary struct {
	TaskState       string `json:"task_state,omitempty"`
	DesignCompleted int    `json:"design_completed,omitempty"`
	DesignTotal     int    `json:"design_total,omitempty"`
	RetryCount      int    `json:"retry_count,omitempty"`
}

func SummarizeTask(runID int64, status, errorCode string, goal []byte) TaskSummary {
	out := TaskSummary{TaskState: status}
	active := !model.AgentRunTerminal(status)
	if active {
		out.TaskState = "working"
	} else if errorCode == "provider_outcome_unknown" {
		out.TaskState = "unknown"
	}
	var g designGoal
	if len(goal) == 0 || len(goal) > model.AgentTaskSectionMaxBytes || json.Unmarshal(goal, &g) != nil ||
		g.Version < 1 || g.Version > runID || g.LastRun != runID || !designWorkflow(g.Intent.Workflow) ||
		g.Intent.Domain == "general" || len(g.Items) > model.MaxAgentQueryDesignItems {
		return out
	}
	unknown := false
	for _, item := range g.Items {
		switch {
		case item.ArtifactID != "":
			out.DesignCompleted++
		case item.ExecutionID != "":
			unknown = true
		case item.RunID > 0:
			out.RetryCount++
		}
	}
	out.DesignTotal = len(g.Items)
	switch {
	case active:
		return out
	case unknown || errorCode == "provider_outcome_unknown":
		out.TaskState = "unknown"
	case status == model.AgentRunStatusCancelled:
		return out
	case out.RetryCount > 0 && out.DesignCompleted > 0:
		out.TaskState = "partial"
	case out.RetryCount > 0:
		out.TaskState = "failed"
	case status == model.AgentRunStatusFailed && out.DesignCompleted > 0:
		out.TaskState = "partial"
	case status == model.AgentRunStatusFailed:
		return out
	case g.SelectionPending || g.Note != "" || len(g.Items) == 0 || out.DesignCompleted < out.DesignTotal || (g.Intent.Workflow == "design_document" && g.Document == ""):
		out.TaskState = "waiting"
	}
	return out
}
