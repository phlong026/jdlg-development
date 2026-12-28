package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"service/model"
)

func bookExample() proposalSnapshot {
	return proposalSnapshot{Title: "四层住宅", Sections: []proposalSection{
		{Kind: "concept", Title: "设计理念", Content: "简洁"},
		{Kind: "design_note", Title: "设计说明", Content: "住宅"},
		{Kind: "room_note", Title: "一层·接待", TargetID: "D1P1R1", Content: "长桌"},
		{Kind: "material_table", Title: "材料表", Content: "木材"}},
		Pages: []proposalPage{
			{Title: "一层", Purpose: "color_plan", Image: "plan", TargetID: "D1P1"},
			{Title: "一层·接待", Purpose: "room_render", Image: "room", PlanImage: "plan", TargetID: "D1P1R1", RoomBox: &analyzePlanBox{Width: 20, Height: 50}}}}
}

func TestPageBookBinding(t *testing.T) {
	x := bookExample()
	p, e := bookOutline("r", x)
	if e != nil || p.Total != 5 || len(p.Pages[1].Sections) != 2 || p.Pages[3].Sections[0].Index != 2 || p.Pages[3].TargetID != "D1P1R1" {
		t.Fatal(p, e)
	}
	x.Sections[2].TargetID = "wrong"
	if _, e = bookOutline("r", x); e == nil {
		t.Fatal("misbound room")
	}
	x = bookExample()
	x.Pages[1].RoomBox = nil
	if _, e = bookOutline("r", x); e == nil {
		t.Fatal("missing locator")
	}
	x = bookExample()
	x.Pages[1].PlanImage = "room"
	if _, e = bookOutline("r", x); e == nil {
		t.Fatal("wrong locator")
	}
	x = bookExample()
	x.Pages[1].TargetID = "D1P1"
	if _, e = bookOutline("r", x); e == nil {
		t.Fatal("duplicate")
	}
	x = bookExample()
	x.Comparison = true
	x.Sections = nil
	x.Pages = x.Pages[:1]
	x.Pages[0].PlanImage = "floor-D1P1"
	if p, e = bookOutline("r", x); e != nil || p.Total != 2 || p.Pages[1].Kind != "comparison" {
		t.Fatal(p, e)
	}
}

func TestPageBookDurableRecoveryAndIsolation(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run := model.AgentQueryRun{ID: 23, UserID: 7, ConversationID: 2, TaskNo: "task"}
	var mu sync.Mutex
	calls := map[int]int{}
	render := func(ctx context.Context, path string, n, total int) (bookReceipt, error) {
		mu.Lock()
		defer mu.Unlock()
		calls[n]++
		if n == 3 && calls[n] == 1 {
			return bookReceipt{}, errors.New("private renderer error")
		}
		if n == 0 {
			if e := os.WriteFile(filepath.Join(path, "booklet.pdf"), []byte("%PDF-book"), 0600); e != nil {
				t.Error(e)
			}
		} else {
			for _, ext := range []string{"pdf", "png"} {
				data := "%PDF-"
				if ext == "png" {
					data = "\x89PNG\r\n\x1a\n"
				}
				if e := os.WriteFile(filepath.Join(path, fmt.Sprintf("page-%d.%s", n, ext)), []byte(data+fmt.Sprint(n)), 0600); e != nil {
					t.Error(e)
				}
			}
		}
		return bookReceipt{Page: n, Total: total, Checks: []string{"文本完整", "布局合格"}, Attempts: 1}, nil
	}
	service := func() *PageBookService {
		s := &PageBookService{root: dir, ctx: ctx, slots: make(chan struct{}, 1), render: render}
		s.owner = func(_ context.Context, uid int64, task string) (model.AgentQueryRun, error) {
			if uid != run.UserID || task != run.TaskNo {
				return model.AgentQueryRun{}, model.ErrAgentRunNotFound
			}
			return run, nil
		}
		s.source = func(context.Context, model.AgentQueryRun) (proposalSnapshot, *model.AgentTaskState, error) {
			return bookExample(), nil, nil
		}
		return s
	}
	s := service()
	read := func() PageBook {
		p, e := s.Read(ctx, 7, "task")
		if e != nil {
			t.Fatal(e)
		}
		return p
	}
	wait := func(status string) PageBook {
		for i := 0; i < 500; i++ {
			p := read()
			if p.Status == status {
				return p
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("expected %s got %+v", status, read())
		return PageBook{}
	}
	send := func(action string, page int, ok bool) PageBook {
		p, e := s.Change(ctx, 7, "task", BookCommand{Action: action, Page: page, Revision: read().Revision})
		if (e == nil) != ok {
			t.Fatalf("%s %d %v", action, page, e)
		}
		return p
	}
	p := read()
	if p.Status != "outline" || p.Revision != 1 {
		t.Fatal(p)
	}
	send("finish", 0, false)
	send("start", 0, true)
	p = wait("failed")
	if p.Done != 2 || p.Pages[2].Status != "failed" || strings.Contains(p.Error, "private") {
		t.Fatal(p)
	}
	if _, e := s.File(ctx, 8, "task", 1, p.Pages[0].Version); !errors.Is(e, model.ErrAgentRunNotFound) {
		t.Fatal("owner bypass", e)
	}
	if _, e := s.File(ctx, 7, "task", 1, 0); e == nil {
		t.Fatal("stale preview")
	}
	send("lock", 1, true)
	send("retry", 1, false)
	s = service()
	send("retry", 3, true)
	wait("paused")
	send("resume", 0, true)
	p = wait("ready")
	if p.Done != 5 || !p.Pages[0].Locked || p.Pages[2].Attempts != 2 {
		t.Fatal(p)
	}
	if _, e := s.Change(ctx, 7, "task", BookCommand{Action: "pause", Revision: 1}); !errors.Is(e, model.ErrAgentRunConflict) {
		t.Fatal("stale write")
	}
	ix := 2
	edit := BookCommand{Revision: p.Revision, Page: 2, Action: "edit", Section: &ix, Text: "长桌不变"}
	if _, e := s.Change(ctx, 7, "task", edit); e == nil {
		t.Fatal("cross-page edit")
	}
	edit.Page = 4
	if _, e := s.Change(ctx, 7, "task", edit); e != nil {
		t.Fatal(e)
	}
	p = wait("ready")
	if p.Pages[3].Sections[0].Content != edit.Text || p.Pages[3].Version != 2 {
		t.Fatal(p)
	}
	send("finish", 0, true)
	p = wait("completed")
	if _, e := s.File(ctx, 7, "task", 0, p.Revision); e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(p)
	if strings.Contains(string(b), dir) || strings.Contains(string(b), "asset_root") {
		t.Fatal("private fields")
	}
	mu.Lock()
	defer mu.Unlock()
	if fmt.Sprint(calls) != "map[0:1 1:1 2:1 3:2 4:2 5:1]" {
		t.Fatal(calls)
	}
}

func TestPageBookOutlineOfferedWithoutExistingPDF(t *testing.T) {
	r := model.AgentQueryRun{ID: 7, UserID: 1, ConversationID: 2, TaskNo: "r", Status: model.AgentRunStatusCompleted}
	svc := &PageBookService{root: t.TempDir(), source: func(context.Context, model.AgentQueryRun) (proposalSnapshot, *model.AgentTaskState, error) {
		return bookExample(), nil, nil
	}}
	if status := svc.statusFor(context.Background(), r); status != "outline" {
		t.Fatal(status)
	}
	svc.source = func(context.Context, model.AgentQueryRun) (proposalSnapshot, *model.AgentTaskState, error) {
		return proposalSnapshot{}, nil, model.ErrAgentRunConflict
	}
	if status := svc.statusFor(context.Background(), r); status != "" {
		t.Fatal(status)
	}
}

func TestPageBookPausedEditIsOnePageOnly(t *testing.T) {
	x := bookExample()
	v, e := bookOutline("r", x)
	if e != nil {
		t.Fatal(e)
	}
	b := bookState{View: v, Snapshot: x, Proofs: make([]bookProof, v.Total)}
	b.View.Status = "paused"
	b.View.Done = 2
	for i := 0; i < 2; i++ {
		b.View.Pages[i].Status = "passed"
		b.View.Pages[i].Version = 1
	}
	i := 2
	if e = b.change(BookCommand{Action: "edit", Section: &i, Page: 4, Text: "座椅靠长桌", Revision: 1}); e != nil {
		t.Fatal(e)
	}
	if b.Single != 4 || b.View.Current != 4 || b.View.Status != "running" {
		t.Fatal("editing a paused book must not start unrelated pages")
	}
}

func TestPageBookOriginalBinding(t *testing.T) {
	x := bookExample()
	initial := bookBinding(x)
	if initial == "" {
		t.Fatal("no original fingerprint")
	}
	x.Pages[1].Image = "changed"
	if initial == bookBinding(x) {
		t.Fatal("stale images accepted")
	}
	x = bookExample()
	x.Sections[2].Content = "另一份文字"
	if initial == bookBinding(x) {
		t.Fatal("stale sections accepted")
	}
}
func TestPageBookInterruptedWorkerAndRecovery(t *testing.T) {
	x := bookExample()
	p, e := bookOutline("r", x)
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	p.Status = "running"
	p.Done = 1
	p.Pages[0].Locked, p.Pages[0].Status, p.Pages[0].Version = true, "passed", 1
	p.Pages[1].Status, p.Pages[1].Attempts = "running", 1
	b := bookState{View: p, Snapshot: x, Proofs: make([]bookProof, p.Total)}
	if e = bookWrite(dir, "state.json", b); e != nil {
		t.Fatal(e)
	}
	var numbers []int
	s := &PageBookService{ctx: context.Background(), render: func(_ context.Context, dir string, n, total int) (bookReceipt, error) {
		numbers = append(numbers, n)
		for ext, header := range map[string]string{".png": bookPNG, ".pdf": "%PDF-"} {
			if e := os.WriteFile(filepath.Join(dir, fmt.Sprintf("page-%d%s", n, ext)), []byte(header+"ok"), 0600); e != nil {
				t.Fatal(e)
			}
		}
		return bookReceipt{Page: n, Attempts: 1, Total: total, Checks: []string{"ok"}}, nil
	}}
	if e = s.drive(model.AgentQueryRun{}, dir); e != nil {
		t.Fatal(e)
	}
	restored, e := bookLoad(dir)
	if e != nil || restored.View.Status != "ready" || fmt.Sprint(numbers) != "[2 3 4 5]" || !restored.View.Pages[0].Locked {
		t.Fatal(e, numbers)
	}
}

func TestPageBookSpaceAndSafeFailures(t *testing.T) {
	if !bookSpaceAvailable(t.TempDir()) {
		t.Skip("disk reserve unavailable")
	}
	for cause, want := range map[string]string{"error: page source exceeds fixed page: private-title": "layout", "error: font /secret/path": "font", "error: pdftoppm": "pixels", "OSError: No space left on device": "disk", "/secret/name": "renderer"} {
		if got := bookFailureClass(cause); got != want {
			t.Fatalf("class %s, want %s", got, want)
		}
	}
}
