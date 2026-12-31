package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"service/model"
)

// RunProcessor owns no in-memory job truth. Configure its optional timing fields
// before Run starts; every execution is fenced by a fresh repository claim.
type RunProcessor struct {
	Sources *RunSourceService
	repo    model.AgentRunRepository
	catalog RunModelCatalog
	files   RunFileReader
	cipher  *RunContextCipher
	usage   RunUsageRecorder
	tools   ToolRuntime

	ResponderFactory RunResponderFactory
	// Tasks, when set, gives extended runs the conversation's earlier progress
	// and lets tools extend it. Configure before Run starts.
	ProjectContext func(context.Context, int64, int64) (json.RawMessage, error)
	Tasks          TaskStore
	DesignPrice    func(context.Context, string) (int64, error)
	// Set only on creation of new interior proposals. Persist the policy with
	// the task, including when the evidence directory is unavailable.
	RequireRoomWorkflow bool
	RoomPreflight       *RoomPreflightGate
	RoomDeliveryDir     string
	// Assets, when set, lets tools store files and show them to the model.
	Assets        InternalAssetStore
	Workers       int
	LeaseDuration time.Duration
	RenewInterval time.Duration
	PollInterval  time.Duration
}

func NewRunProcessor(repo model.AgentRunRepository, catalog RunModelCatalog, files RunFileReader, cipher *RunContextCipher, usage RunUsageRecorder, tools ToolRuntime) *RunProcessor {
	return &RunProcessor{repo: repo, catalog: catalog, files: files, cipher: cipher, usage: usage, tools: tools,
		Workers: envInt(os.Getenv, "AGENT_WORKER_COUNT", 2, 1, 8), LeaseDuration: 90 * time.Second, RenewInterval: 10 * time.Second, PollInterval: time.Second}
}

// RunProcessorError contains an internal safe category, never a dependency error
// or a provider response. Run does not log prompts, encrypted state or keys.
type RunProcessorError struct{ Code string }

func (e *RunProcessorError) Error() string { return "Agent 任务处理暂不可用" }

// runMaxToolFailures caps consecutive tool failures before the model must stop
// calling tools and answer in text.
const runMaxToolFailures = 4

// runToolsClosedNote is appended to the input when the run may no longer
// execute tools, so the model reports progress instead of starting new work.
const runToolsClosedNote = "（系统提示：本轮已不能再调用工具。请不要调用任何工具，直接根据已有结果向用户说明：完成了什么、哪些没有完成或失败及原因、用户接下来可以怎么做。）"

type runProcessorTiming struct{ lease, renew, poll time.Duration }

func (p *RunProcessor) timing() runProcessorTiming {
	t := runProcessorTiming{lease: p.LeaseDuration, renew: p.RenewInterval, poll: p.PollInterval}
	if t.lease < time.Second || t.lease > 5*time.Minute {
		t.lease = 90 * time.Second
	}
	if t.renew <= 0 || t.renew > t.lease/3 {
		t.renew = t.lease / 3
	}
	if t.poll <= 0 || t.poll > time.Minute {
		t.poll = time.Second
	}
	return t
}

func (p *RunProcessor) Run(ctx context.Context) {
	if p == nil || ctx == nil {
		return
	}
	workers := p.Workers
	if workers < 1 || workers > 8 {
		workers = 2
	}
	timing := p.timing()
	var group sync.WaitGroup
	for i := 0; i < workers; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for ctx.Err() == nil {
				// A panic from any tool must not take down this worker (or the
				// process): the run keeps its lease and is recovered by lease
				// expiry, exactly as a worker crash would be.
				func() {
					defer func() {
						if recovered := recover(); recovered != nil {
							log.Printf("[AgentRunProcessor] worker recovered from panic type=%T", recovered)
						}
					}()
					_, err := p.RunOnce(ctx)
					if err != nil && ctx.Err() == nil {
						log.Printf("[AgentRunProcessor] execution error type=%T", err)
					}
				}()
				timer := time.NewTimer(timing.poll)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
		}()
	}
	group.Wait()
}

func (p *RunProcessor) RunOnce(ctx context.Context) (bool, error) {
	if p == nil || p.repo == nil || ctx == nil {
		return false, &RunProcessorError{Code: "processor_unavailable"}
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	claim, err := p.repo.Claim(ctx, p.timing().lease)
	if err != nil {
		return false, &RunProcessorError{Code: "claim_unavailable"}
	}
	if claim == nil {
		return false, nil
	}
	lease := newRunProcessorLease(ctx, p, *claim)
	defer lease.close()
	x := &runProcessorExecution{p: p, lease: lease}
	state, err := p.cipher.Open(claim.AgentRunRecord)
	if err != nil {
		code := "context_invalid"
		if errors.Is(err, ErrRunContextKeyUnavailable) || errors.Is(err, ErrRunContextUnavailable) {
			code = "context_key_unavailable"
		}
		// An unreadable checkpoint may refer to an active paid child. Preserve it
		// even when cancellation was requested; never guess that child is stopped.
		return true, x.park(code, time.Minute, false)
	}
	x.state, x.budget = state, runBudgetFor(state.Tools)
	if state.DesignPolicy {
		x.p = p.withDelivery(lease.ctx, claim.Run)
	}
	for {
		if lease.lost.Load() {
			return true, model.ErrAgentRunLeaseLost
		}
		if ctx.Err() != nil {
			// Keep the durable phase unchanged. Inflight recovery remains uncertain.
			return true, x.park("worker_stopping", time.Second, false)
		}
		var done bool
		switch state.Phase {
		case RunPhaseReady:
			done, err = x.prepare()
		case RunPhaseModelReady:
			done, err = x.callModel()
		case RunPhaseModelInflight:
			// No locally known response survived the crash. Store=false provides no
			// reliable way to retrieve it, and lease expiry never permits resending.
			state.Pending = &RunResponseCheckpoint{Status: "failed", Usage: ResponsesUsage{State: "missing"},
				Error: &ResponsesError{Code: "provider_outcome_unknown", RequestStarted: true, OutcomeUnknown: true}}
			x.setUsageRecord()
			state.Phase = RunPhaseUsagePending
			err = x.save(model.AgentRunCheckpoint{Status: x.modelStatus(), Stage: x.modelStage()}, true)
		case RunPhaseUsagePending:
			done, err = x.recordUsageAndAdvance()
		case RunPhaseToolPending:
			done, err = x.advanceTool()
		case RunPhaseFinalizing:
			done, err = x.finalize()
		default:
			done, err = true, x.park("context_invalid", time.Minute, false)
		}
		if err != nil || done {
			return true, err
		}
	}
}

type runProcessorLease struct {
	p          *RunProcessor
	parent     context.Context
	ctx        context.Context
	cancel     context.CancelFunc
	claim      model.AgentRunClaim // only the execution goroutine modifies this copy
	timing     runProcessorTiming
	lost       atomic.Bool
	userCancel atomic.Bool
	released   atomic.Bool
	stop       chan struct{}
	done       chan struct{}
	opMu       sync.Mutex
	opCancel   context.CancelFunc
}

func newRunProcessorLease(parent context.Context, p *RunProcessor, claim model.AgentRunClaim) *runProcessorLease {
	ctx, cancel := context.WithCancel(parent)
	l := &runProcessorLease{p: p, parent: parent, ctx: ctx, cancel: cancel, claim: claim, timing: p.timing(), stop: make(chan struct{}), done: make(chan struct{})}
	l.userCancel.Store(claim.Run.CancelRequested || claim.Run.Status == model.AgentRunStatusCancelRequested)
	// Capture immutable fencing data; Checkpoint updates the execution's record.
	id, owner := claim.Run.ID, claim.Run.LeaseOwner
	go func() {
		defer close(l.done)
		ticker := time.NewTicker(l.timing.renew)
		defer ticker.Stop()
		for {
			select {
			case <-l.stop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				if l.released.Load() {
					return
				}
				if err := l.renew(id, owner); err != nil {
					return
				}
			}
		}
	}()
	return l
}

func (l *runProcessorLease) close() {
	close(l.stop)
	l.cancel()
	<-l.done
}

func (l *runProcessorLease) markLost() {
	l.lost.Store(true)
	l.cancel()
}

func (l *runProcessorLease) noteCancellation() {
	l.userCancel.Store(true)
	l.opMu.Lock()
	if l.opCancel != nil {
		l.opCancel()
	}
	l.opMu.Unlock()
}

func (l *runProcessorLease) renew(id int64, owner string) error {
	if l.lost.Load() {
		return model.ErrAgentRunLeaseLost
	}
	if l.ctx.Err() != nil {
		return l.ctx.Err()
	}
	timeout := 5 * time.Second
	if l.timing.lease/3 < timeout {
		timeout = l.timing.lease / 3
	}
	ctx, cancel := context.WithTimeout(l.ctx, timeout)
	defer cancel()
	requested, err := l.p.repo.Renew(ctx, id, owner, l.timing.lease)
	if err != nil {
		// A failed renewal cannot prove continued ownership. Stop external work.
		l.markLost()
		return model.ErrAgentRunLeaseLost
	}
	if requested {
		l.noteCancellation()
	}
	return nil
}

func (l *runProcessorLease) fresh() error { return l.renew(l.claim.Run.ID, l.claim.Run.LeaseOwner) }

func (l *runProcessorLease) operation(cancelOnUser bool, timeout time.Duration) (context.Context, func()) {
	ctx, cancel := context.WithTimeout(l.ctx, timeout)
	if cancelOnUser {
		l.opMu.Lock()
		l.opCancel = cancel
		if l.userCancel.Load() {
			cancel()
		}
		l.opMu.Unlock()
	}
	return ctx, func() {
		if cancelOnUser {
			l.opMu.Lock()
			l.opCancel = nil
			l.opMu.Unlock()
		}
		cancel()
	}
}

type runProcessorExecution struct {
	p        *RunProcessor
	lease    *runProcessorLease
	state    *RunExecutionContext
	budget   runBudget
	prepared []json.RawMessage
	// images caches the tool images this claim sent, so a run does not
	// download the same file for every model request.
	images map[string][]byte
	design *designGoal
}

func (x *runProcessorExecution) save(cp model.AgentRunCheckpoint, seal bool) error {
	if x.lease.lost.Load() {
		return model.ErrAgentRunLeaseLost
	}
	if x.lease.userCancel.Load() && !model.AgentRunTerminal(cp.Status) {
		cp.Status = model.AgentRunStatusCancelRequested
	}
	if seal {
		ciphertext, err := x.p.cipher.Seal(x.lease.claim.AgentRunRecord, x.state)
		if err != nil {
			return err
		}
		cp.ContextCiphertext = ciphertext
	}
	// Shutdown must not discard an already received response. The DB fence still
	// applies to this bounded cleanup context; it does not revive an old lease.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(x.lease.parent), 5*time.Second)
	defer cancel()
	record, err := x.p.repo.Checkpoint(ctx, x.lease.claim.Run.ID, x.lease.claim.Run.LeaseOwner, cp)
	if errors.Is(err, model.ErrAgentRunLeaseLost) {
		x.lease.markLost()
		return err
	}
	if err != nil || record == nil {
		return &RunProcessorError{Code: "checkpoint_unavailable"}
	}
	x.lease.claim.AgentRunRecord = *record
	if record.Run.CancelRequested {
		x.lease.noteCancellation()
	}
	if cp.Release || model.AgentRunTerminal(cp.Status) {
		x.lease.released.Store(true)
	}
	return nil
}

func (x *runProcessorExecution) park(code string, delay time.Duration, seal bool) error {
	if delay < time.Second {
		delay = time.Second
	}
	stage := x.lease.claim.Run.CurrentStage
	if stage == "" {
		stage = "read_files"
	}
	return x.save(model.AgentRunCheckpoint{Status: model.AgentRunStatusRetryWaiting, Stage: stage,
		ErrorCode: code, ErrorMessage: runProcessorMessage(code), Release: true, RetryAfter: delay}, seal)
}

func (x *runProcessorExecution) finish(status, code string, step *model.AgentRunStep) error {
	cp := model.AgentRunCheckpoint{Status: status, Stage: x.lease.claim.Run.CurrentStage,
		ErrorCode: code, ErrorMessage: runProcessorMessage(code), Step: step}
	if status == model.AgentRunStatusCompleted {
		cp.Stage = "finalize_result"
	}
	if cp.Stage == "" {
		cp.Stage = "read_files"
	}
	// Visible text is committed only with its delta by the collector. A crash
	// may leave the encrypted snapshot behind that independent stream journal;
	// never overwrite the journal from a recovered (older) context at terminal.
	return x.save(cp, false)
}

func (x *runProcessorExecution) modelStatus() string {
	if x.state != nil && x.state.ToolCount > 0 {
		return model.AgentRunStatusWaitingTool
	}
	return model.AgentRunStatusUnderstanding
}

func (x *runProcessorExecution) modelStage() string {
	if x.state != nil && x.state.ToolCount > 0 {
		return model.AgentRunStagePlanNext
	}
	return "understand_requirements"
}

func runStandardStep(code, status string) *model.AgentRunStep {
	// Choosing the next tool is a run stage, not an extra deliverable.
	// The final step only starts when the model has stopped calling tools.
	if code == model.AgentRunStagePlanNext {
		return nil
	}
	step := &model.AgentRunStep{StepCode: code, Status: status}
	switch code {
	case "read_files":
		step.StepName, step.StepOrder = "读取资料", 10
	case "understand_requirements":
		step.StepName, step.StepOrder = "理解需求", 20
	case "finalize_result":
		step.StepName, step.StepOrder = "整理最终结果", 900
	}
	if status == "completed" {
		step.Progress = 100
	}
	return step
}

func runProcessorMessage(code string) string {
	switch code {
	case model.AgentImageConfirmationRequired:
		return "请确认绘图张数与费用，15 分钟内未确认将结束本次任务。"
	case "image_confirmation_expired":
		return "绘图确认失效，已停止新增绘图。请先核对原任务、已有成果和扣费记录。"
	case "":
		return ""
	case "intent_invalid":
		return "未能可靠识别本次需求，请补充具体要求后重新提交"
	case "intent_tool_forbidden":
		return "本次需求未授权绘图，已阻止工具执行"
	case "document_unavailable":
		return "未能生成 PDF，请检查资料是否齐全，或稍后重试"
	case "report_arguments_invalid":
		return "报告结构有误。请检查标题、首节摘要、正文和表格列数，表头下需有分隔行"
	case "section_text_missing":
		return "章节缺少设计内容，请结合本项目的空间条件和日常使用重新撰写，不要只列文件名和页码。"
	case "section_too_large":
		return "方案章节超出可保存范围，请缩短说明或材料表后重试"
	case "project_not_bound":
		return "本会话没有可访问的项目"
	case "design_incomplete":
		return "本轮仍有未完成的交付项，已保存进度"
	case "drawing_price_changed":
		return "绘图单价已变动，请查看最新报价后再确认。"
	case "workflow_unavailable":
		return "当前能力尚不能完成这项需求，请查看说明"
	case "user_cancelled":
		return "任务已取消"
	case "context_key_unavailable", "context_invalid":
		return "任务恢复信息暂不可用，正在等待处理"
	case "plan_request_rejected":
		return "平面图识别服务未接受本次请求，任务已停止。请保留原任务并联系平台核查。"
	case "provider_outcome_unknown":
		return "模型请求结果尚未确认，已暂停自动重试"
	case "rate_limited":
		return "模型服务繁忙，稍后重试"
	case "invalid_input":
		return "模型请求参数校验未通过"
	case "input_too_large", "context_limit":
		return "任务资料或上下文超过处理范围"
	case "attachment_changed":
		return "上传资料与任务记录不一致"
	case "files_unavailable":
		return "任务资料暂不可读取"
	case "tool_limit", "model_call_limit":
		return "本次任务已达到调用次数上限"
	case "model_unavailable", "tool_runtime_unavailable":
		return "任务所需的模型或绘图工具暂不可用，请核对任务状态。"
	case "tool_pending_retry", "tool_result_invalid":
		return "工具任务正在等待结果确认"
	case "task_state_unavailable":
		return "任务进展暂不可读取，正在等待处理"
	case "internal_assets_unavailable":
		return "工具产出的文件暂不可读取，正在等待处理"
	case "tool_failed", "tool_cancelled":
		return "工具任务未能完成"
	case "insufficient_stones":
		return "灵石余额不足，未创建绘图任务"
	case "image_limit_exceeded":
		return "已达到本次确认的绘图张数上限"
	case "room_plan_unclear":
		return "无法确认房间布局，未提交本张绘图。请核对房间范围或补充清晰的平面图。"
	case "image_reference_unavailable":
		return "参考图片不可用，请重新上传后提交"
	case "image_arguments_invalid":
		return "绘图要求暂不可执行，请调整描述后提交"
	case "drawing_unavailable":
		return "绘图服务暂不可用，未创建绘图任务"
	case "image_generation_failed":
		return "绘图未能完成，灵石已按实际结果结算"
	case "usage_invalid", "usage_unavailable":
		return "模型用量正在等待核对"
	case "incomplete":
		return "模型未能完整完成请求"
	default:
		return "任务处理暂不可用，请稍后查看"
	}
}
