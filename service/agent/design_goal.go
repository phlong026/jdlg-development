package agent

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"service/model"
)

// DesignTarget identifies one deliverable independently of model call IDs and
// the display name. The quoted page and room geometry stay fixed across turns.
type DesignTarget struct {
	ViewIndex            int            `json:"view_index,omitempty"`
	ViewCount            int            `json:"view_count,omitempty"`
	Question             string         `json:"question,omitempty"`
	ViewKey              string         `json:"view_key,omitempty"`
	Structure            *structureView `json:"structure,omitempty"`
	planControl          *model.AgentPlanControl
	roomGuidance         string
	roomGuidanceRequired bool
	Inspection           *SpatialReview            `json:"inspection,omitempty"`
	RepairBox            *model.AgentImageRegion   `json:"-"`
	ID                   string                    `json:"id"`
	Kind                 string                    `json:"kind"`
	Label                string                    `json:"label"`
	Source               string                    `json:"source,omitempty"`
	Page                 int                       `json:"page"`
	Room                 int                       `json:"room,omitempty"`
	Revision             int                       `json:"revision,omitempty"`
	ArtifactID           string                    `json:"artifact_id,omitempty"`
	Previous             string                    `json:"previous,omitempty"`
	ExecutionID          string                    `json:"execution_id,omitempty"`
	RunID                int64                     `json:"run_id,omitempty"`
	InputHash            string                    `json:"input_hash,omitempty"`
	ClaimUnit            int64                     `json:"claim_unit,omitempty"`
	Editing              bool                      `json:"editing,omitempty"`
	RoomBox              *analyzePlanBox           `json:"room_box,omitempty"`
	Reference            model.AgentInternalObject `json:"-"`
	previewPage          bool                      `json:"-"`
	Box                  analyzePlanBox            `json:"-"`
	UnitStones           int64                     `json:"-"`
	Style                json.RawMessage           `json:"-"`
}

func (t DesignTarget) pageKey() string {
	key, _, _ := strings.Cut(t.ID, "R")
	return key
}

// Page numbers repeat across PDFs. Both display and publication must bind
// the target to the same source, page and (for a rendering) room ordinal.
func (t DesignTarget) matchesSource(sources []string) bool {
	if !t.validView() || t.Page < 1 || t.Page > 500 || !runAttachmentID.MatchString(t.Source) {
		return false
	}
	for i, id := range sources {
		if id != t.Source {
			continue
		}
		// Compare the canonical ID without allocating intermediate strings.
		var buf [48]byte
		key := strconv.AppendInt(append(buf[:0], 'D'), int64(i+1), 10)
		key = strconv.AppendInt(append(key, 'P'), int64(t.Page), 10)
		switch t.Kind {
		case "color_plan":
			return t.Room == 0 && t.ID == string(key)
		case "room_render":
			key = strconv.AppendInt(append(key, 'R'), int64(t.Room), 10)
			return t.Room > 0 && t.roomID() == string(key)
		}
	}
	return false
}

type designPage struct {
	Source            string                    `json:"attachment_id"`
	Page              int                       `json:"page"`
	FloorName         string                    `json:"floor_name"`
	Title             string                    `json:"title_text"`
	Reference         model.AgentInternalObject `json:"reference"`
	Spaces            []analyzePlanRoom         `json:"spaces"`
	ReviewSpaces      []analyzePlanRoom         `json:"review_spaces,omitempty"`
	NotFloorPlan      bool                      `json:"not_floor_plan,omitempty"`
	sourceIndex       int
	documentSHA256    string // From the server-owned PDF, never the page analysis.
	dimensionChains   int
	dimensionConflict bool // Derived only from the matching server-rendered source.
}

func (p designPage) key() string { return fmt.Sprintf("D%dP%d", p.sourceIndex+1, p.Page) }

func (p designPage) room(number int) (analyzePlanRoom, bool) {
	if number > 0 && number <= len(p.Spaces) {
		return p.Spaces[number-1], true
	}
	i := number - len(p.Spaces) - 1
	if i >= 0 && i < len(p.ReviewSpaces) {
		return p.ReviewSpaces[i], true
	}
	return analyzePlanRoom{}, false
}

type designCandidate struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type designQuote struct {
	Code        string `json:"code"`
	Unit        int64  `json:"unit"`
	IssuedRun   int64  `json:"issued_run"`
	ApprovedRun int64  `json:"approved_run,omitempty"`
}
type designGoal struct {
	RoomWorkflowRequired bool `json:"room_workflow_required,omitempty"`

	RoomChecks       bool                                 `json:"room_checks,omitempty"`
	BookHeader       *bookHeader                          `json:"book_header,omitempty"`
	PlanEditedRun    int64                                `json:"plan_edited_run,omitempty"`
	PlanRevision     int                                  `json:"plan_revision,omitempty"`
	LastRoomNumber   int                                  `json:"last_room_number,omitempty"`
	AcceptedSample   string                               `json:"accepted_sample,omitempty"`
	Spatial          *spatialState                        `json:"spatial_review,omitempty"`
	Version          int64                                `json:"design_version"`
	LastRun          int64                                `json:"last_run,omitempty"`
	Intent           model.AgentIntentPlan                `json:"intent"`
	Sources          []string                             `json:"sources"`
	ExcludedPages    []int                                `json:"excluded_pages,omitempty"`
	StyleRefs        []string                             `json:"style_refs,omitempty"`
	Choices          []string                             `json:"choices,omitempty"`
	SelectionPending bool                                 `json:"selection_pending,omitempty"`
	Selection        []string                             `json:"selection,omitempty"`
	Review           []designCandidate                    `json:"review,omitempty"`
	Included         []string                             `json:"included,omitempty"`
	OrderedBatch     bool                                 `json:"ordered_batch,omitempty"`
	BatchTargets     []string                             `json:"batch_targets,omitempty"`
	FullBatch        *fullBatchApproval                   `json:"full_batch,omitempty"`
	FullBatchExpired bool                                 `json:"full_batch_expired,omitempty"` // receipt-only after a price or scope change
	PageAssets       map[string]model.AgentInternalObject `json:"page_assets,omitempty"`
	PendingPlans     *planEdition                         `json:"pending_plans,omitempty"`
	ExportedPlans    *planEdition                         `json:"exported_plans,omitempty"`
	PlanPreviews     []string                             `json:"plan_previews,omitempty"`
	sectionsReady    bool
	Items            []DesignTarget `json:"items,omitempty"`
	Quote            designQuote    `json:"quote,omitempty"`
	BatchRun         int64          `json:"batch_run,omitempty"`
	Attempts         int            `json:"batch_attempts,omitempty"`
	Document         string         `json:"document_no,omitempty"`
	DocumentCall     string         `json:"document_call,omitempty"`
	Note             string         `json:"note,omitempty"`
	StyleHash        string         `json:"style_hash,omitempty"`
	DrawScene        string         `json:"draw_scene,omitempty"`
}

func designWorkflow(name string) bool {
	return name == "floorplan_color" || name == "room_render" || name == "design_document"
}

func loadDesignGoal(state *model.AgentTaskState) (designGoal, error) {
	var g designGoal
	if state == nil || len(state.Goal) == 0 {
		return g, nil
	}
	if err := json.Unmarshal(state.Goal, &g); err != nil {
		return g, err
	}
	return g, nil
}
func (g *designGoal) store(s *model.AgentTaskState) error {
	data, err := json.Marshal(g)
	if err == nil {
		s.Goal = data
	}
	return err
}

func (g *designGoal) selectTargets(pages []designPage) ([]DesignTarget, string) {
	g.Review = nil
	byFloor := map[string][]designPage{}
	order := []string{}
	for _, p := range pages {
		if p.NotFloorPlan {
			continue
		}
		floor := strings.TrimSpace(p.FloorName)
		if floor == "" {
			floor = p.Title
		}
		if floor == "" {
			floor = p.key()
		}
		if _, ok := byFloor[floor]; !ok {
			order = append(order, floor)
		}
		byFloor[floor] = append(byFloor[floor], p)
	}
	if len(order) == 0 {
		return nil, "需要识别平面图，才能确定楼层和房间。"
	}
	// A named floor limits both the list and the version choices to that floor.
	named := map[string]bool{}
	if g.Intent.Scope != "all" && len(g.Selection) == 0 {
		names := append([]string(nil), order...)
		sort.SliceStable(names, func(i, j int) bool { return len(names[i]) > len(names[j]) })
		left := g.Intent.Target
		for _, floor := range names {
			if strings.Contains(left, floor) {
				named[floor] = true
				left = strings.ReplaceAll(left, floor, " ")
			}
		}
	}
	// “四层彩平” may describe a count or a particular floor. If the
	// requested count exceeds the named subset, show all available IDs for
	// clarification without silently treating every floor as selected.
	if n := g.Intent.ExpectedCount; g.Intent.Workflow == "floorplan_color" && n != nil && *n > int64(len(named)) {
		named = nil
	}
	var floors, rooms []DesignTarget
	for _, floor := range order {
		if len(named) > 0 && !named[floor] {
			continue
		}
		variants := byFloor[floor]
		if len(g.Selection) > 0 {
			wanted := false
			for _, p := range variants {
				for _, id := range g.Selection {
					if id == p.key() || strings.HasPrefix(id, p.key()+"R") {
						wanted = true
					}
				}
			}
			if !wanted {
				continue
			}
		}
		chosen := variants[0]
		if len(variants) > 1 {
			found := false
			var options []string
			for _, p := range variants {
				options = append(options, fmt.Sprintf("第%d页 %s（%s）", p.Page, p.Title, p.key()))
				picked := containsDesignID(g.Choices, p.key())
				for _, id := range g.Selection {
					if id == p.key() || strings.HasPrefix(id, p.key()+"R") {
						picked = true
					}
				}
				if picked {
					chosen = p
					found = true
				}
			}
			if !found {
				return nil, fmt.Sprintf("%s 有多个图纸版本：%s。请回复「采用 %s」并将编号换为要用的版本。", floor, strings.Join(options, "、"), variants[0].key())
			}
		}
		if chosen.dimensionConflict {
			return nil, fmt.Sprintf("第 %d 份图纸第 %d 页的分段尺寸和总尺寸不符，请核对原图或选择其他版本。", chosen.sourceIndex+1, chosen.Page)
		}
		key := chosen.key()
		fingerprint := func(room int) string {
			parts := []any{chosen.Source, chosen.Page, chosen.Reference.SHA256, floor}
			if room > 0 {
				r, _ := chosen.room(room)
				parts = append(parts, r)
			}
			data, _ := json.Marshal(parts)
			sum := sha256.Sum256(data)
			return fmt.Sprintf("%x", sum[:16])
		}
		if g.Intent.Workflow != "room_render" {
			floors = append(floors, DesignTarget{ID: key, Kind: "color_plan", Label: floor + "彩平", Source: chosen.Source, Page: chosen.Page, InputHash: fingerprint(0)})
		}
		if g.Intent.Workflow != "floorplan_color" {
			for ri := 0; ri < len(chosen.Spaces)+len(chosen.ReviewSpaces); ri++ {
				r, _ := chosen.room(ri + 1)
				id := fmt.Sprintf("%sR%d", key, ri+1)
				name := r.Name
				if name == "" || name == "未命名" {
					if r.Category == "bathroom" {
						name = "无标注卫生间"
					} else if r.Category == "entrance_hall" {
						name = "待核实门厅"
					} else {
						name = fmt.Sprintf("未命名空间%d", ri+1)
					}
				}
				if ri >= len(chosen.Spaces) && !containsDesignID(g.Included, id) && !containsDesignID(g.Selection, id) {
					// An explicit list settles which uncertain rooms to include.
					// Unselected candidates must not block this narrower order.
					if len(g.Selection) == 0 {
						g.Review = append(g.Review, designCandidate{ID: id, Label: floor + "·" + name})
					}
					continue
				}
				rooms = append(rooms, DesignTarget{ID: id, Kind: "room_render", Label: floor + "·" + name, Source: chosen.Source, Page: chosen.Page, Room: ri + 1, RoomBox: &r.BBox, InputHash: fingerprint(ri + 1)})
			}
		}
	}
	all := append(floors, rooms...)
	if len(all) == 0 {
		return nil, "当前图纸还没有已确认的楼层或房间。" + g.reviewText()
	}
	if g.Intent.Scope == "all" && len(g.Selection) == 0 {
		return all, ""
	}
	// Explicit selection wins. Otherwise an unambiguous floor or room in the
	// user's goal can be selected directly. Never expand an unknown scope.
	var selected []DesignTarget
	for _, t := range all {
		if len(g.Selection) > 0 {
			if containsDesignID(g.Selection, t.ID) {
				selected = append(selected, t)
			}
			continue
		}
		if containsDesignID(g.Included, t.ID) || len(all) == 1 && g.Intent.Target == "" {
			selected = append(selected, t)
			continue
		}
		base := strings.TrimSuffix(t.Label, "彩平")
		if t.Room > 0 {
			parts := strings.SplitN(base, "·", 2)
			if len(parts) == 2 {
				base = parts[1]
			}
		}
		if len(named) > 1 && t.Room > 0 {
			floor, _, _ := strings.Cut(t.Label, "·")
			if !strings.Contains(g.Intent.Target, floor+base) && !strings.Contains(g.Intent.Target, floor+"的"+base) {
				continue
			}
		}
		if strings.Contains(g.Intent.Target, base) {
			selected = append(selected, t)
		}
	}
	// Naming floors alone can match their color plans without resolving any
	// rooms. Never confirm a partial proposal merely because it is one PDF.
	if g.Intent.Workflow == "design_document" && len(named) > 0 && len(g.Selection) == 0 {
		for _, t := range selected {
			if t.Room > 0 {
				floor, _, _ := strings.Cut(t.Label, "·")
				delete(named, floor)
			}
		}
		request := g.Intent.Target + " " + strings.Join(g.Intent.Constraints, " ")
		allRooms := strings.Contains(request, "全部房间") || strings.Contains(request, "所有房间") ||
			strings.Contains(request, "每个房间") || strings.Contains(request, "各房间")
		if len(named) > 0 || allRooms && len(selected) < len(all) {
			return nil, "部分楼层的房间范围尚未明确。请回复「选择」加本册需要的彩平和房间编号，多项用空格分隔。候选：" + designOptions(all) + g.reviewText()
		}
	}
	// A single PDF may contain multiple selected drawings.
	count := g.Intent.ExpectedCount
	matchesCount := count == nil || int64(len(selected)) == *count || designPDF(g.Intent) && *count == 1
	matchesScope := g.Intent.Scope != "single" || len(selected) == 1
	if len(g.Selection) > 0 {
		matchesScope, matchesCount = true, len(selected) == len(g.Selection)
	}
	if len(selected) > 0 && matchesScope && matchesCount {
		return selected, ""
	}
	return nil, "请指定本次交付项，回复「选择 " + all[0].ID + "」，多项用空格分隔。候选：" + designOptions(all)
}
func designScopeCommand(text string) bool {
	head, _, _ := strings.Cut(strings.TrimSpace(text), " ")
	return head == "采用" || head == "选择" || head == "纳入"
}

// Only an explicit user clause can remove a page. The model's inferred
// scope, a missing tool result or a drawing's text cannot grant this.
func excludedPlanPage(clause string) int {
	clause = strings.Join(strings.Fields(clause), "")
	for _, prefix := range []string{"排除第", "不要第"} {
		number, ok := strings.CutPrefix(clause, prefix)
		if !ok {
			continue
		}
		number, ok = strings.CutSuffix(number, "页")
		n, err := strconv.Atoi(number)
		if ok && err == nil && n > 0 && strconv.Itoa(n) == number {
			return n
		}
	}
	return 0
}

// Re-reading or analyzing a drawing must not alter an accepted page or crop.
// Recompute only while scope is undecided or the user requests a new selection.
func (g *designGoal) refreshSelection(s *model.AgentTaskState, prompt string) (string, error) {
	if len(g.Sources) == 1 && len(g.Items) == 0 {
		for _, clause := range strings.FieldsFunc(prompt, func(r rune) bool { return strings.ContainsRune("，。；;,.！!\n", r) }) {
			if page := excludedPlanPage(clause); page > 0 && !slices.Contains(g.ExcludedPages, page) {
				g.ExcludedPages = append(g.ExcludedPages, page)
			}
		}
	}
	pages, note, err := g.designPages(s)
	if err != nil || note != "" {
		return note, err
	}
	g.selectionCommand(prompt, pages)
	items, note := g.selectTargets(pages)
	if note != "" {
		return note, nil
	}

	items = g.keepViews(items)
	pageAssets := make(map[string]model.AgentInternalObject)
	for _, item := range items {
		pageAssets[item.pageKey()] = model.AgentInternalObject{}
	}
	for _, p := range pages {
		if _, chosen := pageAssets[p.key()]; chosen {
			pageAssets[p.key()] = p.Reference
		}
	}
	proposed := *g
	proposed.PageAssets = pageAssets
	if note := proposed.capacityNote(items); note != "" {
		return note + " 可选：" + designOptions(items), nil
	}
	prior := make(map[string]DesignTarget, len(g.Items))
	for _, item := range g.Items {
		prior[item.ID] = item
	}
	if !sameDesignSelection(g.Items, items) {
		g.Document = ""
	}
	for i, item := range items {
		if old, ok := prior[item.ID]; ok && old.InputHash == item.InputHash {
			items[i] = old
		}
	}
	// A new selection may replace a page with another version of the floor.
	kept := g.PlanPreviews[:0]
	for _, id := range g.PlanPreviews {
		if ref, ok := pageAssets[id]; ok && ref == g.PageAssets[id] {
			kept = append(kept, id)
		}
	}
	g.PlanPreviews, g.PageAssets, g.Items = kept, pageAssets, items
	return "", nil
}

// The goal still needs space for the next confirmation and its receipts.
func designOptions(items []DesignTarget) string {
	options := make([]string, 0, min(len(items), 80))
	n := 0
	for _, item := range items {
		row := item.ID + " " + item.Label
		if n+len(row) > 4096 || len(options) == 80 {
			break
		}
		n += len(row)
		options = append(options, row)
	}
	return strings.Join(options, "、")
}

func sameDesignSelection(a, b []DesignTarget) bool {
	if len(a) != len(b) {
		return false
	}
	for i, x := range a {
		if x.ID != b[i].ID || x.InputHash != b[i].InputHash {
			return false
		}
	}
	return true
}

func containsDesignID(values []string, id string) bool {
	for _, v := range values {
		if v == id {
			return true
		}
	}
	return false
}
func (g *designGoal) refreshQuote(unit int64, style string, run int64) {
	h := sha256.New()
	fmt.Fprintf(h, "%d/%d/%s/%s", g.Version, unit, style, g.DrawScene)
	if g.PlanRevision > 0 {
		fmt.Fprintf(h, "/reviewed/%d", g.PlanRevision)
	}
	for _, t := range g.Items {
		fmt.Fprintf(h, "/%s:%d:%s:%s", t.ID, t.Revision, t.Label, t.InputHash)
		if t.ViewKey != "" {
			fmt.Fprintf(h, "/frame:%s", t.ViewKey)
		}
	}
	for _, candidate := range g.Review {
		fmt.Fprintf(h, "/review:%s:%s", candidate.ID, candidate.Label)
	}
	code := fmt.Sprintf("%x", h.Sum(nil)[:5])
	if code != g.Quote.Code {
		changed := g.Quote.Code != ""
		g.Quote = designQuote{Code: code, Unit: unit, IssuedRun: run}
		g.FullBatch = nil
		g.BatchRun, g.Attempts, g.BatchTargets, g.OrderedBatch = 0, 0, nil, false
		if len(g.Items) == 1 && g.Items[0].Question == "" && g.Items[0].ViewKey == "" && g.Items[0].Structure == nil && !changed && len(g.Review) == 0 {
			g.Quote.ApprovedRun = run
			g.startBatch(run)
		}
	}
}
func (g *designGoal) authorize(input string, run int64, history []RunHistoryMessage) bool {
	// After selective approval, a generic continuation cannot spend on
	// the first three rooms the user explicitly left out.
	if g.OrderedBatch || g.Quote.Code == "" || run <= g.Quote.IssuedRun || run < g.BatchRun {
		return false
	}
	text := strings.TrimSpace(input)
	if g.Quote.ApprovedRun == 0 {
		seen := false
		for i := len(history) - 1; i >= 0; i-- {
			if history[i].Role == "assistant" {
				seen = strings.Contains(history[i].Text, g.Quote.Code)
				break
			}
		}
		if text != "确认报价 "+g.Quote.Code && !(seen && (text == "确认报价" || text == "确认" || text == "确认并开始")) {
			return false
		}
		g.Quote.ApprovedRun = run
		g.startBatch(run)
		return true
	}
	if text == "继续" || text == "继续出图" || text == "继续建筑出图" {
		g.startBatch(run)
		return true
	}
	return false
}
func (g *designGoal) startBatch(run int64) {
	if g.BatchRun == run {
		return
	}
	g.BatchRun, g.Attempts, g.BatchTargets, g.OrderedBatch = run, 0, nil, false
	for _, t := range g.Items {
		if t.Question == "" && t.ArtifactID == "" && t.ExecutionID == "" {
			g.BatchTargets = append(g.BatchTargets, t.ID)
		}
		if len(g.BatchTargets) == 3 {
			break
		}
	}
}
func (g *designGoal) reviewText() string {
	if len(g.Review) == 0 {
		return ""
	}
	var rows []string
	for _, c := range g.Review {
		rows = append(rows, c.ID+" "+c.Label)
	}
	return "\n待核实空间（本次未计价）：" + strings.Join(rows, "、") + "。如需出图，请回复「纳入 " + g.Review[0].ID + "」核对新报价。也可回复「选择」加全部所需编号，未选空间不出图。"
}

// Delivering a batch is independent of whether its attempt budget permits
// another call. Waiting for the next batch or a quote is not a failed draw.
func (g *designGoal) incompleteBatch(run int64) bool {
	if g.Quote.ApprovedRun == 0 || g.BatchRun != run {
		return false
	}
	for _, item := range g.Items {
		if item.ArtifactID == "" && containsDesignID(g.BatchTargets, item.ID) {
			return true
		}
	}
	return false
}

func (g *designGoal) allowsDrawing(run int64) bool {
	if g.Note != "" || g.Quote.ApprovedRun == 0 || g.BatchRun != run {
		return false
	}
	if g.OrderedBatch {
		if g.FullBatch != nil && !g.validFullBatch(run) {
			return false
		}
		return g.Attempts < 3 && g.nextOrderedTarget() != ""
	}
	used := 0
	remaining := false
	for _, t := range g.Items {
		if t.RunID == run {
			used++
		}
		if t.ArtifactID == "" && t.ExecutionID == "" && containsDesignID(g.BatchTargets, t.ID) {
			remaining = true
		}
	}
	return remaining && used < 3 && g.Attempts < 3
}

// Match the Python renderer's 120 asset pages and 40 sections. Reserve
// enough task storage for charged results and the remaining run metadata.
func (g *designGoal) capacityNote(items []DesignTarget) string {
	rooms := 0
	reserve := 0
	planned := *g
	planned.Items = append([]DesignTarget(nil), items...)
	for i := range planned.Items {
		t := &planned.Items[i]
		if t.Kind == "room_render" {
			rooms++
		}
		if t.Structure != nil {
			reserve += t.receiptBudget() + len(t.Label)
			t.Inspection = nil
		}
		t.ArtifactID = "art_" + strings.Repeat("a", 32)
		t.Previous = t.ArtifactID
		t.ExecutionID = "tool_" + strings.Repeat("a", 64)
		t.RunID = 9223372036854775807
	}
	if floorComparison(g.Intent) && len(items) > maxComparisonFloors {
		return "每层对照需要一张原图和一张彩平，每册最多 60 层。请回复「选择」加交付项编号，分册制作。"
	}
	if g.Intent.Workflow == "design_document" && (len(items) > 120 || rooms+3 > 40) {
		return "单册可容纳 120 张图、37 份房间说明。请指定本册范围，回复「选择」加交付项编号。"
	}
	encoded, err := json.Marshal(planned)
	if err != nil || len(encoded)+reserve > model.AgentTaskSectionMaxBytes-4096 {
		return "交付清单超过可保存的范围，请按楼层选择本次交付项。"
	}
	return ""
}

func (g *designGoal) needsStyleName(state *model.AgentTaskState) bool {
	return g.Intent.ReuseStyle && g.Intent.Style == "" && len(state.Style) == 0 && g.Quote.Code == ""
}

func (g *designGoal) imagesReady() bool {
	if len(g.Items) == 0 || !g.validViews() {
		return false
	}
	for _, t := range g.Items {
		if t.Question != "" || t.ArtifactID == "" {
			return false
		}
	}
	return true
}

func (g *designGoal) statusText() string {
	return g.deliveryStatus() + g.deliveryNotes()
}

func (g *designGoal) deliveryStatus() string {
	if g.Note != "" {
		return g.Note
	}
	if len(g.Items) == 0 {
		return "还需要核对楼层和房间，交付清单尚未就绪。"
	}
	complete, floors, floorDone, rooms, roomDone := 0, 0, 0, 0, 0
	var missing []string
	unresolved, held := 0, 0
	for _, t := range g.Items {
		if t.Question != "" {
			held++
			continue
		}
		if t.Kind == "color_plan" {
			floors++
			if t.ArtifactID != "" {
				floorDone++
			}
		}
		if t.Kind == "room_render" {
			rooms++
			if t.ArtifactID != "" {
				roomDone++
			}
		}
		if t.ArtifactID != "" {
			complete++
		} else if t.ExecutionID != "" {
			unresolved++
		} else {
			missing = append(missing, t.Label+"（"+t.ID+"）")
		}
	}
	if held > 0 && len(missing) == 0 && unresolved == 0 {
		return fmt.Sprintf("已完成 %d 张，另有 %d 间需要补充资料，暂未计价。", complete, held)
	}
	if g.PlanRevision > 0 && g.samplePending() {
		return "样图已完成。请先核对这张图和风格，满意后再确认剩余费用。"
	}
	if unresolved > 0 || g.OrderedBatch && len(missing) > 0 {
		text := fmt.Sprintf("已完成 %d/%d 张。", complete, len(g.Items)-held)
		if g.FullBatch != nil && unresolved == 0 && !g.incompleteBatch(g.LastRun) {
			return text + "已保留全部成果，可在出图清单查看剩余项目。"
		}
		if unresolved > 0 {
			text += fmt.Sprintf("%d 张结果待核实，暂不重复生成。", unresolved)
		}
		if len(missing) > 0 {
			text += fmt.Sprintf("还有 %d 张可安排，请在出图清单中选择下一批并确认费用。", len(missing))
		}
		return text
	}
	if len(missing) > 0 && g.Quote.Code != "" && g.Quote.ApprovedRun == 0 {
		var order []string
		groups := map[string][]string{}
		for _, t := range g.Items {
			if t.Question != "" {
				continue
			}
			page, _, _ := strings.Cut(t.ID, "R")
			if _, ok := groups[page]; !ok {
				order = append(order, page)
			}
			groups[page] = append(groups[page], t.ID+" "+t.Label)
		}
		var lines []string
		for _, page := range order {
			lines = append(lines, strings.Join(groups[page], "、"))
		}
		return fmt.Sprintf("本方案共 %d 张图，已完成 %d 张。剩余 %d 张，每张 %d 灵石，预计还需 %d 灵石。每轮最多 3 张，至少 %d 个出图轮次。\n%s\n本轮先做：%s。报价 %s。确认后请回复「确认报价 %s」。", len(g.Items)-held, complete, len(missing), g.Quote.Unit, int64(len(missing))*g.Quote.Unit, (len(missing)+2)/3, strings.Join(lines, "\n"), strings.Join(missing[:min(3, len(missing))], "、"), g.Quote.Code, g.Quote.Code) + g.reviewText()
	}
	if len(missing) > 0 {
		var counts []string
		if floors > 0 {
			counts = append(counts, fmt.Sprintf("彩平 %d/%d", floorDone, floors))
		}
		if rooms > 0 {
			counts = append(counts, fmt.Sprintf("房间效果图 %d/%d", roomDone, rooms))
		}
		return fmt.Sprintf("已完成 %d/%d 张（%s）。剩余 %d 张，从%s接着做。回复「继续」可处理下一批。", complete, len(g.Items)-held, strings.Join(counts, "，"), len(missing), strings.Join(missing[:min(3, len(missing))], "、"))
	}
	if floorComparison(g.Intent) && g.Document == "" {
		return fmt.Sprintf("已完成 %d 张彩平，逐层对比 PDF 仍待生成。回复「继续」可接着排版。", complete)
	}
	if g.Intent.Workflow == "design_document" && g.Document == "" {
		return fmt.Sprintf("已完成 %d 张图，方案册仍待生成。", complete)
	}
	return fmt.Sprintf("已完成清单内全部 %d 张图。", complete)
}

// designPages returns exactly the analyzed pages of the selected source PDFs.
// A partially read document cannot authorize an order for its first page alone.
func (g *designGoal) designPages(state *model.AgentTaskState) ([]designPage, string, error) {
	var plan struct {
		Pages   []designPage         `json:"pages"`
		Sources []readDocumentSource `json:"sources"`
	}
	if len(state.Plan) > 0 {
		if err := json.Unmarshal(state.Plan, &plan); err != nil {
			return nil, "", err
		}
	}
	var out []designPage
	if len(g.Sources) == 0 {
		return nil, "请提供需要处理的户型图 PDF。", nil
	}
	for docIndex, id := range g.Sources {
		var source *readDocumentSource
		for i := range plan.Sources {
			if plan.Sources[i].AttachmentID == id {
				source = &plan.Sources[i]
				break
			}
		}
		if source == nil || source.TotalPages <= 0 {
			return nil, "请先拆分所选 PDF 并识别楼层与房间。", nil
		}
		for number := 1; number <= source.TotalPages; number++ {
			if len(g.Sources) == 1 && slices.Contains(g.ExcludedPages, number) {
				continue
			}
			var ref model.AgentInternalObject
			var conflict bool
			var chains int
			for _, rendition := range source.Pages {
				if rendition.Page == number {
					ref = rendition.Reference
					conflict = rendition.DimensionConflict
					chains = rendition.DimensionChains
					break
				}
			}
			var match *designPage
			for i := range plan.Pages {
				p := &plan.Pages[i]
				if p.Page == number && p.Source == id && p.Reference.ObjectKey != "" && p.Reference == ref {
					match = p
					break
				}
			}
			if match == nil {
				return nil, fmt.Sprintf("第 %d 份图纸的第 %d/%d 页仍待识别。", docIndex+1, number, source.TotalPages), nil
			}
			p := *match
			p.sourceIndex = docIndex
			p.documentSHA256 = source.DocumentSHA256
			p.dimensionConflict = conflict
			p.dimensionChains = chains
			out = append(out, p)
		}
	}
	return out, "", nil
}
func (g *designGoal) selectionCommand(cmd string, pages []designPage) bool {
	fields := strings.Fields(cmd)
	if len(fields) < 2 {
		return false
	}
	switch fields[0] {
	case "采用":
		if len(fields) != 2 {
			return false
		}
		for _, p := range pages {
			if p.key() == fields[1] {
				var keep []string
				for _, c := range g.Choices {
					remove := false
					for _, other := range pages {
						if other.key() == c && other.FloorName == p.FloorName {
							remove = true
						}
					}
					if !remove {
						keep = append(keep, c)
					}
				}
				g.Choices = append(keep, p.key())
				return true
			}
		}
	case "纳入":
		if len(fields) != 2 {
			return false
		}
		for _, candidate := range g.Review {
			if candidate.ID == fields[1] {
				if !containsDesignID(g.Included, candidate.ID) {
					g.Included = append(g.Included, candidate.ID)
				}
				if len(g.Selection) > 0 && !containsDesignID(g.Selection, candidate.ID) {
					g.Selection = append(g.Selection, candidate.ID)
				}
				return true
			}
		}
	case "选择":
		if len(fields) > 257 {
			return false
		}
		wanted := append([]string(nil), fields[1:]...)
		sort.Strings(wanted)
		g.Selection = wanted
		return true
	}
	return false
}
