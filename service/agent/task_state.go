package agent

import (
	"context"
	"encoding/json"

	"service/model"
)

// agentTaskProgressMaxBytes bounds the task progress block given to the model.
const agentTaskProgressMaxBytes = 8 << 10

const taskProgressPrefix = "任务进展（本会话此前轮次留下的记录，供你接着做；以工具最新返回为准）：\n"

// TaskStore reads and extends a conversation's task progress across runs.
type TaskStore interface {
	Load(context.Context, int64, int64) (*model.AgentTaskState, error)
	// Update applies one mutation as the run that holds the lease.
	Update(context.Context, model.AgentTaskUpdate, func(*model.AgentTaskState) error) (*model.AgentTaskState, error)
}

// taskProgressInput renders saved progress as one input item. Small sections
// go first; a section that does not fit the budget is left out and named, so
// the model still knows it exists.
func taskProgressInput(state *model.AgentTaskState) json.RawMessage {
	sections := []struct {
		name  string
		value json.RawMessage
	}{{"goal", state.Goal}, {"style", state.Style}, {"counters", state.Counters}, {"plan", state.Plan}, {"document", state.Document}}
	rendered, omitted := map[string]json.RawMessage{}, []string{}
	for _, section := range sections {
		if len(section.value) == 0 {
			continue
		}
		rendered[section.name] = section.value
		if len(renderProgress(rendered)) > agentTaskProgressMaxBytes-len(taskProgressPrefix) {
			delete(rendered, section.name)
			omitted = append(omitted, section.name)
		}
	}
	if len(rendered) == 0 && len(omitted) == 0 {
		return nil
	}
	if len(omitted) > 0 {
		raw, _ := json.Marshal(omitted)
		rendered["_omitted"] = raw
	}
	body, _ := json.Marshal(map[string]any{"type": "message", "role": "user", "content": []any{map[string]string{"type": "input_text", "text": taskProgressPrefix + string(renderProgress(rendered))}}})
	return body
}

func renderProgress(rendered map[string]json.RawMessage) []byte {
	body, _ := json.Marshal(rendered) // object keys are sorted, so the block is stable
	return body
}
