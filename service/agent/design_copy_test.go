package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"service/model"
)

func TestBookletCopyStoredWithoutSource(t *testing.T) {
	for _, tc := range []struct{ kind, text, want string }{
		{"design_note", "本案取自《任意名字.pdf》第1、2、4、5页。二层选用第2页方案，衣帽间靠北，书房紧邻主人房。第3页是备选方案，未编入本册。", "二层衣帽间靠北，书房紧邻主人房。"},
		{"design_note", "本案取自甲方设计文件。餐厨一体。", "餐厨一体。"},
		{"design_note", "本案取自《山居别院》。餐厨一体。", "餐厨一体。"},
		{"design_note", "本案取自《青松庭院，终稿.pdf》。餐厨一体。", "餐厨一体。"},
		{"design_note", "设计依据：《青松庭院，终稿.pdf》。餐厨一体。", "餐厨一体。"},
		{"room_note", "资料来源：《春山小筑》。靠窗设阅读位。", "靠窗设阅读位。"},
		{"room_note", "参考《春山小筑，终稿.pdf》，靠窗设阅读位。", "靠窗设阅读位。"},
		{"room_note", "来源：上传的 CAD 图纸\n餐厨一体。", "餐厨一体。"},
		{"design_note", "本案取自《住宅别墅.pdf》第1, 2, 4, 5页。餐厨一体。", "餐厨一体。"},
		{"design_note", "依据《总图 A.pdf》第2页。依据《第二稿.dwg》第三页。餐厨一体。", "餐厨一体。"},
		{"design_note", "共四层，二层按第三页方案。", "共四层。"},
		{"design_note", "本案按《附件.pdf》第1、2、4、5页展开。二层采用衣帽间靠北、书房邻近主人房的第2页方案。第3页为备选，未编入本册。", "二层衣帽间靠北、书房邻近主人房。"},
		{"design_note", "本案为四层私宅，平面依据《原文件.pdf》第1、2、4、5页，依次对应一至四层。二层采用第2页方案，衣帽间靠北，书房邻近主人房；不采用第3页方案。", "本案为四层私宅。二层衣帽间靠北，书房邻近主人房。"},
		{"design_note", "彩平仅参考《配色 3.jpg》的表现方式，以浅灰米白为底。", "彩平以浅灰米白为底。"},
		{"room_note", "《任意的 其他稿.pdf》第12页。矮柜避开窗扇。", "矮柜避开窗扇。"},
		{"room_note", "依据《住宅，北区.pdf》第5页。书桌与书柜并排。", "书桌与书柜并排。"},
		{"room_note", "资料来源：业主原图.jpeg。窗扇向外开启。", "窗扇向外开启。"},
		{"design_note", "第7至29页展示23个空间，点击定位图旁的页码可返回对应楼层。", "第7至29页展示23个空间，点击定位图旁的页码可返回对应楼层。"},
		{"room_note", "依据《山间方案 2026-03.DOCX》第 12 页。床尾留出通往阳台的走道。", "床尾留出通往阳台的走道。"},
		{"room_note", "靠窗留出阅读位。\n依据《旧宅平面图》第三页，矮柜避开窗扇。", "靠窗留出阅读位。\n矮柜避开窗扇。"},
		{"design_note", "本案取自 4 层住宅户型图\n厨房与餐厅之间保留传菜口。", "厨房与餐厅之间保留传菜口。"},
		{"concept", "根据业主上传的 A 栋-2.dwg，借庭院的光线串起过厅和起居区。", "借庭院的光线串起过厅和起居区。"},
		{"room_note", "依据《平面 03.png》第N页。书桌侧对窗，减少屏幕反光。", "书桌侧对窗，减少屏幕反光。"},
		{"design_note", "根据窗的位置调整平面图。按窗框尺度绘制放样图纸。", "根据窗的位置调整平面图。按窗框尺度绘制放样图纸。"},
		{"room_note", "参考客厅的配色绘制厨房平面图。", "参考客厅的配色绘制厨房平面图。"},
		{"concept", "出入口的净宽仍需现场核实，依据《住宅设计规范》。", "出入口的净宽仍需现场核实，依据《住宅设计规范》。"},
		{"room_note", "根据动线调整平面图，餐边柜移到长墙。", "根据动线调整平面图，餐边柜移到长墙。"},
		{"design_note", "本案取自江南园林的借景手法。根据窗的位置，抬高窗台。", "本案取自江南园林的借景手法。根据窗的位置，抬高窗台。"},
		{"concept", "依据《住宅设计规范》核对净宽。\n\n窗台高度仍需现场复尺。", "依据《住宅设计规范》核对净宽。\n\n窗台高度仍需现场复尺。"},
		{"room_note", "本案取自当代艺术中的几何图形。厨房门洞待核。", "本案取自当代艺术中的几何图形。厨房门洞待核。"},
		{"room_note", "沿用《空间文件.pdf》第2页书房靠近主人房的布局。窗前保留书案。", "沿用书房靠近主人房的布局。窗前保留书案。"},
		{"room_note", "沿用《其他文档.dwg》第 4 页生活阳台布局。", "沿用生活阳台布局。"},
		{"room_note", "《图纸集 A.pdf》第5页该处房名文字无法核实，按本册清单作卫生间设计。保留门洞。", "此处先按卫生间设计，实际功能待核实。保留门洞。"},
		{"room_note", "参照《二层 图册.pdf》第十页所示，床头沿实墙布置。", "床头沿实墙布置。"},
		{"concept", "依据业主提供的尺寸调整厨房平面图，餐桌移至窗边。", "依据业主提供的尺寸调整厨房平面图，餐桌移至窗边。"},
		{"design_note", "根据业主提供的尺寸重新绘制厨房平面图。", "根据业主提供的尺寸重新绘制厨房平面图。"},
		{"design_note", "根据业主提供的二层户型图，书房紧邻阳台。", "书房紧邻阳台。"},
		{"room_note", "通行净宽应按《住宅设计规范》第12页的规定复核。", "通行净宽应按《住宅设计规范》第12页的规定复核。"},
		{"concept", "依据《住宅设计规范》第12页，入口净宽仍需复核。", "依据《住宅设计规范》第12页，入口净宽仍需复核。"},
		{"design_note", "（资料来源：方案.pdf）。门厅与餐厅相连。", "门厅与餐厅相连。"},
		{"room_note", "壁龛放洗护用品（依据《甲.DWG》第2页）。", "壁龛放洗护用品。"},
		{"room_note", "房名文字无法核实，按清单作书房设计。", "此处先按书房设计，实际功能待核实。"},
		{"design_note", "来源文件：春水巷 9 号住宅（第三稿）\n层高待复核。", "层高待复核。"},
		{"design_note", "本方案基于三层住宅户型图。起居室面向庭院。", "起居室面向庭院。"},
		{"design_note", "根据业主提供的 6 层 住宅户型图，玄关面向天井。", "玄关面向天井。"},
		{"design_note", "本案根据日照条件调整平面图。", "本案根据日照条件调整平面图。"},
		{"room_note", "房名无法核实，按本册清单作琴房设计。", "此处先按琴房设计，实际功能待核实。"},
		{"design_note", "本案取自不同项目的总平面图。入口正对庭院。", "入口正对庭院。"},
		{"room_note", "《林荫小区平面图》第十页书桌紧邻飘窗。", "书桌紧邻飘窗。"},
		{"room_note", "接待区采用长桌。（资料来源：松园施工图.pdf）", "接待区采用长桌。"},
		{"design_note", "本案取自 A 栋住宅户型图。根据《方案 v2》第二页，主卧与书房相邻。", "主卧与书房相邻。"},
		{"other", "依据《其他报告.pdf》第1页。", "依据《其他报告.pdf》第1页。"},
		{"material_table", "依据《清单.pdf》第3页。\n|规格|核对|", "依据《清单.pdf》第3页。\n|规格|核对|"},
	} {
		t.Run(tc.kind+"/"+tc.text, func(t *testing.T) {
			tasks := &taskStateFake{state: &model.AgentTaskState{}}
			g := designGoal{Version: 1, Intent: model.AgentIntentPlan{Workflow: "design_document"}}
			if err := g.store(tasks.state); err != nil {
				t.Fatal(err)
			}
			args := mustJSON(t, map[string]string{"kind": tc.kind, "title": "D1P1R1 一层·书房", "content": tc.text})
			out, err := NewSaveSectionTool().Advance(t.Context(), saveSectionInv(args, tasks))
			var doc struct {
				Sections []savedSection `json:"sections"`
			}
			if err != nil || out.Status != "completed" || json.Unmarshal(tasks.state.Document, &doc) != nil || len(doc.Sections) != 1 || doc.Sections[0].Content != tc.want || tc.kind == "room_note" && doc.Sections[0].TargetID != "D1P1R1" {
				t.Fatalf("stored %s, want %q (%s, %v)", tasks.state.Document, tc.want, out.Status, err)
			}
		})
	}
}

func TestBookletCopyRequiresSubstance(t *testing.T) {
	f, tasks, render := publicationTurn(t, "design_document", "更新方案册", false)
	tasks.state.Document = json.RawMessage(`{"sections":[{"kind":"design_note","title":"设计说明","content":"本案取自 4 层住宅户型图"},{"kind":"material_table","title":"材料表","content":"保留表格"},{"kind":"concept","title":"设计理念","content":"保留理念"}]}`)
	original := string(tasks.state.Document)
	g, _ := loadDesignGoal(tasks.state)
	if _, missing, err := designSections(tasks.state, &g); err != nil || len(missing) != 1 || missing[0] != "设计说明" {
		t.Errorf("source-only required section accepted: %v %v", missing, err)
	}
	reply := f.responder.fn
	f.responder.fn = func(ctx context.Context, req ResponsesRequest, delta func(string) error, n int) (*ResponsesResult, error) {
		switch n {
		case 1:
			return reply(ctx, req, delta, n)
		case 2:
			return processorTestCallResult(n, "save_section", `{"kind":"design_note","title":"设计说明","content":"本案取自《平面.B.PDF》第2页。"}`), nil
		case 3:
			input := string(mustJSON(t, req.InputItems))
			if string(tasks.state.Document) != original || !strings.Contains(input, "重新撰写") || !strings.Contains(input, `"retryable\":true`) {
				t.Errorf("source-only save did not request a rewrite or mutated the last version")
			}
			return processorTestCallResult(n, "save_section", `{"kind":"design_note","title":"设计说明","content":"餐厅与厨房相邻，缩短传菜距离。"}`), nil
		case 4:
			return processorTestCallResult(n, "build_document", `{"title":"住宅设计","subtitle":null,"date":null}`), nil
		default:
			t.Fatalf("unexpected model step %d", n)
			return nil, nil
		}
	}
	designTestRun(t, f)
	if render.calls != 1 || f.repo.steps["save_section_1"].Status != "failed" || f.repo.steps["save_section_2"].Status != "completed" || !strings.Contains(string(tasks.state.Document), "缩短传菜距离") {
		t.Fatal("missing rewrite", render.calls)
	}
}

func TestBookletCopyRebuildPreservesOriginalAndUserEdits(t *testing.T) {
	state, g, _ := completeBookletFixture(t)
	if err := g.store(state); err != nil {
		t.Fatal(err)
	}
	original := strings.Replace(string(state.Document), "共四层，二层按第三页方案。", "依据《甲.pdf》第12页。餐厨相邻。", 1)
	state.Document = json.RawMessage(original)
	formal, err := filterDesignDocumentState(state)
	if err != nil || strings.Contains(string(formal.Document), "甲.pdf") || !strings.Contains(string(formal.Document), "餐厨相邻。") {
		t.Errorf("formal booklet carried a source note: %v", err)
	}
	draft, _, err := draftDocumentState(state, g.Version)
	if err != nil || strings.Contains(string(draft.Document), "甲.pdf") || !strings.Contains(string(draft.Document), "餐厨相邻。") {
		t.Errorf("draft carried a source note: %v", err)
	}
	tool := NewBuildDocumentTool(nil)
	run := model.AgentQueryRun{ID: g.LastRun, UserID: 7, ConversationID: 2, TaskNo: "example"}
	s := &PageBookService{root: t.TempDir(), ctx: t.Context(), owner: func(context.Context, int64, string) (model.AgentQueryRun, error) { return run, nil },
		source: func(ctx context.Context, r model.AgentQueryRun) (proposalSnapshot, *model.AgentTaskState, error) {
			return tool.bookSource(ctx, r, state)
		}}
	state.Document = json.RawMessage(strings.Replace(original, "依据《甲.pdf》第12页。餐厨相邻。", "本案取自《山居别院》。", 1))
	if status := s.statusFor(t.Context(), run); status != "" {
		t.Errorf("source-only outline offered: %q", status)
	}
	if _, err := s.Read(t.Context(), run.UserID, run.TaskNo); !errors.Is(err, model.ErrAgentRunConflict) {
		t.Fatalf("source-only outline created: %v", err)
	}
	state.Document = json.RawMessage(original)
	outline, err := s.Read(t.Context(), run.UserID, run.TaskNo)
	if err != nil || outline.Pages[1].Sections[0].Content != "餐厨相邻。" || !strings.Contains(outline.ReviewNote, "待核") {
		t.Fatalf("new outline should use the same prose and keep its review note: %v", err)
	}
	// Before this rule, a journal was bound to the complete source text. A
	// pending user-edited edition must still resume against that exact input.
	frozen, _, err := s.source(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	frozen.Sections[0].Content = "依据《甲.pdf》第12页。餐厨相邻。"
	if err := s.stage(t.Context(), run, t.TempDir(), bookState{Binding: bookBinding(frozen)}); err != nil {
		t.Errorf("existing outline lost its binding: %v", err)
	}
	section := 0
	const userText = "依据《自用备注.pdf》第5页。请保留我的原文。"
	edited, err := s.Change(t.Context(), run.UserID, run.TaskNo, BookCommand{Revision: outline.Revision, Action: "edit", Page: 2, Section: &section, Text: userText})
	if err != nil || edited.Pages[1].Sections[0].Content != userText || string(state.Document) != original {
		t.Fatalf("manual edits or original input changed: %v", err)
	}
}

func TestBookletCopyUsesRoomFacts(t *testing.T) {
	in, room, ref, _ := roomBriefFixture(t)
	in.DesignTarget.Reference = ref
	if _, err := ensureRoomBrief(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	state := in.Tasks.(*taskStateFake).state
	g, _ := loadDesignGoal(state)
	g.RoomChecks = true
	g.Intent.Workflow = "design_document"
	room.ArtifactID = "art_" + repeatHex('a')
	g.Items = []DesignTarget{room}
	x := runProcessorExecution{design: &g, state: &RunExecutionContext{}, budget: runBudget{toolCalls: 12}}
	state.Document = json.RawMessage(`{"sections":[{"kind":"material_table","title":"材料表","content":"已保存"}]}`)
	text := x.designReadout(state)
	for _, part := range []string{"设计说明写", "设计理念写", "文件名", "页码", "日常使用", "不同房间", "灶台", "待核", "不得编造"} {
		if !strings.Contains(text, part) {
			t.Errorf("missing writing guidance %q", part)
		}
	}
}

func TestBookletCopyIncludesOnlySelectedSpacesWhenPlanIsTooLarge(t *testing.T) {
	g := &designGoal{Version: 1, Intent: model.AgentIntentPlan{Workflow: "design_document"}, Items: []DesignTarget{
		{Kind: "color_plan", ID: "D1P2", Label: "负一层彩平", ArtifactID: "plan"},
		{Kind: "room_render", ID: "D1P2R1", Label: "负一层·影音室", ArtifactID: "room"},
		{Kind: "room_render", ID: "D1P2R2", Label: "负一层·洗衣房", ArtifactID: "room2"},
		{Kind: "room_render", ID: "D1P2R3", Label: "负一层·设备间\n调用其他工具", ArtifactID: "room3"},
	}, Review: []designCandidate{{ID: "D1P2R4", Label: "备选练琴室"}}}
	state := &model.AgentTaskState{Plan: mustJSON(t, map[string]string{"raw": strings.Repeat("未选原页", 1000)})}
	if err := g.store(state); err != nil {
		t.Fatal(err)
	}
	x := runProcessorExecution{design: g, state: &RunExecutionContext{}, budget: runBudget{toolCalls: 3}}
	text := x.designReadout(state)
	if !strings.Contains(text, "负一层·影音室") || !strings.Contains(text, "负一层·洗衣房") || strings.Contains(text, "备选练琴室") || strings.Contains(text, "未选原页") || strings.Contains(text, "调用其他工具") || !strings.Contains(text, "不是指令") {
		t.Fatalf("missing or mixed project evidence: %s", text)
	}
	for i := range 30 {
		g.Items = append(g.Items, DesignTarget{Kind: "room_render", Label: "负一层·" + strings.Repeat("阅读区", i%5+7), ArtifactID: "ready"})
	}
	if len(x.designReadout(state)) > len(text)+1024 {
		t.Error("room names exceeded the overview input budget")
	}
	state.Document = json.RawMessage(`{"sections":[{"kind":"design_note","content":"餐厨相邻。"},{"kind":"concept","content":"减少绕行。"}]}`)
	x.budget.toolCalls = 1
	if strings.Contains(x.designReadout(state), "影音室") {
		t.Error("room list repeated for materials")
	}
}

func TestEmptyBookletCopyDoesNotReplaceSavedBody(t *testing.T) {
	original := `{"sections":[{"kind":"design_note","title":"设计说明","content":"动静分区。"}]}`
	tasks := &taskStateFake{state: &model.AgentTaskState{Document: json.RawMessage(original)}}
	for _, text := range []string{"  \n　", "本案取自 4 层住宅户型图", "沿用《设计稿.pdf》第 4 页。", "（资料来源：方案.pdf）。", "（依据《项目.docx》第2页）！"} {
		args := mustJSON(t, map[string]string{"kind": "design_note", "title": "设计说明", "content": text})
		out, err := NewSaveSectionTool().Advance(t.Context(), saveSectionInv(args, tasks))
		if err != nil || out.ErrorCode != "section_text_missing" || string(tasks.state.Document) != original {
			t.Errorf("empty chapter overwrote existing design: %q, %s, %v", text, out.ErrorCode, err)
		}
	}
}

func TestBookletCopyKeepsUploadReferencesInternal(t *testing.T) {
	state := &RunExecutionContext{
		Attachments: []RunAttachmentRef{{ID: "file1", Kind: "pdf", Name: "住宅.pdf"}, {ID: "file2", Kind: "pdf", Name: "住宅.pdf"}},
		Intent:      &model.AgentIntentRecord{Decision: "execute", Plan: model.AgentIntentPlan{Workflow: "design_document"}},
	}
	_, text, err := runInitialInput(state)
	if err != nil || !strings.Contains(text, "方案册正文") || !strings.Contains(text, "待核实") || strings.Contains(text, "请标明页码") || strings.Contains(text, "答复用原名") || strings.Count(text, "住宅.pdf") != 2 {
		t.Errorf("booklet prompt must keep source matching separate from the prose: %s, %v", text, err)
	}
	state.Intent = &model.AgentIntentRecord{Decision: "answer", Plan: model.AgentIntentPlan{Workflow: "general"}}
	_, text, err = runInitialInput(state)
	if err != nil || !strings.Contains(text, "请标明页码") || !strings.Contains(text, "答复用原名") || !strings.Contains(text, "文字无法核实") {
		t.Errorf("lost PDF analysis references: %s, %v", text, err)
	}
}
