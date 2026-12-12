package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"service/model"
)

type domainImageArtifacts struct {
	imageToolArtifactFake
	title string
}

func (a *domainImageArtifacts) EnsureFromChild(ctx context.Context, in model.AgentArtifactEnsureInput) ([]model.AgentArtifactRecord, error) {
	a.title = in.Title
	return a.imageToolArtifactFake.EnsureFromChild(ctx, in)
}

func domainImageInvocation(domain string) ToolInvocation {
	in := imageToolTestInvocation()
	in.FrozenExecution = true
	in.FrozenTarget = frozenTargetTestRecord(model.AgentIntentPlan{Domain: domain, ExpectedCount: int64Ptr(1), PreserveStructure: true})
	return in
}

func TestImageDomainSeparatesPostersFromDesignProgress(t *testing.T) {
	for _, domain := range []string{"general", "architecture", ""} {
		t.Run(domain, func(t *testing.T) {
			in := domainImageInvocation(domain)
			tasks := &taskStateFake{}
			in.Tasks = tasks
			if domain == "general" {
				// Even a model filling in irrelevant legacy fields must not turn a poster into a villa.
				in.Call.Arguments = []byte(strings.Replace(imageToolTestArgs, "根据设计需求生成效果图", "画一张读书会海报", 1))
			}
			draw, artifacts := &imageToolDrawFake{status: "success"}, &domainImageArtifacts{}
			out, err := NewImageToolRuntime(draw, artifacts).Advance(context.Background(), in)
			if err != nil || out.Status != "completed" || draw.newTasks != 1 {
				t.Fatalf("advance: %+v %v", out, err)
			}
			prompt := draw.last.Payload["prompt"].(string)
			if domain != "general" {
				if !strings.Contains(prompt, "别墅") || !strings.Contains(prompt, "开窗位置") || artifacts.title != "设计效果图" || len(tasks.claims) != 1 {
					t.Fatalf("legacy design changed: %q %q %d", prompt, artifacts.title, len(tasks.claims))
				}
				return
			}
			if !strings.Contains(prompt, "读书会海报") || !strings.Contains(prompt, "现代中式") || !strings.Contains(prompt, "16:9") ||
				strings.Contains(prompt, "别墅") || strings.Contains(prompt, "屋顶") || strings.Contains(prompt, "开窗") ||
				strings.Contains(prompt, "效果图") || strings.Contains(prompt, "原图") {
				t.Errorf("wrong poster prompt: %q", prompt)
			}
			if artifacts.title == "" || strings.Contains(artifacts.title, "效果图") || len(tasks.claims) != 0 {
				t.Errorf("poster joined design: title=%q updates=%d", artifacts.title, len(tasks.claims))
			}
		})
	}
}

func TestGeneralImageRevisionKeepsSelectedPoster(t *testing.T) {
	in := domainImageInvocation("general")
	in.SourceArtifactID = "art_" + strings.Repeat("a", 32)
	in.FrozenTarget.Plan.Action, in.FrozenTarget.Plan.SourceArtifactID = "revise", in.SourceArtifactID
	in.Call.Arguments = mustMarshalJSON(t, ImageToolArguments{
		DesignBrief:            ImageDesignBrief{BuildingType: "other", PreserveStructure: true},
		ReferenceAttachmentIDs: []string{}, SourceArtifactID: in.SourceArtifactID,
		GenerationMode: "image_to_image", AspectRatio: "4:5", GenerateCount: 1,
		UserInstructions: "标题换成白色", Purpose: "free", StepName: "读书会海报",
	})
	draw, artifacts := &imageToolDrawFake{status: "success"}, &domainImageArtifacts{}
	out, err := NewImageToolRuntime(draw, artifacts).Advance(context.Background(), in)
	if err != nil || out.Status != "completed" || draw.last.Agent.SourceArtifactID != in.SourceArtifactID || artifacts.title != "读书会海报" {
		t.Fatalf("poster revision lost its source or title: %+v %v %q", out, err, artifacts.title)
	}
	prompt := draw.last.Payload["prompt"].(string)
	if !strings.Contains(prompt, "标题换成白色") || !strings.Contains(prompt, "保留原图") || strings.Contains(prompt, "开窗") {
		t.Fatalf("unexpected poster revision prompt: %q", prompt)
	}
}

func TestGeneralImageRejectsDesignOnlyInputs(t *testing.T) {
	for _, purpose := range []string{"color_plan", "room_render", "free"} {
		t.Run(purpose, func(t *testing.T) {
			in := domainImageInvocation("general")
			var args ImageToolArguments
			if err := json.Unmarshal(in.Call.Arguments, &args); err != nil {
				t.Fatal(err)
			}
			args.Purpose = purpose
			if purpose == "free" {
				args.GenerationMode = "image_to_image"
				args.InternalReferences = []model.AgentInternalObject{imageToolInternalRef(7, 3, 1)}
				in.Assets = ownedAssetsFake{}
			}
			in.Call.Arguments = mustMarshalJSON(t, args)
			if args.matchesFrozenTarget(in.FrozenTarget, nil) {
				t.Error("accepted design inputs at the frozen-plan boundary")
			}
			draw := &imageToolDrawFake{}
			out, err := NewImageToolRuntime(draw, &imageToolArtifactFake{}).Advance(context.Background(), in)
			if err != nil || out.ErrorCode != "image_arguments_invalid" || draw.createCalls != 0 {
				t.Fatalf("unexpected draw: %+v %v calls=%d", out, err, draw.createCalls)
			}
		})
	}
}
