package agent

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"service/component"
	"service/config"
	"service/model"
)

// Only external bytes are simulated. Reservations, queue claims, leases, tool
// dispatch, charges, settlement, artifacts and query projections use production
// services and a disposable MySQL database.
type acceptanceObjects struct {
	mu      sync.Mutex
	objects map[string][]byte
	signed  []string
}

func (*acceptanceObjects) Ready() bool                          { return true }
func (*acceptanceObjects) ObjectKey(key string) (string, error) { return "acceptance/" + key, nil }
func (s *acceptanceObjects) Put(ctx context.Context, key, _ string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !strings.HasPrefix(key, "acceptance/agent/") {
		return errors.New("non-fixture object rejected")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = append([]byte(nil), data...)
	return nil
}
func (s *acceptanceObjects) Get(ctx context.Context, key string, limit int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.objects[key]
	if !ok || int64(len(data)) > limit {
		return nil, errors.New("fixture object unavailable")
	}
	return append([]byte(nil), data...), nil
}
func (s *acceptanceObjects) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, key)
	return nil
}
func (s *acceptanceObjects) PreviewURL(ctx context.Context, key string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.objects[key]; !ok {
		return "", errors.New("fixture object unavailable")
	}
	s.signed = append(s.signed, key)
	return "https://preview.acceptance.example.test/" + key + "?signature=temporary-fixture", nil
}

type acceptanceDraw struct {
	*component.AIDrawService
	loseReply atomic.Bool
}

func (s *acceptanceDraw) Create(ctx context.Context, in component.AIDrawCreateInput) (*model.AIDrawTask, error) {
	child, err := s.AIDrawService.Create(ctx, in)
	if err == nil && s.loseReply.Swap(false) {
		return nil, errors.New("injected lost child commit reply")
	}
	return child, err
}

type acceptanceArtifacts struct {
	model     *model.AgentArtifactModel
	loseReply atomic.Bool
}

func (s *acceptanceArtifacts) EnsureFromChild(ctx context.Context, in model.AgentArtifactEnsureInput) ([]model.AgentArtifactRecord, error) {
	result, err := s.model.EnsureFromChild(ctx, in)
	if err == nil && s.loseReply.Swap(false) {
		return nil, errors.New("injected lost artifact commit reply")
	}
	return result, err
}

type acceptanceModelReply struct {
	name      string
	arguments json.RawMessage
	text      string
	planning  bool
}
type acceptanceDrawReply struct {
	status  int
	data    []byte
	unknown bool
}
type acceptanceDrawRequest struct {
	fields     map[string]json.RawMessage
	references [][]byte
}

type acceptanceFixture struct {
	db            *sql.DB
	ctx           context.Context
	files         *AttachmentService
	objects       *acceptanceObjects
	runs          *model.AgentRunModel
	service       *RunService
	catalog       *CatalogService
	cipher        *RunContextCipher
	tools         *ImageToolRuntime
	draw          *acceptanceDraw
	artifactFault *acceptanceArtifacts
	artifacts     *model.AgentArtifactModel
	store         *model.AIDrawStore
	query         *QueryService
	pool          *component.RequestPool
	processor     *component.AITaskProcessor
	tasks         *model.AITaskModel
	mu            sync.Mutex
	modelReplies  []acceptanceModelReply
	drawReplies   []acceptanceDrawReply
	modelRequests []map[string]json.RawMessage
	drawRequests  []acceptanceDrawRequest
	unexpected    []string
}

// Fixed planner responses exercise the orchestration contract. They do not
// measure a live model's ability to recognize the user's intent.
func acceptanceIntentReply(t *testing.T, action string, attachments []string, source string, count int64) acceptanceModelReply {
	t.Helper()
	plan := model.AgentIntentPlan{
		Action: action, Workflow: "image", Scope: "single", Target: "别墅设计方案",
		AttachmentIDs: append([]string{}, attachments...), SourceArtifactID: source,
		PreserveStructure: true, ReuseStyle: source != "", Style: "现代中式",
		Constraints: []string{"保留建筑结构"}, ExpectedOutput: "image", MissingInputs: []string{},
	}
	if action == "analyze" {
		plan.Workflow, plan.Scope, plan.ExpectedOutput, plan.AnalysisOnly = "general", "unspecified", "text", true
	} else {
		plan.ExpectedCount = &count
		if count > 1 {
			plan.Scope = "selected"
		}
	}
	if err := model.ValidateAgentIntentPlan(plan); err != nil {
		t.Fatal("invalid acceptance planner fixture", err)
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	return acceptanceModelReply{text: string(raw), planning: true}
}

func acceptancePNG(t *testing.T, shade uint8) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, 24, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 24; x++ {
			im.Set(x, y, color.RGBA{R: shade, G: uint8(x), B: uint8(y), A: 255})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, im); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// A complete one-page PDF with a catalog, page tree, font, content and xref.
// Provider fixtures verify exact transport bytes; they do not claim to test an
// actual model's architectural understanding or visual accuracy.
func acceptancePDF() []byte {
	content := "BT /F1 14 Tf 50 750 Td (Two storeys; stone facade; pitched roof; preserve structure.) Tj ET\n"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content),
	}
	var out bytes.Buffer
	out.WriteString("%PDF-1.7\n")
	offsets := []int{0}
	for i, object := range objects {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(offsets))
	for _, offset := range offsets[1:] {
		fmt.Fprintf(&out, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets), xref)
	return out.Bytes()
}

func newAcceptanceFixture(t *testing.T) *acceptanceFixture {
	t.Helper()
	db := runProcessorMySQLDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	if _, err := db.ExecContext(ctx, "ALTER TABLE users ADD COLUMN stones BIGINT UNSIGNED NOT NULL DEFAULT 1000"); err != nil {
		t.Fatal(err)
	}
	for _, setup := range []func() error{model.NewOSSFileModel(db).InitTable, model.NewAITaskModel(db).InitTable,
		model.NewStoneRecordModel(db).InitTable, model.NewUserOrderModel(db).InitTable, model.NewAIPricingModel(db, nil).InitTable,
		model.NewAIAPIConfigModel(db, nil).InitTable} {
		if err := setup(); err != nil {
			t.Fatal(err)
		}
	}
	ddl, err := os.ReadFile("../sql/agent_draw_v1_up.sql")
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, line := range strings.Split(string(ddl), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "--") {
			lines = append(lines, line)
		}
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Fixed checked-in migration strings contain no embedded semicolons. Keep
	// PREPARE/EXECUTE on one connection, as the production migration runner does.
	for _, statement := range strings.Split(strings.Join(lines, "\n"), ";") {
		if strings.TrimSpace(statement) != "" {
			if _, err := conn.ExecContext(ctx, statement); err != nil {
				conn.Close()
				t.Fatal(err)
			}
		}
	}
	conn.Close()
	if _, err := db.ExecContext(ctx, "UPDATE ai_pricing SET stones=CASE scene WHEN 'ai_draw_single' THEN 7 ELSE 11 END WHERE scene IN ('ai_draw_single','ai_draw_multi')"); err != nil {
		t.Fatal(err)
	}
	providers := model.NewAgentProviderModel(db)
	provider := &model.AIAPIConfig{TaskType: "ai_agent", ProviderCode: "acceptance", ProviderName: "Acceptance", ProtocolType: "openai_responses", IsActive: true,
		APIEndpoint: "https://model.acceptance.example.test/v1/responses", Method: "POST", APIKey: "env:AGENT_PROVIDER_KEY_ACCEPTANCE", APIKeyLocation: "header_bearer", APIKeyName: "Authorization", Headers: "{}"}
	if err := providers.Save(ctx, provider); err != nil {
		t.Fatal(err)
	}
	models := model.NewAgentCatalogModel(db)
	entry := &model.AgentModelCatalog{ModelCode: "acceptance_design", DisplayName: "验收设计模型", ProviderCode: provider.ProviderCode, APIConfigID: &provider.ID, ModelID: "acceptance-private-model",
		CapabilityJSON: `["text","image_input","pdf_input","function_call"]`, Currency: "USD", IsEnabled: true, IsDefault: true,
		InputPricePerMillion: 1000000, CachedInputPricePerMillion: 200000, OutputPricePerMillion: 4000000}
	if err := models.Save(ctx, entry); err != nil {
		t.Fatal(err)
	}
	catalog := NewCatalogService(models, providers)
	catalog.lookup = func(name string) (string, bool) {
		return "acceptance-model-credential", name == "AGENT_PROVIDER_KEY_ACCEPTANCE"
	}
	cipher, _, _ := runCipherFixture(t)
	f := &acceptanceFixture{db: db, ctx: ctx, objects: &acceptanceObjects{objects: map[string][]byte{}}, runs: model.NewAgentRunModel(db), catalog: catalog,
		cipher: cipher, artifacts: model.NewAgentArtifactModel(db), store: model.NewAIDrawStore(db), tasks: model.NewAITaskModel(db)}
	f.files = NewAttachmentService(model.NewAgentAttachmentModel(db), f.objects)
	f.draw = &acceptanceDraw{AIDrawService: component.NewAIDrawService(f.store)}
	f.artifactFault = &acceptanceArtifacts{model: f.artifacts}
	f.tools = NewImageToolRuntime(f.draw, f.artifactFault)
	f.service = NewRunService(f.runs, catalog, cipher, f.tools)
	f.query = NewQueryService(model.NewAgentQueryModel(db), f.objects, f.objects)
	cfg := &config.Config{}
	cfg.COS.Prefix = "acceptance"
	cfg.AI.LaoZhangAPIKey = "acceptance-draw-credential"
	cfg.AI.LaoZhangImageBaseURL = "https://api2.laozhang.ai"
	cfg.AI.LaoZhangImageModel = "gpt-image-2.5-sunburst-vip"
	// This outer acceptance owns the package's only pool, with -count=1 as in
	// CI. No production global processor is initialized, and no polling starts.
	if component.GetRequestPool() != nil {
		t.Fatal("acceptance requires an isolated request pool")
	}
	f.pool = component.InitRequestPool(1, 8, cfg)
	f.pool.AgentHTTPClient = &http.Client{Transport: responsesTestTransport(f.drawHTTP)}
	f.pool.AgentStorage = f.objects
	preview := acceptancePNG(t, 180)
	f.pool.AgentWatermark = func([]byte) ([]byte, error) { return append([]byte(nil), preview...), nil }
	f.processor = component.NewAITaskProcessor(f.tasks, nil, nil, model.NewStoneRecordModel(db), nil, nil, nil, f.pool, cfg)
	f.processor.SetPrivateReferenceResolver(NewDrawReferenceResolver(model.NewAgentDrawReferenceModel(db), f.files, f.artifacts, f.objects))
	t.Cleanup(func() {
		f.processor.Stop()
		acceptanceWait(t, func() bool {
			stats := f.pool.GetStats()
			return stats["active_workers"].(int) == 0 && stats["queue_size"].(int) == 0
		})
		f.pool.Stop()
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.unexpected) != 0 || len(f.modelReplies) != 0 || len(f.drawReplies) != 0 {
			t.Errorf("unmatched fixture requests/replies: rejected=%d model=%d draw=%d", len(f.unexpected), len(f.modelReplies), len(f.drawReplies))
		}
	})
	return f
}

func (f *acceptanceFixture) modelHTTP(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if req.URL.String() != "https://model.acceptance.example.test/v1/responses" || req.Method != http.MethodPost || req.Header.Get("Authorization") != "Bearer acceptance-model-credential" || len(f.modelReplies) == 0 {
		f.unexpected = append(f.unexpected, "model")
		return nil, errors.New("non-fixture model request rejected")
	}
	var body map[string]json.RawMessage
	if json.NewDecoder(req.Body).Decode(&body) != nil {
		return nil, errors.New("invalid fixture request")
	}
	reply := f.modelReplies[0]
	var format struct {
		Format struct {
			Type   string `json:"type"`
			Strict bool   `json:"strict"`
		} `json:"format"`
	}
	if raw := body["text"]; len(raw) != 0 && json.Unmarshal(raw, &format) != nil {
		return nil, errors.New("invalid fixture response format")
	}
	var tools []json.RawMessage
	if raw := body["tools"]; len(raw) != 0 && json.Unmarshal(raw, &tools) != nil {
		return nil, errors.New("invalid fixture tool definitions")
	}
	if reply.planning && (format.Format.Type != "json_schema" || !format.Format.Strict || len(tools) != 0) ||
		!reply.planning && format.Format.Type == "json_schema" ||
		strings.Contains(string(body["input"]), "acceptance-private-intent-output") {
		f.unexpected = append(f.unexpected, "planning_contract")
		return nil, errors.New("planner tools, format or output replay violated fixture contract")
	}
	f.modelRequests = append(f.modelRequests, body)
	f.modelReplies = f.modelReplies[1:]
	seq := len(f.modelRequests)
	var output []any
	stream := ""
	if reply.arguments != nil {
		output = []any{map[string]any{"id": fmt.Sprintf("rs_%d", seq), "type": "reasoning", "summary": []any{}, "encrypted_content": "acceptance-private-reasoning"},
			map[string]any{"id": fmt.Sprintf("fc_%d", seq), "type": "function_call", "call_id": fmt.Sprintf("call_%d", seq), "name": reply.name, "arguments": string(reply.arguments), "status": "completed"}}
	} else {
		messageID := fmt.Sprintf("msg_%d", seq)
		if reply.planning {
			messageID = fmt.Sprintf("acceptance-private-intent-output-%d", seq)
		}
		output = []any{map[string]any{"id": messageID, "type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": reply.text, "annotations": []any{}}}}}
		delta, _ := json.Marshal(map[string]any{"type": "response.output_text.delta", "delta": reply.text})
		stream += responsesTestEvent(string(delta))
	}
	terminal, _ := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{"id": fmt.Sprintf("resp_%d", seq), "object": "response", "status": "completed", "model": "acceptance-private-model", "output": output,
		"usage": map[string]any{"input_tokens": 10, "input_tokens_details": map[string]any{"cached_tokens": 4}, "output_tokens": 5, "total_tokens": 15}}})
	stream += responsesTestEvent(string(terminal))
	return responsesTestReply(io.NopCloser(strings.NewReader(stream)), http.StatusOK), nil
}
func (f *acceptanceFixture) drawHTTP(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if req.URL.Host != "api2.laozhang.ai" || req.URL.RawQuery != "" || req.Method != http.MethodPost ||
		req.Header.Get("Authorization") != "Bearer acceptance-draw-credential" || len(f.drawReplies) == 0 {
		f.unexpected = append(f.unexpected, "draw")
		return nil, errors.New("non-fixture draw request rejected")
	}
	trace := acceptanceDrawRequest{fields: make(map[string]json.RawMessage)}
	switch req.URL.Path {
	case "/v1/images/generations":
		if req.Header.Get("Content-Type") != "application/json" || json.NewDecoder(req.Body).Decode(&trace.fields) != nil ||
			trace.fields["image"] != nil || trace.fields["images"] != nil {
			return nil, errors.New("invalid fixture text-to-image request")
		}
	case "/v1/images/edits":
		if err := req.ParseMultipartForm(1 << 20); err != nil {
			return nil, errors.New("invalid fixture image edit request")
		}
		defer req.MultipartForm.RemoveAll()
		parts := req.MultipartForm.File["image[]"]
		if len(parts) == 0 || len(req.MultipartForm.File) != 1 {
			return nil, errors.New("image edit missing private references")
		}
		for field, values := range req.MultipartForm.Value {
			if len(values) != 1 {
				return nil, errors.New("duplicate edit form field")
			}
			trace.fields[field], _ = json.Marshal(values[0])
		}
		for _, part := range parts {
			if part.Header.Get("Content-Type") != "image/png" {
				return nil, errors.New("incorrect image edit MIME")
			}
			file, err := part.Open()
			if err != nil {
				return nil, err
			}
			data, err := io.ReadAll(file)
			file.Close()
			if err != nil {
				return nil, err
			}
			trace.references = append(trace.references, data)
		}
	default:
		f.unexpected = append(f.unexpected, "draw")
		return nil, errors.New("unknown fixture draw endpoint")
	}
	f.drawRequests = append(f.drawRequests, trace)
	reply := f.drawReplies[0]
	f.drawReplies = f.drawReplies[1:]
	if reply.unknown {
		return nil, errors.New("acceptance-private-provider-connection-failure")
	}
	responseBody := []byte(`{"error":{"message":"acceptance-private-provider-error"}}`)
	if reply.status == http.StatusOK {
		responseBody, _ = json.Marshal(map[string]any{"data": []any{map[string]any{"b64_json": base64.StdEncoding.EncodeToString(reply.data)}}})
	}
	return &http.Response{StatusCode: reply.status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(responseBody))}, nil
}
func (f *acceptanceFixture) replies(models []acceptanceModelReply, drawings ...acceptanceDrawReply) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.modelReplies = append(f.modelReplies, models...)
	f.drawReplies = append(f.drawReplies, drawings...)
}
func (f *acceptanceFixture) counts() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.modelRequests), len(f.drawRequests)
}
func acceptanceWait(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("fixture asynchronous operation did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
func (f *acceptanceFixture) advance(t *testing.T, no string) *model.AgentRunRecord {
	t.Helper()
	// Advance a persisted retry schedule, never synthesize a business status,
	// checkpoint, lease, message, child or ledger to make a scenario pass.
	if _, err := f.db.ExecContext(f.ctx, "UPDATE agent_runs SET next_retry_at=NULL WHERE task_no=?", no); err != nil {
		t.Fatal(err)
	}
	worker := NewRunProcessor(f.runs, f.catalog, f.files, f.cipher, model.NewAgentUsageModel(f.db), f.tools)
	worker.ResponderFactory = func(connection ResponsesConnection) (RunResponder, error) {
		connection.HTTPClient = &http.Client{Transport: responsesTestTransport(f.modelHTTP)}
		return NewResponsesAdapter(connection)
	}
	if claimed, err := worker.RunOnce(f.ctx); err != nil || !claimed {
		t.Fatalf("real worker: claimed=%v error=%v", claimed, err)
	}
	row, err := f.runs.Find(f.ctx, 1, no)
	if err != nil {
		t.Fatal(err)
	}
	return row
}
func (f *acceptanceFixture) child(t *testing.T, runID int64) *model.AIDrawTask {
	t.Helper()
	var no string
	if err := f.db.QueryRowContext(f.ctx, "SELECT task_no FROM ai_tasks WHERE agent_run_id=?", runID).Scan(&no); err != nil {
		t.Fatal(err)
	}
	child, err := f.store.GetOwned(f.ctx, 1, no)
	if err != nil {
		t.Fatal(err)
	}
	return child
}
func (f *acceptanceFixture) dispatch(t *testing.T, child *model.AIDrawTask, expected string) *model.AIDrawTask {
	t.Helper()
	rows, err := f.tasks.ClaimPendingTasks(10)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range rows {
		if row.TaskNo == child.TaskNo {
			found = true
		}
	}
	if !found {
		t.Fatal("real task queue did not claim child")
	}
	if err := f.processor.ProcessSingleTask(child.TaskNo); err != nil {
		t.Fatal(err)
	}
	var result *model.AIDrawTask
	acceptanceWait(t, func() bool {
		result, err = f.store.GetOwned(f.ctx, 1, child.TaskNo)
		return err == nil && result.DispatchState == expected
	})
	acceptanceWait(t, func() bool {
		stats := f.pool.GetStats()
		return stats["active_workers"].(int) == 0 && stats["queue_size"].(int) == 0
	})
	// GetOwned reads the task and optional Agent fields with separate queries.
	// A read spanning the callback's commit can observe the earlier task body
	// with a newly resolved dispatch marker. Once the worker has finished its
	// callback, read the settled facts again instead of returning that poll.
	settled, err := f.store.GetOwned(f.ctx, 1, child.TaskNo)
	if err != nil || settled == nil {
		t.Fatal("cannot read completed worker settlement", err)
	}
	if result.Status != settled.Status || result.GeneratedCount != settled.GeneratedCount || result.RefundedStones != settled.RefundedStones {
		t.Logf("settlement crossed poll: status=%s->%s generated=%d->%d refunded=%d->%d dispatch=%s->%s",
			result.Status, settled.Status, result.GeneratedCount, settled.GeneratedCount, result.RefundedStones, settled.RefundedStones, result.DispatchState, settled.DispatchState)
	}
	if settled.DispatchState != expected {
		t.Fatalf("worker dispatch mismatch: status=%s dispatch=%s want=%s generated=%d refunded=%d",
			settled.Status, settled.DispatchState, expected, settled.GeneratedCount, settled.RefundedStones)
	}
	return settled
}
