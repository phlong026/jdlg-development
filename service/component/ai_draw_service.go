package component

import (
	"context"
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"service/model"
)

// AIDrawRepository is the shared transaction boundary for legacy HTTP requests,
// Agent child creation, dispatch and settlement. It never uses Redis as a wallet.
type AIDrawRepository interface {
	Create(context.Context, model.AIDrawCreateInput, func(model.AIPricing) (model.AIDrawFrozen, error)) (*model.AIDrawTask, error)
	GetByTaskNo(context.Context, string) (*model.AIDrawTask, error)
	GetOwned(context.Context, int64, string) (*model.AIDrawTask, error)
	BeginDispatch(context.Context, string) (*model.AIDrawTask, error)
	Settle(context.Context, model.AIDrawSettlement) (*model.AIDrawTask, error)
	CancelPending(context.Context, int64, string, *model.AIDrawAgentGuard) (*model.AIDrawTask, error)
	ReleaseUnsent(context.Context, string) error
	RequeueUnsent(context.Context, int) (int, error)
}

type AIDrawCreateInput struct {
	UserID         int64
	TaskNo         string
	Scene          string
	ToolID         int64
	Payload        map[string]interface{}
	Agent          *model.AIDrawAgentGuard
	Template       *model.TemplateDrawIntent
	BindTemplate   func(map[string]interface{}, *model.Template)
	PreparedPrompt bool               // trusted Agent service only; ignored for ordinary clients
	BillingTitle   func(int64) string // trusted local display label, never client payload
}

type AIDrawService struct{ store AIDrawRepository }

func NewAIDrawService(store AIDrawRepository) *AIDrawService { return &AIDrawService{store: store} }

func (s *AIDrawService) Create(ctx context.Context, in AIDrawCreateInput) (*model.AIDrawTask, error) {
	if s == nil || s.store == nil {
		return nil, model.ErrAIDrawUnavailable
	}
	if ctx == nil || in.UserID <= 0 || in.Payload == nil || len(in.Scene) == 0 || len(in.Scene) > 64 {
		return nil, model.ErrAIDrawInvalid
	}
	if in.Agent != nil && in.Scene != "ai_draw_single" && in.Scene != "ai_draw_multi" {
		return nil, model.ErrAIDrawInvalid
	}
	if in.TaskNo == "" && in.Agent == nil {
		in.TaskNo = strings.ReplaceAll(uuid.NewString(), "-", "")
	}
	// Clone once before the transactional callback; never let caller mutation
	// change a frozen paid request. JSON also rejects NaN and invalid values.
	raw, err := json.Marshal(in.Payload)
	if err != nil || len(raw) > 1<<20 {
		return nil, model.ErrAIDrawInvalid
	}
	var payload map[string]interface{}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if decoder.Decode(&payload) != nil {
		return nil, model.ErrAIDrawInvalid
	}
	if in.Agent == nil {
		for key := range payload {
			if strings.HasPrefix(key, "agent_") {
				delete(payload, key)
			}
		}
	}
	request := model.AIDrawCreateInput{UserID: in.UserID, TaskNo: in.TaskNo, Scene: in.Scene, ToolID: in.ToolID, Agent: in.Agent}
	if in.Template != nil {
		if in.Agent != nil || in.BindTemplate == nil {
			return nil, model.ErrAIDrawInvalid
		}
		request.Template = in.Template
		request.BindTemplate = func(t *model.Template) { in.BindTemplate(payload, t) }
	}
	return s.store.Create(ctx, request, func(pricing model.AIPricing) (model.AIDrawFrozen, error) {
		count := int64(1)
		var extra map[string]interface{}
		d := json.NewDecoder(strings.NewReader(pricing.GetExtraConfig()))
		d.UseNumber()
		if d.Decode(&extra) == nil {
			for _, key := range []string{"generate_count", "default_generate_count"} {
				if value, ok := extra[key]; ok {
					if n, ok := drawWholeNumber(value); ok && n > 0 {
						count = n
						break
					}
				}
			}
		}
		if value, exists := payload["generate_count"]; exists {
			n, ok := drawWholeNumber(value)
			if !ok {
				return model.AIDrawFrozen{}, model.ErrAIDrawInvalid
			}
			count = n
		}
		if in.Agent != nil && (count < 1 || count > 3) {
			return model.AIDrawFrozen{}, model.ErrAIDrawInvalid
		}
		if count < 1 {
			count = 1
		}
		if count > 3 {
			count = 3
		}
		if strings.HasPrefix(in.Scene, "ai_chat") || in.Scene == "building_code_chat" {
			count = 1
		}
		payload["generate_count"] = count
		if strings.HasPrefix(in.Scene, "ai_draw") {
			if in.Agent != nil && in.PreparedPrompt {
				prompt, _ := payload["prompt"].(string)
				if strings.TrimSpace(prompt) == "" || len(prompt) > 32<<10 {
					return model.AIDrawFrozen{}, model.ErrAIDrawInvalid
				}
			} else {
				payload["prompt"] = BuildAIDrawPrompt(payload)
			}
		}
		frozen, err := json.Marshal(payload)
		if err != nil {
			return model.AIDrawFrozen{}, model.ErrAIDrawInvalid
		}
		title := "AI生成-" + strconv.FormatInt(count, 10) + "张"
		if in.BillingTitle != nil {
			title = in.BillingTitle(count)
		}
		return model.AIDrawFrozen{PayloadJSON: string(frozen), GenerateCount: count, BillingTitle: title}, nil
	})
}

func drawWholeNumber(value interface{}) (int64, bool) {
	switch v := value.(type) {
	case json.Number:
		n, err := strconv.ParseInt(v.String(), 10, 64)
		return n, err == nil
	case int:
		return int64(v), true
	case int64:
		return v, true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v < math.MinInt64 || v >= math.MaxInt64 || math.Trunc(v) != v {
			return 0, false
		}
		return int64(v), true
	default:
		return 0, false
	}
}

func (s *AIDrawService) GetOwned(ctx context.Context, userID int64, no string) (*model.AIDrawTask, error) {
	if s == nil || s.store == nil {
		return nil, model.ErrAIDrawUnavailable
	}
	return s.store.GetOwned(ctx, userID, no)
}
func (s *AIDrawService) Settle(ctx context.Context, input model.AIDrawSettlement) (*model.AIDrawTask, error) {
	if s == nil || s.store == nil {
		return nil, model.ErrAIDrawUnavailable
	}
	return s.store.Settle(ctx, input)
}
func (s *AIDrawService) CancelUnsent(ctx context.Context, userID int64, no string, guard *model.AIDrawAgentGuard) (*model.AIDrawTask, error) {
	if s == nil || s.store == nil {
		return nil, model.ErrAIDrawUnavailable
	}
	return s.store.CancelPending(ctx, userID, no, guard)
}
