package agent

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"service/contentstorage"
	"service/model"
)

const materialHistoryMIME = "application/pdf"

var ErrMaterialArchiveSource = errors.New("saved design PDF source is not currently verified")

var materialRequestID = regexp.MustCompile(`^[a-f0-9]{32}$`)

type materialVersionObjects interface {
	PutPrivateArchive(context.Context, string, string, []byte, string) error
	GetPrivate(context.Context, string, string, int64) ([]byte, string, error)
}
type MaterialHistory struct {
	repo       *model.MaterialHistoryModel
	checker    *MaterialChecker
	objects    materialVersionObjects
	authorized func(context.Context, int64) bool
	key        []byte
	maxCount   int
	maxBytes   int64
	writes     bool
}

func NewMaterialHistory(repo *model.MaterialHistoryModel, checker *MaterialChecker, objects materialVersionObjects, eligible func(context.Context, int64) bool, key []byte, count int, storage int64, writes bool) *MaterialHistory {
	if repo == nil || objects == nil || eligible == nil || len(key) != 32 || count < 1 || count > 64 ||
		storage < int64(model.MaxMaterialPDFBytes) || storage > 512<<20 ||
		checker == nil || checker.repo == nil || (writes && checker.preview == nil) {
		return nil
	}
	return &MaterialHistory{repo, checker, objects, eligible, bytes.Clone(key), count, storage, writes}
}
func (h *MaterialHistory) permit(ctx context.Context, uid int64, conv string) bool {
	return uid > 0 && runConversationID.MatchString(conv) && ctx.Err() == nil && h.authorized(ctx, uid)
}
func (s *MaterialChecker) CanPreview() bool { return s != nil && s.preview != nil }

type MaterialVersionSlot struct {
	ID    string `json:"slot_id"`
	Kind  string `json:"type"`
	Floor string `json:"floor_slot_id,omitempty"`
	Name  string `json:"name"`
	Image string `json:"image_id"`
}
type materialVersionEdit struct {
	ID    string  `json:"slot_id"`
	Name  *string `json:"name,omitempty"`
	Image *string `json:"image_id,omitempty"`
}
type materialVersionCommand struct {
	Save      bool                  `json:"save"`
	RequestID string                `json:"request_id"`
	Base      uint32                `json:"base_version"`
	Slots     []MaterialVersionSlot `json:"slots,omitempty"`
	Changes   []materialVersionEdit `json:"changes,omitempty"`
}
type MaterialVersionView struct {
	model.MaterialVersionListItem
	Slots []MaterialVersionSlot `json:"slots"`
}
type MaterialVersionPage struct {
	CanSave    bool                            `json:"can_save,omitempty"`
	Versions   []model.MaterialVersionListItem `json:"versions"`
	NextCursor string                          `json:"next_cursor,omitempty"`
}

func digestMaterialVersion(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func historyJSON(data []byte, dst any) error {
	if _, err := responsesJSONObject(data, 16<<10); err != nil {
		return model.ErrAgentRunInvalid
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return model.ErrAgentRunInvalid
	}
	return nil
}

func historySlots(slots []MaterialVersionSlot) bool {
	if len(slots) < 1 || len(slots) > model.MaxMaterialSlots {
		return false
	}
	lastFloor := ""
	used, refs := map[string]bool{}, map[string]bool{}
	for _, v := range slots {
		if !materialSlotID.MatchString(v.ID) || used[v.ID] || refs[v.Image] ||
			!(runArtifactID.MatchString(v.Image) || runAttachmentID.MatchString(v.Image)) ||
			v.Name == "" || strings.TrimSpace(v.Name) != v.Name || !visibleMaterialText(v.Name, 24) {
			return false
		}
		used[v.ID], refs[v.Image] = true, true
		switch v.Kind {
		case "floor_plan":
			if v.Floor != "" {
				return false
			}
			lastFloor = v.ID
		case "room":
			if lastFloor == "" || v.Floor != lastFloor {
				return false
			} // ordered within a named, existing floor
		default:
			return false
		}
	}
	return true
}

func applyMaterialChanges(base []MaterialVersionSlot, changes []materialVersionEdit) ([]MaterialVersionSlot, error) {
	if len(changes) < 1 || len(changes) > len(base) || !historySlots(base) {
		return nil, model.ErrAgentRunInvalid
	}
	out := append([]MaterialVersionSlot(nil), base...)
	patches := make(map[string]materialVersionEdit, len(changes))
	for _, p := range changes {
		if !materialSlotID.MatchString(p.ID) || patches[p.ID].ID != "" || p.Name == nil && p.Image == nil {
			return nil, model.ErrAgentRunInvalid
		}
		patches[p.ID] = p
	}
	previous := make(map[string]string, len(base))
	for _, v := range base {
		previous[v.Image] = v.ID
	}
	changed := false
	for i, v := range out {
		if p, ok := patches[v.ID]; ok {
			if p.Name != nil {
				out[i].Name = *p.Name
			}
			if p.Image != nil {
				if origin, exists := previous[*p.Image]; exists && origin != v.ID {
					return nil, model.ErrAgentRunInvalid
				}
				out[i].Image = *p.Image
			}
			changed = changed || v != out[i]
			delete(patches, v.ID)
		}
	}
	if !changed || len(patches) != 0 || !historySlots(out) {
		return nil, model.ErrAgentRunInvalid
	}
	return out, nil
}

func historyOwnedSlots(r model.MaterialVersionRecord) ([]MaterialVersionSlot, error) {
	var items []MaterialVersionSlot
	if len(r.Manifest) > 16<<10 || json.Unmarshal(r.Manifest, &items) != nil || !historySlots(items) {
		return nil, ErrQueryUnavailable
	}
	return items, nil
}
func historyView(r model.MaterialVersionRecord) (MaterialVersionView, error) {
	items, err := historyOwnedSlots(r)
	return MaterialVersionView{model.MaterialVersionListItem{Version: r.Version, CreatedAt: r.CreatedAt, SourceStatus: "verified"}, items}, err
}

func (h *MaterialHistory) List(ctx context.Context, uid int64, conv, cursor string) (MaterialVersionPage, error) {
	if !h.permit(ctx, uid, conv) {
		return MaterialVersionPage{}, model.ErrAgentRunNotFound
	}
	var before uint32
	if cursor != "" {
		v, body, ok := strings.Cut(cursor, ".")
		n, err := strconv.ParseUint(v, 10, 32)
		if !ok || n == 0 || err != nil || len(body) != 64 || !hmac.Equal([]byte(cursor), []byte(h.cursor(uid, conv, uint32(n)))) {
			return MaterialVersionPage{}, model.ErrAgentRunInvalid
		}
		before = uint32(n)
	}
	rows, err := h.repo.List(ctx, uid, conv, before)
	if err != nil {
		return MaterialVersionPage{}, err
	}
	// A history list does not scan every version's source or claim it did.
	for i := range rows {
		rows[i].SourceStatus = "verify_on_open"
	}
	page := MaterialVersionPage{Versions: rows}
	if len(rows) == 7 {
		page.Versions = rows[:6]
		page.NextCursor = h.cursor(uid, conv, rows[5].Version)
	}
	if !h.permit(ctx, uid, conv) {
		return MaterialVersionPage{}, model.ErrAgentRunNotFound
	}
	return page, nil
}
func (h *MaterialHistory) cursor(uid int64, conv string, before uint32) string {
	mac := hmac.New(sha256.New, h.key)
	fmt.Fprintf(mac, "agent-private-material-history/v1:%d:%s:%d", uid, conv, before)
	return fmt.Sprintf("%d.%x", before, mac.Sum(nil))
}
func (h *MaterialHistory) Detail(ctx context.Context, uid int64, conv string, version uint32) (MaterialVersionView, error) {
	if version < 1 || !h.permit(ctx, uid, conv) {
		return MaterialVersionView{}, model.ErrAgentRunNotFound
	}
	r, err := h.repo.Get(ctx, uid, conv, version)
	if err != nil {
		return MaterialVersionView{}, err
	}
	view, err := historyView(r)
	if err != nil || !h.archiveSourcesMatch(ctx, uid, conv, r) {
		view = MaterialVersionView{model.MaterialVersionListItem{Version: r.Version, CreatedAt: r.CreatedAt, SourceStatus: "needs_review"}, []MaterialVersionSlot{}}
	}
	if !h.archiveRecordStillOwned(ctx, uid, conv, r) {
		return MaterialVersionView{}, model.ErrAgentRunNotFound
	}
	return view, nil
}

// Check this version's bounded authorized metadata, not original file bytes.
func (h *MaterialHistory) archiveSourcesMatch(ctx context.Context, uid int64, conv string, r model.MaterialVersionRecord) bool {
	if ctx.Err() != nil {
		return false
	}
	slots, err := historyOwnedSlots(r)
	if err != nil {
		return false
	}
	digest, _, _, err := h.sources(ctx, uid, conv, slots)
	return err == nil && hmac.Equal([]byte(digest), []byte(r.SourceSHA))
}

func (h *MaterialHistory) archiveRecordStillOwned(ctx context.Context, uid int64, conv string, prior model.MaterialVersionRecord) bool {
	current, err := h.repo.Get(ctx, uid, conv, prior.Version)
	return err == nil && current.ObjectID == prior.ObjectID && current.PDFSHA == prior.PDFSHA &&
		current.SourceSHA == prior.SourceSHA && h.permit(ctx, uid, conv)
}

func materialArchiveScope(uid int64) string { return fmt.Sprintf("agent-personal-material-v1-%d", uid) }
func checkedHistoryPDF(data []byte, r model.MaterialVersionRecord) bool {
	return bytes.HasPrefix(data, []byte("%PDF-")) && r.Size == int64(len(data)) && r.Size <= model.MaxMaterialPDFBytes && digestMaterialVersion(data) == r.PDFSHA
}
func (h *MaterialHistory) PDF(ctx context.Context, uid int64, conv string, version uint32) ([]byte, error) {
	if version == 0 || !h.permit(ctx, uid, conv) {
		return nil, model.ErrAgentRunNotFound
	}
	r, err := h.repo.Get(ctx, uid, conv, version)
	if err != nil {
		return nil, err
	}
	if !h.archiveSourcesMatch(ctx, uid, conv, r) {
		if !h.archiveRecordStillOwned(ctx, uid, conv, r) {
			return nil, model.ErrAgentRunNotFound
		}
		return nil, ErrMaterialArchiveSource
	}
	data, mime, err := h.objects.GetPrivate(ctx, materialArchiveScope(uid), r.ObjectID, r.Size)
	if err != nil || mime != materialHistoryMIME || !checkedHistoryPDF(data, r) {
		return nil, ErrQueryUnavailable
	}
	verified := h.archiveSourcesMatch(ctx, uid, conv, r)
	if !h.archiveRecordStillOwned(ctx, uid, conv, r) {
		return nil, model.ErrAgentRunNotFound
	}
	if !verified {
		return nil, ErrMaterialArchiveSource
	}
	return data, nil
}

func (h *MaterialHistory) Save(ctx context.Context, uid int64, conv string, data []byte) (MaterialVersionView, error) {
	if !h.writes || !h.permit(ctx, uid, conv) {
		return MaterialVersionView{}, model.ErrAgentRunNotFound
	}
	var cmd materialVersionCommand
	if historyJSON(data, &cmd) != nil || !cmd.Save || !materialRequestID.MatchString(cmd.RequestID) ||
		cmd.Base >= 64 || (cmd.Base == 0 && (len(cmd.Changes) != 0 || !historySlots(cmd.Slots))) ||
		(cmd.Base > 0 && (len(cmd.Slots) != 0 || len(cmd.Changes) == 0 || len(cmd.Changes) > model.MaxMaterialSlots)) {
		return MaterialVersionView{}, model.ErrAgentRunInvalid
	}
	canonical, _ := json.Marshal(cmd)
	commandSHA := digestMaterialVersion(canonical)
	existing, err := h.repo.ByRequest(ctx, uid, conv, cmd.RequestID)
	if err != nil {
		return MaterialVersionView{}, err
	}
	if existing != nil {
		if existing.CommandSHA != commandSHA {
			return MaterialVersionView{}, model.ErrMaterialVersionConflict
		}
		if existing.Ready && h.permit(ctx, uid, conv) {
			return h.Detail(ctx, uid, conv, existing.Version)
		}
	}
	slots := cmd.Slots
	if cmd.Base > 0 {
		r, err := h.repo.Get(ctx, uid, conv, cmd.Base)
		if err != nil {
			return MaterialVersionView{}, err
		}
		base, err := historyOwnedSlots(r)
		if err != nil {
			return MaterialVersionView{}, err
		}
		slots, err = applyMaterialChanges(base, cmd.Changes)
		if err != nil {
			return MaterialVersionView{}, err
		}
	}
	isOwned := func() (string, []materialSlot, map[string]model.AgentMaterialImage, error) {
		return h.sources(ctx, uid, conv, slots)
	}
	sourceSHA, material, objects, err := isOwned()
	if err != nil {
		return MaterialVersionView{}, err
	}
	scope := materialArchiveScope(uid)
	if existing != nil {
		if existing.SourceSHA != sourceSHA {
			return MaterialVersionView{}, model.ErrMaterialVersionConflict
		}
		stored, mime, err := h.objects.GetPrivate(ctx, scope, existing.ObjectID, existing.Size)
		if err == nil {
			if mime != materialHistoryMIME || !checkedHistoryPDF(stored, *existing) {
				return MaterialVersionView{}, ErrQueryUnavailable
			}
			return h.commit(ctx, uid, conv, *existing, isOwned)
		}
		if !errors.Is(err, contentstorage.ErrNotFound) {
			return MaterialVersionView{}, ErrQueryUnavailable
		}
	}
	rows := make([]map[string]string, 0, len(slots))
	names := make([]string, 0, len(slots))
	for _, s := range slots {
		id := "attachment_id"
		if runArtifactID.MatchString(s.Image) {
			id = "artifact_id"
		}
		rows = append(rows, map[string]string{"slot_id": s.ID, "type": s.Kind, id: s.Image})
		names = append(names, s.Name)
	}
	ticket := h.checker.preview.ticket(uid, conv, material, objects, time.Now().Unix()+previewValidity)
	body, _ := json.Marshal(map[string]any{"slots": rows, "names": names, "ticket": ticket})
	pdf, err := h.checker.Preview(ctx, uid, conv, body)
	if err != nil {
		return MaterialVersionView{}, err
	}
	if !h.permit(ctx, uid, conv) || len(pdf) > model.MaxMaterialPDFBytes || !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		return MaterialVersionView{}, ErrQueryUnavailable
	}
	var object [16]byte
	if _, err = rand.Read(object[:]); err != nil {
		return MaterialVersionView{}, ErrQueryUnavailable
	}
	manifest, _ := json.Marshal(slots)
	r, err := h.repo.Reserve(ctx, uid, conv, model.MaterialVersionRecord{Version: cmd.Base + 1, RequestID: cmd.RequestID, CommandSHA: commandSHA, Manifest: manifest,
		SourceSHA: sourceSHA, PDFSHA: digestMaterialVersion(pdf), Size: int64(len(pdf)), ObjectID: fmt.Sprintf("%x", object)}, h.maxCount, h.maxBytes)
	if err != nil {
		if errors.Is(err, model.ErrMaterialVersionStale) && !h.permit(ctx, uid, conv) {
			return MaterialVersionView{}, model.ErrAgentRunNotFound
		}
		return MaterialVersionView{}, err
	}
	if r.SourceSHA != sourceSHA || !checkedHistoryPDF(pdf, r) {
		return MaterialVersionView{}, model.ErrMaterialVersionConflict
	}
	if r.Ready && h.permit(ctx, uid, conv) {
		return h.Detail(ctx, uid, conv, r.Version)
	}
	if !h.permit(ctx, uid, conv) {
		return MaterialVersionView{}, model.ErrAgentRunNotFound
	}
	if err = h.objects.PutPrivateArchive(ctx, scope, r.ObjectID, pdf, materialHistoryMIME); err != nil {
		return MaterialVersionView{}, ErrQueryUnavailable
	}
	// A completed transfer is not publication. Independently prove the exact
	// reserved bytes, media type and current anonymous denial before READY.
	stored, mime, err := h.objects.GetPrivate(ctx, scope, r.ObjectID, r.Size)
	if err != nil || mime != materialHistoryMIME || !checkedHistoryPDF(stored, r) {
		return MaterialVersionView{}, ErrQueryUnavailable
	}
	return h.commit(ctx, uid, conv, r, isOwned)
}

func (h *MaterialHistory) commit(ctx context.Context, uid int64, conv string, r model.MaterialVersionRecord, current func() (string, []materialSlot, map[string]model.AgentMaterialImage, error)) (MaterialVersionView, error) {
	digest, _, _, err := current()
	if err != nil || digest != r.SourceSHA || !h.permit(ctx, uid, conv) {
		return MaterialVersionView{}, model.ErrMaterialVersionConflict
	}
	if err = h.repo.Publish(ctx, uid, conv, r); err != nil {
		return MaterialVersionView{}, err
	}
	if !h.permit(ctx, uid, conv) {
		return MaterialVersionView{}, model.ErrAgentRunNotFound
	}
	return h.Detail(ctx, uid, conv, r.Version)
}

func (h *MaterialHistory) sources(ctx context.Context, uid int64, conv string, slots []MaterialVersionSlot) (string, []materialSlot, map[string]model.AgentMaterialImage, error) {
	ids := make([]string, len(slots))
	material := make([]materialSlot, len(slots))
	for i, s := range slots {
		ids[i] = s.Image
		material[i] = materialSlot{id: s.ID, kind: s.Kind, ref: s.Image}
	}
	result, err := h.checker.repo.OwnedMaterialImages(ctx, uid, conv, ids, nil)
	if err != nil {
		return "", nil, nil, queryFailure(err)
	}
	var size int64
	seen := map[string]bool{}
	hash := sha256.New()
	enc := json.NewEncoder(hash)
	for _, id := range ids {
		obj, ok := result[id]
		if !ok || obj.Size < 1 || obj.Size > attachmentImageLimit || seen[obj.SHA256] {
			return "", nil, nil, model.ErrAgentRunInvalid
		}
		seen[obj.SHA256] = true
		size += obj.Size
		if enc.Encode([]any{id, obj.ObjectKey, obj.SHA256, obj.Size, obj.MIMEType, obj.Revision}) != nil {
			return "", nil, nil, ErrQueryUnavailable
		}
	}
	if size > 32<<20 {
		return "", nil, nil, model.ErrAgentRunInvalid
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), material, result, nil
}
