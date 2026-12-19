package agent

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"service/component"
	"service/model"
)

const previewValidity = 300

var privateMaterialText = regexp.MustCompile(`(?i)(://|[\\/]|(?:art|att|run|conv|agt)_[a-f0-9]{20,}|www\.)`)

func visibleMaterialText(value string, limit int) bool {
	return utf8.ValidString(value) && utf8.RuneCountInString(value) <= limit &&
		!batchCommand(strings.TrimSpace(value)) && !privateMaterialText.MatchString(value) && strings.IndexFunc(value, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

type materialPreview struct {
	key    []byte
	render func(context.Context, string, []byte) ([]byte, error)
}

// Configure once before registering routes. A dedicated key is required;
// this is neither a login token nor a link that grants access to an image.
func (s *MaterialChecker) EnablePreview(python, script, font, key string) bool {
	secret, err := hex.DecodeString(key)
	if err != nil || len(secret) != 32 {
		return false
	}
	for _, path := range []string{python, script, font, "/usr/bin/prlimit", "/usr/bin/gs"} {
		info, err := os.Stat(path)
		if !filepath.IsAbs(path) || err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	s.preview = &materialPreview{key: secret, render: func(ctx context.Context, dir string, manifest []byte) ([]byte, error) {
		var doc materialDocument
		if err := json.Unmarshal(manifest, &doc); err != nil {
			return nil, err
		}
		return component.RenderMaterialPreview(ctx, component.ReportPDFConfig{PythonPath: python, ScriptPath: script, FontPath: font, AssetRoot: dir}, manifest, len(doc.Pages)+2)
	}}
	return true
}

// Sign the exact ordered slots and server-side source versions. A preview
// of a smaller list, new revision or edited selection needs another check.
func (p *materialPreview) ticket(uid int64, conversation string, slots []materialSlot, sources map[string]model.AgentMaterialImage, expiry int64) string {
	mac := hmac.New(sha256.New, p.key)
	enc := json.NewEncoder(mac)
	if enc.Encode([]any{"material-preview/v1", uid, conversation, expiry}) != nil {
		return ""
	}
	for _, slot := range slots {
		obj, ok := sources[slot.ref]
		if !ok || enc.Encode([]any{slot.id, slot.kind, slot.ref, obj.ObjectKey, obj.SHA256, obj.Size, obj.MIMEType, obj.Revision}) != nil {
			return ""
		}
	}
	return fmt.Sprintf("%d.%x", expiry, mac.Sum(nil))
}

type materialPage struct {
	Title    string `json:"title"`
	Kind     string `json:"kind"`
	Note     string `json:"note,omitempty"`
	Revision uint32 `json:"revision,omitempty"`
}
type materialDocument struct {
	Pages []materialPage `json:"pages"`
}

func materialTitle(name any, slot materialSlot, n int) (string, bool) {
	title, ok := name.(string)
	if !ok || !visibleMaterialText(title, 24) {
		return "", false
	}
	title = strings.TrimSpace(title)
	if title == "" {
		label := "房间"
		if slot.kind == "floor_plan" {
			label = "平面"
		}
		title = fmt.Sprintf("%s %02d", label, n)
	}
	return title, true
}

func (s *MaterialChecker) Preview(ctx context.Context, uid int64, conversation string, raw []byte) ([]byte, error) {
	if s == nil || s.preview == nil || s.repo == nil || s.uploads == nil || s.results == nil {
		return nil, ErrQueryUnavailable
	}
	if uid < 1 || !runConversationID.MatchString(conversation) || !utf8.Valid(raw) {
		return nil, model.ErrAgentRunInvalid
	}
	input, err := responsesJSONObject(raw, 16<<10)
	if err != nil {
		return nil, model.ErrAgentRunInvalid
	}
	ticket, _ := input["ticket"].(string)
	names, _ := input["names"].([]any)
	var requested map[string]any
	if value, ok := input["notes"]; ok {
		var valid bool
		requested, valid = value.(map[string]any)
		if !valid || len(requested) > model.MaxMaterialSlots {
			return nil, model.ErrAgentRunInvalid
		}
		delete(input, "notes")
	}
	if len(input) != 3 || len(ticket) != 75 || ticket[10] != '.' {
		return nil, model.ErrAgentRunInvalid
	}
	expiry, err := strconv.ParseInt(ticket[:10], 10, 64)
	if err != nil {
		return nil, model.ErrAgentRunInvalid
	}
	rows, _ := json.Marshal(map[string]any{"slots": input["slots"]})
	slots, err := materialSlots(rows)
	if err != nil || len(names) != len(slots) {
		return nil, model.ErrAgentRunInvalid
	}
	ids := make([]string, len(slots))
	notes := map[string]string{}
	doc := materialDocument{Pages: make([]materialPage, len(slots))}
	for i, slot := range slots {
		name, valid := materialTitle(names[i], slot, i+1)
		if !valid || slot.ref == "" {
			return nil, model.ErrAgentRunInvalid
		}
		ids[i] = slot.ref
		doc.Pages[i] = materialPage{Title: name, Kind: slot.kind}
		if value, selected := requested[slot.id]; selected {
			note, ok := value.(string)
			if !ok || !runArtifactID.MatchString(slot.ref) || strings.TrimSpace(note) == "" || !visibleMaterialText(note, 240) {
				return nil, model.ErrAgentRunInvalid
			}
			notes[slot.ref] = note
			doc.Pages[i].Note = note
		}
	}
	if len(notes) != len(requested) {
		return nil, model.ErrAgentRunInvalid
	}
	current := func() (map[string]model.AgentMaterialImage, error) {
		if ctx.Err() != nil {
			return nil, ErrQueryUnavailable
		}
		objects, err := s.repo.OwnedMaterialImages(ctx, uid, conversation, ids, notes)
		if err != nil {
			return nil, queryFailure(err)
		}
		now := time.Now().Unix()
		if expiry <= now || expiry > now+previewValidity || !hmac.Equal([]byte(ticket), []byte(s.preview.ticket(uid, conversation, slots, objects, expiry))) {
			return nil, model.ErrAgentRunInvalid
		}
		return objects, nil
	}
	objects, err := current()
	if err != nil {
		return nil, err
	}
	var total int64
	seen := map[string]bool{}
	for i, id := range ids {
		obj := objects[id]
		if obj.Size < 1 || obj.Size > attachmentImageLimit || seen[obj.SHA256] {
			return nil, model.ErrAgentRunInvalid
		}
		seen[obj.SHA256] = true
		total += obj.Size
		doc.Pages[i].Revision = obj.Revision

	}
	if total > 32<<20 {
		return nil, model.ErrAgentRunInvalid
	}
	dir, err := os.MkdirTemp("", "agent-material-")
	if err != nil {
		return nil, ErrQueryUnavailable
	}
	defer os.RemoveAll(dir)
	for i, id := range ids {
		if ctx.Err() != nil {
			return nil, ErrQueryUnavailable
		}
		data := s.readImage(ctx, uid, id, objects[id].AgentStoredObject)
		if data == nil {
			return nil, model.ErrAgentRunInvalid
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("image-%d", i+1)), data, 0600); err != nil {
			return nil, ErrQueryUnavailable
		}
	}
	manifest, err := json.Marshal(doc)
	if err != nil {
		return nil, model.ErrAgentRunInvalid
	}
	pdf, err := s.preview.render(ctx, dir, manifest)
	var issue *component.MaterialPreviewTextError
	if ctx.Err() != nil || (err != nil && !errors.As(err, &issue)) {
		return nil, ErrQueryUnavailable
	}
	if _, err := current(); err != nil {
		return nil, err
	}
	if issue != nil {
		return nil, issue
	}
	return pdf, nil
}
