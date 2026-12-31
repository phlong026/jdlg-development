package agent

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"service/model"
)

// Extend the existing two-image review. The model reports what it sees;
// the server compares each identified instance to the frozen projection.
const structureReviewSchema = `{
 "type":"object","additionalProperties":false,
 "properties":{
  "spatial":` + spatialVisionSchema + `,
  "frame":{"type":"string"},
  "facing":{"type":"string","enum":["a","b","c","d","unknown"]},
  "partition":{"type":"string","enum":["preserved","broken","none","unknown"]},
  "observations":{"type":"array","items":{
   "type":"object","additionalProperties":false,
   "properties":{
    "no":{"type":"number"},
    "visibility":{"type":"string","enum":["visible","not_visible","unknown"]},
    "wall":{"type":"string","enum":["front","left","right","back","center","unknown"]},
    "side":{"type":"string","enum":["left","right","center","unknown"]},
    "evidence":{"type":"string"}
   },
   "required":["no","visibility","wall","side","evidence"]
  }}
 },
 "required":["spatial","frame","facing","partition","observations"]
}`

const structureReviewInstructions = `
以上常规检查填在 spatial 对象中。另对当前单张成图逐点观察，勿按平面图替成图作答。
frame 原样返回。依据固定参照物辨认成图实际面向原图的方向 facing，纸面上右下左为 a、b、c、d，不确定填 unknown。点和挡线均用原页像素，原点在左上，向右向下为正。没有挡线时 partition 填 none，有挡线时逐段核对，全部可确认保留填 preserved，明确被删除或移位填 broken，有看不清的填 unknown。不推断材质。
按 points 顺序每个编号填一项 observations，不合并同类设施，不把倒影、邻室或未入画部分当作可见。no 原样返回。visibility 直接看见填 visible，未入画或被遮挡填 not_visible，遮挡、身份或位置难辨填 unknown。后两种 wall、side 一律填 unknown。可见时 wall 填安装处相对实际镜头的墙位 front、left、right、back，独立中置填 center。side 指安装点在画面中线左侧 left、右侧 right 或中线 center。任一无法可靠判断填 unknown。每项 evidence 用 4 到 32 字中文写明画面依据。仅判断当前这一镜，其他镜头不能代替本镜证据。`

type structureObservation struct {
	Spatial      json.RawMessage `json:"spatial"`
	Frame        string          `json:"frame"`
	Facing       string          `json:"facing"`
	Partition    string          `json:"partition"`
	Observations []struct {
		No         int    `json:"no"`
		Visibility string `json:"visibility"`
		Wall       string `json:"wall"`
		Side       string `json:"side"`
		Evidence   string `json:"evidence"`
	} `json:"observations"`
}

// Correlate the answer with the selected image, plan and shot without
// exposing internal IDs. roomCallInput additionally binds both image bytes.
func structureFrame(t DesignTarget) string {
	raw, err := json.Marshal([]any{t.ID, t.InputHash, t.ViewKey, t.Revision, t.ArtifactID, t.RoomBox, t.Structure.FloorAtRailing, t.Structure.Camera, t.Structure.Reference})
	if err != nil {
		return ""
	}
	return bookHash(raw)[:16]
}

func prepareStructureReview(call *ModelJSONCall, t DesignTarget) bool {
	if t.Structure == nil {
		return t.ViewKey == "" && t.ViewIndex == 0 && t.ViewCount == 0 && t.Question == ""
	}
	c, ref := t.Structure.Camera, t.Structure.Reference
	if t.Kind != "room_render" || t.Question != "" || t.RoomBox == nil || !ref.Valid(model.AgentImageRegion(*t.RoomBox)) ||
		ref.Origin != c.Origin || ref.FOV != c.FOV || ref.Facing != c.Facing || len(c.Targets) > 32 || len(ref.Visible) == 0 {
		return false
	}
	// Give the reader the plan locations only. Expected orientation,
	// visibility and relative sides stay on the server.
	points := make([]map[string]any, 0, len(c.Targets))
	var visible [][2]int
	for i, a := range c.Targets {
		if !roomBriefObject(a.Kind) || !oneOf(a.Wall, "a", "b", "c", "d", "center") || !oneOf(a.Side, "left", "center", "right") ||
			!oneOf(a.Visibility, "visible", "incidental", "occluded", "outside_fov", "behind") || !a.Point.valid() || a.Point[0] >= ref.Width || a.Point[1] >= ref.Height {
			return false
		}
		if a.Visibility == "visible" && !slices.Contains(visible, [2]int(a.Point)) {
			visible = append(visible, a.Point)
		}
		points = append(points, map[string]any{"no": i + 1, "name": roomObjectLabels[a.Kind], "point": a.Point})
	}
	if !slices.Equal(visible, ref.Visible) {
		return false
	}
	meta := map[string]any{"frame": structureFrame(t), "width": ref.Width, "height": ref.Height, "points": points, "blockers": ref.Blockers}
	if len(t.Structure.Shared) > 0 {
		var runs []map[string]any
		for i, s := range t.Structure.Shared {
			runs = append(runs, map[string]any{"no": i + 1, "name": sharedLabels[s.Kind], "start": s.Start, "end": s.End})
		}
		meta["runs"] = runs
	}
	data, err := json.Marshal(meta)
	if err != nil {
		return false
	}
	call.UserContent = append(call.UserContent, json.RawMessage(`{"type":"input_text","text":`+mustJSONString(string(data))+`}`))
	call.Schema = json.RawMessage(structureReviewSchema)
	call.Instructions += structureReviewInstructions
	if t.Structure.FloorAtRailing {
		call.Schema = json.RawMessage(constructionSchema)
		call.Instructions += " 将上述整份判断放在 frame_check。另从成图独立记录设备后方围护 enclosure（护栏 railing、封窗 glazing、实墙 solid），安装支承 support（有独立落地支撑 floor、墙挂 wall），看不清写 unknown。用 evidence 写明可见依据，设备在台面下方不能证明支承方式。"
	}
	if t.Structure.DimensionStatus != "" {
		call.Instructions += " 本次为室内透视图的视觉核对。尺寸链由原图侧独立验算，成图不得按透视估算标注数值，无法量测时 dimensions 如实填 not_visible。镜头角度不同不代表空间镜像，先对齐实物相对墙位再判断布局。"
	}
	if len(t.Structure.Shared) > 0 {
		call.Schema = json.RawMessage(sharedReviewSchema(string(call.Schema)))
		call.Instructions += " 把以上整份回答放在 image。按照 runs 顺序逐条核对共享构件到两端参照物的连续性。原样返回 no。两端及中段均可见且连续填 continuous，明确截断填 interrupted，未入镜填 not_visible，遮挡或端点不清填 unknown。evidence 填具体画面依据，不得从原图补成图答案。"
	}
	// Keep the same model call and checkpoint, including for a retry.
	call.MaxOutputTokens = max(call.MaxOutputTokens, 900+int64(64*(len(points)+len(t.Structure.Shared))))
	return true
}

func (v *SpatialReview) assessStructure(raw json.RawMessage, t DesignTarget, hasStyle bool) {
	if t.Structure == nil {
		v.assess(raw, t, hasStyle)
		return
	}
	v.assessBoundStructure(raw, t, hasStyle, structureFrame(t))
}

// The return value distinguishes an invalid binding or answer from a valid
// observation that lacks enough evidence to score. It is never a pass flag.
func (v *SpatialReview) assessBoundStructure(raw json.RawMessage, t DesignTarget, hasStyle bool, frame string) bool {
	c := t.Structure.Camera
	raw, shared, ok := readSharedRuns(raw, t.Structure)
	if !ok {
		v.Evidence = "共享构件与成图证据不匹配，请复核。"
		return false
	}
	var construction struct {
		Check     json.RawMessage `json:"frame_check"`
		Enclosure string          `json:"enclosure"`
		Support   string          `json:"support"`
		Evidence  string          `json:"evidence"`
	}
	if t.Structure.FloorAtRailing {
		if !decodeDesignOutput(raw, constructionSchema, &construction) || !spatialEvidenceOK(construction.Evidence) {
			v.Evidence = "镜头未核实设备支承和围护，请核对安装节点。"
			return false
		}
		raw = construction.Check
	}
	var answer structureObservation
	if !decodeDesignOutput(raw, structureReviewSchema, &answer) || frame == "" || answer.Frame != frame ||
		v.TargetID != t.ID || v.ArtifactID != t.ArtifactID || len(answer.Observations) != len(c.Targets) {
		v.Evidence = "镜头、成图版本或逐点证据无法核实，请人工核对。"
		return false
	}
	v.assess(answer.Spatial, t, hasStyle)
	if t.Structure.DimensionStatus != "" {
		return v.assessVisual(t, answer, hasStyle, construction.Enclosure, construction.Support, shared)
	}
	// Only a single bounded defect is eligible for the pre-existing repair
	// path. An unverified shot or a second conflict always removes that option.
	var conflicts, pending []string
	check := func(label string, unknown bool) {
		if unknown || v.Confidence < .8 {
			pending = append(pending, label)
		} else {
			conflicts = append(conflicts, label)
		}
	}
	if t.Structure.FloorAtRailing {
		if construction.Enclosure != "railing" {
			check("围护类型", construction.Enclosure == "unknown")
		}
		if construction.Support != "floor" {
			check("设备支承", construction.Support == "unknown")
		}
	}
	if answer.Facing != c.Facing {
		check("镜头朝向", answer.Facing == "unknown")
	}
	blocked := len(t.Structure.Reference.Blockers) > 0
	if blocked && answer.Partition != "preserved" || !blocked && answer.Partition != "none" {
		check("隔断保留", answer.Partition != "broken")
	}
	rotation := slices.Index(paperSides, c.Facing)
	for i, a := range c.Targets {
		got := answer.Observations[i]
		label := fmt.Sprintf("%s%d", roomObjectLabels[a.Kind], i+1)
		switch {
		case got.No != i+1 || !spatialEvidenceOK(got.Evidence) || utf8.RuneCountInString(got.Evidence) > 32 || got.Visibility == "unknown" ||
			got.Visibility == "not_visible" && (got.Wall != "unknown" || got.Side != "unknown"):
			check(label+"证据", true)
		case got.Visibility == "not_visible":
			if a.Visibility == "visible" {
				check(label+"入镜", true)
			}
		case a.Visibility != "visible":
			check(label+"超出视线", false)
		case got.Wall != shotSide(a.Wall, rotation):
			check(label+"墙位", got.Wall == "unknown")
		case got.Side != a.Side:
			check(label+"投影方位", got.Side == "unknown")
		}
	}
	if len(conflicts) == 0 && len(pending) == 0 {
		if v.Verdict == SpatialPass {
			v.Evidence = fmt.Sprintf("镜头及%d处目标与原图一致。", len(c.Targets)) + v.Evidence
		}
		return true
	}
	v.Unverified = append(v.Unverified, pending...)
	v.Conflicts = append(v.Conflicts, conflicts...)
	v.Verdict, v.Issue, v.Correction, v.Box = SpatialReviewNeeded, "uncertain", "", nil
	// The complete set remains available in the typed fields. Keep the
	// displayed reason within the existing 1024-byte spatial receipt limit.
	if len(pending) > 0 {
		v.Evidence = strings.Join(pending[:min(2, len(pending))], "、") + "待核。" + v.Evidence
	}
	if len(conflicts) > 0 {
		v.Evidence = strings.Join(conflicts[:min(2, len(conflicts))], "、") + "与镜头规划冲突。" + v.Evidence
	}

	if len(v.Evidence) > 1024 {
		end := 1024 - len("…")
		for !utf8.RuneStart(v.Evidence[end]) {
			end--
		}
		v.Evidence = v.Evidence[:end] + "…"
	}
	return true
}

const constructionSchema = `{"type":"object","additionalProperties":false,
 "properties":{"frame_check":` + structureReviewSchema + `,
 "enclosure":{"type":"string","enum":["railing","glazing","solid","unknown"]},
 "support":{"type":"string","enum":["floor","wall","unknown"]},
 "evidence":{"type":"string"}},
 "required":["frame_check","enclosure","support","evidence"]}`

// Reserve space for the item inspection and the separate summary shown on
// the booklet. Keep short observations intact. Oversize records must not
// overflow the task after the image has already been paid for.
const structureReceiptBytes = 1200

func (t DesignTarget) receiptBudget() int {
	if t.Structure != nil && t.Structure.DimensionStatus != "" {
		return 1024
	}
	return structureReceiptBytes
}

func (v *SpatialReview) fitStructureReceipt(t DesignTarget) {
	if t.Structure == nil {
		return
	}
	fits := func() bool {
		issue := spatialIssue{TargetID: t.ID, Label: t.Label, Reason: v.Evidence, Status: "uncertain", Box: v.Box, Correction: v.Correction, AspectRatio: v.AspectRatio}
		b, err := json.Marshal([]any{v, issue})
		return err == nil && len(b)+32 <= t.receiptBudget()+len(t.Label)
	}
	if fits() {
		return
	}
	// The raw result is still available to the current review call. Persist
	// a compact reason in both places while retaining the verdict and flags.
	if v.Visual != nil {
		v.Visual.Notes = v.Visual.Notes[:min(3, len(v.Visual.Notes))]
	}
	reason := []rune(v.Evidence)
	for n := min(len(reason), 80); n > 0; n /= 2 {
		v.Evidence = string(reason[:n]) + "…"
		if fits() {
			return
		}
	}
	v.Unverified = v.Unverified[:min(3, len(v.Unverified))]
	v.Conflicts = v.Conflicts[:min(3, len(v.Conflicts))]
	v.Evidence = string(reason[:min(32, len(reason))]) + "…"
	if !fits() {
		v.Verdict, v.Issue, v.Evidence = SpatialReviewNeeded, "uncertain", "结构核对记录超出限制，请人工复核。"
		v.Correction, v.Box, v.AspectRatio = "", nil, ""
		if v.Visual != nil {
			v.Visual.Notes = nil
		}
		if !fits() {
			v.Visual = nil
			v.Unverified = []string{"复核记录超限"}
			v.Conflicts = nil
		}
	}
}

// Shared endpoints are explicit plan geometry. They are read independently
// on both sides, not reconstructed from a room name or adjacency alone.
func sharedReviewSchema(base string) string {
	return `{"type":"object","additionalProperties":false,"properties":{"image":` + base + `,"runs":{"type":"array","items":{
 "type":"object","additionalProperties":false,"properties":{"no":{"type":"number"},"state":{"type":"string","enum":["continuous","interrupted","unknown","not_visible"]},"evidence":{"type":"string"}},"required":["no","state","evidence"]}}},"required":["image","runs"]}`
}

func readSharedRuns(raw json.RawMessage, view *structureView) (json.RawMessage, string, bool) {
	if len(view.Shared) == 0 {
		return raw, "", true
	}
	var answer struct {
		Image json.RawMessage `json:"image"`
		Runs  []struct {
			No       int    `json:"no"`
			State    string `json:"state"`
			Evidence string `json:"evidence"`
		} `json:"runs"`
	}
	schema := structureReviewSchema
	if view.FloorAtRailing {
		schema = constructionSchema
	}
	if !decodeDesignOutput(raw, sharedReviewSchema(schema), &answer) || len(answer.Runs) != len(view.Shared) {
		return nil, "", false
	}
	states := make([]byte, len(answer.Runs))
	for i, x := range answer.Runs {
		if x.No != i+1 || !spatialEvidenceOK(x.Evidence) {
			return nil, "", false
		}
		states[i] = map[string]byte{"continuous": 'y', "interrupted": 'n', "unknown": '?', "not_visible": '-'}[x.State]
	}
	return answer.Image, string(states), true
}
