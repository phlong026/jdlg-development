package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"

	"hash/crc64"

	"service/model"
)

// internalAssetsFake is an in-memory InternalAssetStore with the real
// ownership rules.
type internalAssetsFake struct {
	mu      sync.Mutex
	objects map[string][]byte
	fail    bool // GetOwned fails
	putFail bool // Put fails
	reads   int
}

func newInternalAssetsFake() *internalAssetsFake {
	return &internalAssetsFake{objects: map[string][]byte{}}
}

func (s *internalAssetsFake) Put(_ context.Context, userID, conversationID int64, mime string, data []byte) (model.AgentInternalObject, error) {
	if s.putFail {
		return model.AgentInternalObject{}, ErrUnavailable
	}
	digest := sha256.Sum256(data)
	object := model.AgentInternalObject{ObjectKey: model.AgentInternalObjectKey(userID, conversationID, hex.EncodeToString(digest[:]), mime),
		Size: int64(len(data)), MIMEType: mime, SHA256: hex.EncodeToString(digest[:])}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[object.ObjectKey] = append([]byte(nil), data...)
	return object, nil
}

func (s *internalAssetsFake) GetOwned(_ context.Context, userID, conversationID int64, object model.AgentInternalObject) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		return nil, ErrUnavailable
	}
	if model.ValidateAgentInternalObject(object, userID, conversationID) != nil {
		return nil, model.ErrAgentInternalObjectInvalid
	}
	data, ok := s.objects[object.ObjectKey]
	if !ok {
		return nil, model.ErrAgentInternalObjectNotFound
	}
	s.reads++
	// Like the real store: only bytes that match the reference are served.
	digest := sha256.Sum256(data)
	if int64(len(data)) != object.Size || hex.EncodeToString(digest[:]) != object.SHA256 {
		return nil, model.ErrAgentInternalObjectInvalid
	}
	return append([]byte(nil), data...), nil
}

func TestAgentCOSInternalAssetsArePrivateAndOwned(t *testing.T) {
	objects := map[string][]byte{}
	var lastACL, lastType string
	base, _ := newAgentCOSFixture(t, "tenant", func(request *http.Request) (*http.Response, error) {
		key := strings.TrimPrefix(request.URL.Path, "/")
		switch request.Method {
		case http.MethodPut:
			data, _ := io.ReadAll(request.Body)
			objects[key] = data
			lastACL, lastType = request.Header.Get("x-cos-acl"), request.Header.Get("Content-Type")
			response := agentCOSResponse(request, http.StatusOK, io.NopCloser(strings.NewReader("")))
			response.Header.Set("x-cos-hash-crc64ecma", strconv.FormatUint(crc64.Checksum(data, crc64.MakeTable(crc64.ECMA)), 10))
			return response, nil
		case http.MethodGet:
			data, ok := objects[key]
			if !ok {
				return agentCOSResponse(request, http.StatusNotFound, io.NopCloser(strings.NewReader("<Error/>"))), nil
			}
			return agentCOSResponse(request, http.StatusOK, io.NopCloser(bytes.NewReader(data))), nil
		}
		return nil, errors.New("unexpected method")
	})
	store := &COSInternalAssetStorage{base: base}
	ctx := context.Background()
	png := []byte("internal-page-png-bytes")
	digest := sha256.Sum256(png)
	object, err := store.Put(ctx, 41, 50, "image/png", png)
	if err != nil || object.ObjectKey != "tenant/agent/internal/41/50/"+hex.EncodeToString(digest[:])+".png" || object.Size != int64(len(png)) || lastACL != "private" || lastType != "image/png" {
		t.Fatalf("put: object=%+v acl=%q type=%q err=%v", object, lastACL, lastType, err)
	}
	if data, err := store.GetOwned(ctx, 41, 50, object); err != nil || !bytes.Equal(data, png) {
		t.Fatalf("owned object did not read back: %q err=%v", data, err)
	}
	if _, err := store.GetOwned(ctx, 42, 50, object); err == nil {
		t.Fatal("another user read the internal object")
	}
	if _, err := store.GetOwned(ctx, 41, 51, object); err == nil {
		t.Fatal("another conversation read the internal object")
	}
	tampered := object
	tampered.SHA256 = strings.Repeat("0", 64)
	if _, err := store.GetOwned(ctx, 41, 50, tampered); err == nil {
		t.Fatal("a reference whose digest does not match its key was accepted")
	}
	objects[object.ObjectKey] = []byte("replaced-after-upload")
	if _, err := store.GetOwned(ctx, 41, 50, object); err == nil {
		t.Fatal("stored bytes that differ from their reference were served")
	}
	for name, mime := range map[string]string{"text": "text/plain", "webp": "image/webp"} {
		if _, err := store.Put(ctx, 41, 50, mime, png); err == nil {
			t.Fatalf("%s file accepted into the image store", name)
		}
	}
	if _, err := store.Put(ctx, 41, 50, "image/png", nil); err == nil {
		t.Fatal("empty file accepted")
	}
	if _, err := (&COSInternalAssetStorage{}).Put(ctx, 41, 50, "image/png", png); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unconfigured store must be unavailable: %v", err)
	}
}

// pageTool stores one small image per call and hands its reference to the model.
type pageTool struct {
	processorTestTool
	images   int                         // images returned per call
	foreign  bool                        // return a reference to another conversation
	unstored bool                        // return a well-formed reference that was never stored
	returned []model.AgentInternalObject // references returned by the last call
}

func newPageTool(images int) *pageTool {
	return &pageTool{images: images, processorTestTool: processorTestTool{testToolSteps: testToolSteps{defs: []ToolDefinition{feedbackPlanDefinition}}}}
}

func (l *pageTool) Advance(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
	run := in.Claim.Run
	conversation := run.ConversationID
	if l.foreign {
		conversation++
	}
	l.returned = nil
	for i := 0; i < l.images; i++ {
		ref, err := in.Assets.Put(ctx, run.UserID, conversation, "image/png", []byte("page-image-"+string(rune('A'+i))))
		if err != nil {
			return ToolOutcome{}, err
		}
		l.returned = append(l.returned, ref)
	}
	if l.unstored {
		l.returned = append(l.returned, model.AgentInternalObject{ObjectKey: model.AgentInternalObjectKey(run.UserID, run.ConversationID, strings.Repeat("c", 64), "image/png"),
			Size: 7, MIMEType: "image/png", SHA256: strings.Repeat("c", 64)})
	}
	raw, _ := json.Marshal(map[string]int{"pages": len(l.returned)})
	return ToolOutcome{Status: "completed", Output: raw, Images: append([]model.AgentInternalObject(nil), l.returned...)}, nil
}

// pageResponder answers the first request with the tool call and records later requests.
func pageResponder(f *processorTestFixture) *[]ResponsesRequest {
	requests := []ResponsesRequest{}
	f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		if n > 1 {
			requests = append(requests, req)
		}
		if n == 1 {
			return alwaysCallPlan(1), nil
		}
		return processorTestResult(n, "已看完页面"), nil
	}
	return &requests
}

func TestAgentRunProcessorFeedsToolImagesToTheModelAsReferences(t *testing.T) {
	t.Run("expanded_from_storage_at_request_time", func(t *testing.T) {
		tool := newPageTool(2)
		f := newProcessorTestFixture(t, llmJSONTestRegistry(t, tool))
		store := newInternalAssetsFake()
		f.p.Assets = store
		requests := pageResponder(f)
		f.run(t)
		record, _, _ := f.repo.snapshot()
		if record.Run.Status != model.AgentRunStatusCompleted || len(*requests) != 1 || (*requests)[0].InternalImages != 2 {
			t.Fatalf("tool images did not reach the model: status=%s code=%s requests=%d internal=%d", record.Run.Status, record.Run.ErrorCode, len(*requests), (*requests)[0].InternalImages)
		}
		raw, _ := json.Marshal((*requests)[0].InputItems)
		output := bytes.Index(raw, []byte(`"type":"function_call_output"`))
		firstImage := bytes.Index(raw, []byte(`"image_url":"data:image/png;base64,`+base64.StdEncoding.EncodeToString([]byte("page-image-A"))))
		if output < 0 || firstImage < output || !bytes.Contains(raw, []byte(base64.StdEncoding.EncodeToString([]byte("page-image-B")))) {
			t.Fatalf("images must follow the tool's own output: %s", raw)
		}
		// The encrypted context keeps references only, never image bytes.
		sealed, _ := json.Marshal(f.lastSealedState(t).Replay)
		if !bytes.Contains(sealed, []byte(`"image_ref"`)) || bytes.Contains(sealed, []byte(base64.StdEncoding.EncodeToString([]byte("page-image-A")))) {
			t.Fatalf("image bytes leaked into the encrypted context: %s", sealed)
		}
	})
	t.Run("foreign_reference_is_refused", func(t *testing.T) {
		tool := newPageTool(1)
		tool.foreign = true
		f := newProcessorTestFixture(t, llmJSONTestRegistry(t, tool))
		f.p.Assets = newInternalAssetsFake()
		pageResponder(f)
		f.run(t)
		record, _, _ := f.repo.snapshot()
		if record.Run.Status != model.AgentRunStatusRetryWaiting || record.Run.ErrorCode != "tool_result_invalid" {
			t.Fatalf("a tool handed the model another conversation's object: status=%s code=%s", record.Run.Status, record.Run.ErrorCode)
		}
	})
	t.Run("missing_object_is_omitted_not_fatal", func(t *testing.T) {
		tool := newPageTool(1)
		tool.unstored = true
		f := newProcessorTestFixture(t, llmJSONTestRegistry(t, tool))
		f.p.Assets = newInternalAssetsFake()
		requests := pageResponder(f)
		f.run(t)
		raw, _ := json.Marshal((*requests)[0].InputItems)
		if record, _, _ := f.repo.snapshot(); record.Run.Status != model.AgentRunStatusCompleted || (*requests)[0].InternalImages != 1 || !bytes.Contains(raw, []byte("读取失败")) {
			t.Fatalf("a vanished object must be named and skipped: status=%s internal=%d input=%s", record.Run.Status, (*requests)[0].InternalImages, raw)
		}
	})
	t.Run("storage_outage_waits_instead_of_failing", func(t *testing.T) {
		tool := newPageTool(1)
		f := newProcessorTestFixture(t, llmJSONTestRegistry(t, tool))
		store := newInternalAssetsFake()
		store.fail = true
		f.p.Assets = store
		pageResponder(f)
		f.run(t)
		if record, _, _ := f.repo.snapshot(); record.Run.Status != model.AgentRunStatusRetryWaiting || record.Run.ErrorCode != "internal_assets_unavailable" {
			t.Fatalf("a storage outage must wait: status=%s code=%s", record.Run.Status, record.Run.ErrorCode)
		}
		store.fail = false
		f.run(t)
		if record, _, _ := f.repo.snapshot(); record.Run.Status != model.AgentRunStatusCompleted {
			t.Fatalf("run did not resume with storage back: status=%s code=%s", record.Run.Status, record.Run.ErrorCode)
		}
	})
	t.Run("request_keeps_at_most_twenty_images", func(t *testing.T) {
		tool := newPageTool(12)
		f := newProcessorTestFixture(t, llmJSONTestRegistry(t, tool))
		f.p.Assets = newInternalAssetsFake()
		requests := pageResponder(f)
		f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
			if n > 1 {
				*requests = append(*requests, req)
			}
			if n <= 2 {
				return processorTestCallResult(n, "analyze_plan", `{"page":1}`), nil
			}
			return processorTestResult(n, "已看完"), nil
		}
		f.run(t)
		record, _, _ := f.repo.snapshot()
		if record.Run.Status != model.AgentRunStatusCompleted || len(*requests) != 2 {
			t.Fatalf("run stopped early: status=%s code=%s msg=%s requests=%d", record.Run.Status, record.Run.ErrorCode, record.Run.ErrorMessage, len(*requests))
		}
		raw, _ := json.Marshal((*requests)[1].InputItems)
		if (*requests)[0].InternalImages != 12 || (*requests)[1].InternalImages != ResponsesMaxInternalImages || !bytes.Contains(raw, []byte("已省略")) {
			t.Fatalf("images beyond the per-request budget must be omitted and named: first=%d second=%d", (*requests)[0].InternalImages, (*requests)[1].InternalImages)
		}
	})
}

func TestAgentRunProcessorKeepsToolOutputThatMerelyMentionsImageRefs(t *testing.T) {
	output := json.RawMessage(`{"note":"image_ref is only mentioned in this text"}`)
	tool := &processorTestTool{testToolSteps: testToolSteps{defs: []ToolDefinition{feedbackPlanDefinition}},
		advance: func(context.Context, ToolInvocation) (ToolOutcome, error) {
			return ToolOutcome{Status: "completed", Output: output}, nil
		}}
	f := newProcessorTestFixture(t, llmJSONTestRegistry(t, tool))
	requests := pageResponder(f)
	f.run(t)
	if record, _, _ := f.repo.snapshot(); record.Run.Status != model.AgentRunStatusCompleted || len(*requests) != 1 || (*requests)[0].InternalImages != 0 {
		t.Fatalf("run: status=%s code=%s requests=%d", record.Run.Status, record.Run.ErrorCode, len(*requests))
	}
	var got string
	for _, raw := range (*requests)[0].InputItems {
		if bytes.Contains(raw, []byte(`"function_call_output"`)) {
			var item struct {
				Output string `json:"output"`
			}
			if err := json.Unmarshal(raw, &item); err != nil {
				t.Fatal(err)
			}
			got = item.Output
		}
	}
	want, _ := BuildResponsesToolOutput("call_1", output)
	var expect struct {
		Output string `json:"output"`
	}
	_ = json.Unmarshal(want, &expect)
	if got == "" || got != expect.Output {
		t.Fatalf("tool output changed on its way to the model:\n got %s\nwant %s", got, expect.Output)
	}
}

func TestAgentRunProcessorReadsEachToolImageOncePerClaim(t *testing.T) {
	tool := newPageTool(2)
	f := newProcessorTestFixture(t, llmJSONTestRegistry(t, tool))
	store := newInternalAssetsFake()
	f.p.Assets = store
	requests := pageResponder(f)
	f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		if n > 1 {
			*requests = append(*requests, req)
		}
		// Two calls return the same two files, then the model answers.
		if n <= 2 {
			return alwaysCallPlan(n), nil
		}
		return processorTestResult(n, "已看完"), nil
	}
	f.run(t)
	if record, _, _ := f.repo.snapshot(); record.Run.Status != model.AgentRunStatusCompleted || len(*requests) != 2 ||
		(*requests)[0].InternalImages != 2 || (*requests)[1].InternalImages != 4 || store.reads != 2 {
		t.Fatalf("a claim must read each file once: status=%s code=%s requests=%d internal=%d/%d reads=%d",
			record.Run.Status, record.Run.ErrorCode, len(*requests), (*requests)[0].InternalImages, (*requests)[1].InternalImages, store.reads)
	}
}

func TestAgentInternalImageBudgetSharesTheRawRequestBudget(t *testing.T) {
	for _, tc := range []struct{ rest, want int }{
		{0, ResponsesMaxInternalBytes},
		{20 << 20, 20<<20 - internalImageReserve},
		{40 << 20, 0},
	} {
		if got := internalImageBytesLeft(tc.rest); got != tc.want {
			t.Fatalf("rest=%d: left=%d want %d", tc.rest, got, tc.want)
		}
	}
}

func TestAgentResponsesParamsSeparateInternalImageBudget(t *testing.T) {
	uploaded := make([]AttachmentInput, ResponsesMaxAttachments)
	for i := range uploaded {
		uploaded[i] = responsesTestAttachment("参考图.png", "image", "image/png", thumbnailTestImage(t, 8, 8, "png"))
	}
	five, err := BuildResponsesThumbnailMessage(uploaded)
	if err != nil {
		t.Fatal(err)
	}
	internal, err := BuildResponsesThumbnailMessage(uploaded[:3])
	if err != nil {
		t.Fatal(err)
	}
	base := responsesTestRequest(t)
	base.InputItems = []json.RawMessage{five}
	if _, _, err := buildResponsesParams(base); err != nil {
		t.Fatalf("five uploaded images rejected: %v", err)
	}
	withInternal := base
	withInternal.InputItems = []json.RawMessage{five, internal}
	if _, _, err := buildResponsesParams(withInternal); err == nil {
		t.Fatal("undeclared internal images were accepted")
	}
	withInternal.InternalImages = 3
	if _, _, err := buildResponsesParams(withInternal); err != nil {
		t.Fatalf("declared internal images rejected: %v", err)
	}
	withInternal.InternalImages = ResponsesMaxInternalImages + 1
	_, _, err = buildResponsesParams(withInternal)
	responsesAssertError(t, err, "invalid_input")
}
