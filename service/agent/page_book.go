package agent

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"service/model"
)

// The public outline contains stable business IDs and text only. Storage
// paths, object keys, original input files and the worker journal stay private.
type PageBook struct {
	PreviousRevision int        `json:"previous_revision,omitempty"`
	ReviewNote       string     `json:"review_note,omitempty"`
	Archived         bool       `json:"archived,omitempty"`
	TaskNo           string     `json:"task_no"`
	Title            string     `json:"title"`
	Revision         int        `json:"revision"`
	Status           string     `json:"status"`
	Current          int        `json:"current"`
	Done             int        `json:"done"`
	Total            int        `json:"total"`
	Error            string     `json:"error,omitempty"`
	Pages            []BookPage `json:"pages"`
}
type BookPage struct {
	Number   int           `json:"number"`
	Kind     string        `json:"kind"`
	Title    string        `json:"title"`
	TargetID string        `json:"target_id,omitempty"`
	Status   string        `json:"status"`
	Locked   bool          `json:"locked"`
	Attempts int           `json:"attempts"`
	Version  int           `json:"version"`
	Checks   []string      `json:"checks"`
	Error    string        `json:"error,omitempty"`
	Sections []BookSection `json:"sections"`
}
type BookSection struct {
	Index   int    `json:"index"`
	Title   string `json:"title"`
	Content string `json:"content"`
}
type BookCommand struct {
	Action   string `json:"action"`
	Revision int    `json:"revision"`
	Page     int    `json:"page,omitempty"`
	Section  *int   `json:"section,omitempty"`
	Text     string `json:"text,omitempty"`
}

func bookOutline(task string, s proposalSnapshot) (PageBook, error) {
	b := PageBook{TaskNo: task, Title: s.Title, Revision: 1, Status: "outline"}
	invalid := model.ErrAgentRunConflict
	if s.Draft || len(s.Pages) == 0 || len(s.Pages) > 120 || s.Title == "" || s.Comparison && len(s.Sections) != 0 {
		return PageBook{}, invalid
	}
	add := func(kind, title, key string, indexes ...int) {
		page := BookPage{Number: len(b.Pages) + 1, Kind: kind, Title: title, TargetID: key, Status: "pending", Checks: []string{}, Sections: []BookSection{}}
		for _, i := range indexes {
			part := s.Sections[i]
			page.Sections = append(page.Sections, BookSection{i, part.Title, part.Content})
		}
		b.Pages = append(b.Pages, page)
	}
	for _, field := range []string{s.Subtitle, s.Title} {
		line, _, _ := strings.Cut(field, "\n")
		if strings.HasPrefix(line, "设计参考 · ") {
			b.ReviewNote = line
		}
	}
	add("cover", s.Title, "")
	var intro, materials []int
	rooms := map[string]int{}
	for i, part := range s.Sections {
		if strings.TrimSpace(part.Content) == "" {
			return PageBook{}, invalid
		}
		switch part.Kind {
		case "material_table":
			materials = append(materials, i)
		case "design_note", "concept":
			intro = append(intro, i)
		case "room_note":
			k := part.TargetID
			if k == "" {
				k = part.Title
			}
			if _, ok := rooms[k]; ok {
				return PageBook{}, invalid
			}
			rooms[k] = i
		default:
			return PageBook{}, invalid
		}
	}
	if len(intro) > 0 {
		add("intro", "设计说明与理念", "", intro...)
	}
	plans := map[string]string{}
	for _, p := range s.Pages {
		if p.Purpose == "color_plan" {
			plans[p.TargetID] = p.Image
		}
	}
	seen := map[string]bool{}
	for _, p := range s.Pages {
		if p.TargetID == "" || seen[p.TargetID] || p.Image == "" || p.Title == "" {
			return PageBook{}, invalid
		}
		seen[p.TargetID] = true
		if s.Comparison {
			if p.Purpose != "color_plan" || p.PlanImage != "floor-"+p.TargetID {
				return PageBook{}, invalid
			}
			add("comparison", p.Title, p.TargetID)
			continue
		}
		switch p.Purpose {
		case "color_plan":
			add("plan", p.Title, p.TargetID)
		case "room_render":
			floor, _, ok := strings.Cut(p.TargetID, "R")
			plan := plans[floor]
			if plan == "" {
				plan = "floor-" + floor
			}
			if !ok || p.PlanImage != plan || validProposalRoomBox(p.RoomBox) == nil {
				return PageBook{}, invalid
			}
			k := p.TargetID
			if _, found := rooms[k]; !found {
				k = p.Title
			}
			index, ok := rooms[k]
			if !ok || s.Sections[index].Title != p.Title {
				return PageBook{}, invalid
			}
			delete(rooms, k)
			add("room", p.Title, p.TargetID, index)
		default:
			return PageBook{}, invalid
		}
	}
	if len(rooms) > 0 {
		return PageBook{}, invalid
	}
	for _, i := range materials {
		add("materials", s.Sections[i].Title, "", i)
	}
	b.Total = len(b.Pages)
	return b, nil
}

type bookProof struct{ PDF, PNG string }
type bookState struct {
	Shared     bool `json:",omitempty"`
	Published  int  `json:",omitempty"`
	generation uint64
	Receipts   map[int]json.RawMessage `json:",omitempty"`
	Owner      int64

	Binding string

	Single int

	View     PageBook
	Snapshot proposalSnapshot
	Source   *model.AgentTaskState `json:",omitempty"`
	Assets   map[string]string
	Proofs   []bookProof
	PDF      string
}

func validBookEdit(text string) bool {
	return strings.TrimSpace(text) != "" && len(text) <= 32768 && utf8.ValidString(text) && !strings.ContainsRune(text, 0)
}

func (b *bookState) change(cmd BookCommand) error {
	v := &b.View
	conflict := model.ErrAgentRunConflict
	if v.Archived || cmd.Revision != v.Revision {
		return conflict
	}
	if cmd.Action != "edit" && (cmd.Section != nil || cmd.Text != "") {
		return model.ErrAgentRunInvalid
	}
	var p *BookPage
	if cmd.Page != 0 {
		if cmd.Page < 1 || cmd.Page > v.Total {
			return model.ErrAgentRunInvalid
		}
		p = &v.Pages[cmd.Page-1]
	}
	switch cmd.Action {
	case "start":
		if p != nil || v.Status != "outline" {
			return conflict
		}
		v.Status = "running"
	case "pause":
		if p != nil || v.Status != "running" {
			return conflict
		}
		v.Status = "paused"
	case "resume":
		b.Single = 0
		if p != nil || v.Status != "paused" && v.Status != "failed" {
			return conflict
		}
		v.Status = "running"
	case "finish":
		if p != nil || v.Done != v.Total || v.Status != "ready" && v.Status != "failed" {
			return conflict
		}
		v.Status = "merging"
	case "lock", "unlock":
		if p == nil || p.Status != "passed" || p.Locked == (cmd.Action == "lock") || v.Status == "merging" {
			return conflict
		}
		p.Locked = cmd.Action == "lock"
	case "edit", "retry":
		if p == nil || p.Locked || v.Status == "merging" || v.Status == "running" || p.Status == "running" {
			return conflict
		}
		for _, item := range v.Pages {
			if item.Status == "running" {
				return conflict
			}
		}
		if cmd.Action == "edit" {
			if cmd.Section == nil || !validBookEdit(cmd.Text) {
				return model.ErrAgentRunInvalid
			}
			found := false
			for i, section := range p.Sections {
				if section.Index == *cmd.Section && section.Content != cmd.Text {
					b.Snapshot.Sections[section.Index].Content = cmd.Text
					p.Sections[i].Content = cmd.Text
					found = true
					break
				}
			}
			if !found {
				return model.ErrAgentRunInvalid
			}
		} else if p.Status != "failed" && p.Status != "passed" {
			return conflict
		}
		if p.Status == "passed" {
			v.Done--
		}
		p.Status, p.Checks, p.Error = "pending", []string{}, ""
		b.Proofs[p.Number-1] = bookProof{}
		delete(b.Receipts, p.Number)
		b.PDF = ""
		if v.Status != "outline" {
			b.Single = p.Number
			v.Status = "running"
			v.Current = p.Number
		}
	default:
		return model.ErrAgentRunInvalid
	}
	if cmd.Action != "lock" && cmd.Action != "unlock" {
		v.Error = ""
	}
	v.Revision++
	return nil
}
