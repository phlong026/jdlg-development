package agent

import (
	"bytes"
	"context"
	"hash/crc64"
	"image"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"service/model"
)

func TestDesignPlanPrivateDerivativeSignsOnlyAvailableOwnedSource(t *testing.T) {
	svc, record, g, _ := designQueryFixture(t)
	item := g.Items[1]
	if g.needsPlanPreview(item) {
		t.Fatal("completed color plan should be reused")
	}
	g.Items = g.Items[1:]
	if !g.needsPlanPreview(item) {
		t.Fatal("missing source plan fallback")
	}
	page := thumbnailTestImage(t, 768, 384, "png")
	objects := map[string][]byte{}
	base, _ := newAgentCOSFixture(t, "tenant", func(r *http.Request) (*http.Response, error) {
		key := r.URL.Path
		if r.Method == http.MethodGet {
			return agentCOSResponse(r, 200, io.NopCloser(bytes.NewReader(objects[key]))), nil
		}
		if r.Method != http.MethodPut || r.Header.Get("x-cos-acl") != "private" {
			t.Fatal("unsafe derivative ACL")
		}
		data, _ := io.ReadAll(r.Body)
		objects[key] = data
		resp := agentCOSResponse(r, 200, io.NopCloser(strings.NewReader("")))
		resp.Header.Set("x-cos-hash-crc64ecma", strconv.FormatUint(crc64.Checksum(data, crc64.MakeTable(crc64.ECMA)), 10))
		return resp, nil
	})
	ctx := context.Background()
	store := &COSInternalAssetStorage{base: base}
	ref, err := store.Put(ctx, 41, 50, "image/png", page)
	if err != nil {
		t.Fatal(err)
	}
	item.Reference = ref
	if err := store.savePlanPreview(ctx, 41, 51, item); err == nil || len(objects) != 1 {
		t.Fatal("cross-conversation page accepted")
	}
	// Exercise the same claim and completion path as an actual room draw.
	g.Items[0].ArtifactID = ""
	g.Items[0].RunID = 0
	g.BatchTargets = []string{item.ID}
	g.PageAssets = map[string]model.AgentInternalObject{item.pageKey(): ref}
	tasks := &taskStateFake{state: &model.AgentTaskState{}}
	if err := g.store(tasks.state); err != nil {
		t.Fatal(err)
	}
	var claim model.AgentRunClaim
	claim.Run = model.AgentRun{ID: 71, UserID: 41, ConversationID: 50}
	x := runProcessorExecution{state: &RunExecutionContext{DesignVersion: g.Version}, lease: &runProcessorLease{claim: claim}, p: &RunProcessor{Tasks: tasks}}
	in := ToolInvocation{Claim: claim, ExecutionID: "tool-test", Tasks: tasks, TaskClaim: x.taskClaim(), Assets: store,
		Call: ToolCall{Name: "generate_image", Arguments: []byte(`{"step_name":"D1P1R1","purpose":"room_render","generate_count":1}`)}}
	in.DesignTarget, err = x.claimDesignTarget(ctx, &in)
	if err != nil || !in.DesignTarget.previewPage {
		t.Fatalf("missing preview request: %v", err)
	}
	if err := x.settleDesign(ctx, in, ToolOutcome{Status: "completed", Output: []byte(`{"images":[{"artifact_id":"` + item.ArtifactID + `"}]}`)}); err != nil {
		t.Fatal(err)
	}
	g, err = loadDesignGoal(tasks.state)
	if err != nil || len(objects) != 2 || len(g.PlanPreviews) != 1 || g.Items[0].ArtifactID != item.ArtifactID {
		t.Fatalf("private derivative and room receipt: %v", err)
	}
	if g.needsPlanPreview(item) {
		t.Fatal("regenerated thumbnail for the same page")
	}
	svc.attachments = base
	p := queryDesignRun(t, svc, record, g).DesignProgress
	if p == nil || len(p.Plans) > 0 {
		t.Fatal("missing source authorization")
	}
	record.DesignSources = map[string]bool{item.Source: true}
	p = queryDesignRun(t, svc, record, g).DesignProgress
	u, err := url.Parse(p.Plans[item.pageKey()])
	if err != nil || u.Scheme != "https" || !strings.Contains(u.Path, "/agent/plan-previews/") || u.RawQuery == "" {
		t.Fatal("missing signed derivative")
	}
	data := objects[u.Path]
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != 512 || cfg.Height != 256 || bytes.Equal(page, data) {
		t.Fatal("incorrect plan thumbnail bounds")
	}
	if _, err := base.PreviewURL(ctx, ref.ObjectKey); err == nil {
		t.Fatal("internal namespace signed")
	}
	if len(objects) != 2 {
		t.Fatal("snapshot wrote assets")
	}
}
