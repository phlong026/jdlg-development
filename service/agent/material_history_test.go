package agent

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	mysql "github.com/go-sql-driver/mysql"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"service/contentstorage"
	"service/model"
)

func stringPointer(s string) *string { return &s }

func TestMaterialHistoryEditsAreSlotScoped(t *testing.T) {
	const a = "art_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const b = "art_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	const c = "art_cccccccccccccccccccccccccccccccc"
	original := []MaterialVersionSlot{{ID: "f", Kind: "floor_plan", Name: "一层", Image: a}, {ID: "r", Kind: "room", Floor: "f", Name: "旧客厅", Image: b}}
	actual, err := applyMaterialChanges(original, []materialVersionEdit{{ID: "r", Name: stringPointer("新客厅"), Image: stringPointer(c)}})
	if err != nil || len(actual) != 2 || actual[0] != original[0] || actual[1].Floor != "f" || actual[1].Name != "新客厅" ||
		actual[1].Image != c || original[1].Image != b {
		t.Fatal("unchanged slot or input mutated", actual, err)
	}
	for _, bad := range [][]materialVersionEdit{{{ID: "unknown", Image: stringPointer(c)}}, {{ID: "r", Image: stringPointer(a)}}, {{ID: "r", Name: stringPointer("")}}, {{ID: "r", Image: stringPointer(b)}}, {{ID: "r", Image: stringPointer(c)}, {ID: "r", Name: stringPointer("重复")}}} {
		if _, err := applyMaterialChanges(original, bad); !errors.Is(err, model.ErrAgentRunInvalid) {
			t.Fatal("invalid refinement accepted", err)
		}
	}
	for _, raw := range []string{
		`{"save":true,"save":false}`, `{"base_version":1.01}`,
		`{"changes":[{"slot_id":"b","floor_slot_id":"c"}]}`,
		`{"slots":[{"slot_id":"a","url":"https://demo.invalid/a.pdf"}]}`,
		`{"request_id":"a","owner":7}`, `{"slots":[{"slot_id":"a","slot_id":"b"}]}`,
	} {
		var cmd materialVersionCommand
		if err := historyJSON([]byte(raw), &cmd); !errors.Is(err, model.ErrAgentRunInvalid) {
			t.Fatalf("input bypassed validation: %s: %v", raw, err)
		}
	}
}

type testPrivateMaterialObjects struct {
	files       map[string][]byte
	putAttempts int
	failure     string
	afterRead   func()
}

func (f *testPrivateMaterialObjects) PutPrivateArchive(_ context.Context, scope, id string, data []byte, mime string) error {
	f.putAttempts++
	if !materialRequestID.MatchString(id) || scope != materialArchiveScope(7) || mime != materialHistoryMIME {
		return contentstorage.ErrInvalidInput
	}
	if f.failure == "before" {
		f.failure = ""
		return contentstorage.ErrUnavailable
	}
	key := scope + "/" + id
	if prior := f.files[key]; prior != nil && !bytes.Equal(prior, data) {
		return contentstorage.ErrConflict
	}
	f.files[key] = bytes.Clone(data)
	if f.failure == "after" {
		f.failure = ""
		return contentstorage.ErrUnavailable
	}
	return nil
}
func (f *testPrivateMaterialObjects) GetPrivate(_ context.Context, scope, id string, max int64) ([]byte, string, error) {
	data := f.files[scope+"/"+id]
	if data == nil {
		return nil, "", contentstorage.ErrNotFound
	}
	if int64(len(data)) > max {
		return nil, "", contentstorage.ErrInvalidInput
	}
	if f.afterRead != nil {
		f.afterRead()
	}
	return bytes.Clone(data), materialHistoryMIME, nil
}

func TestMaterialHistoryArchivePDFMySQL(t *testing.T) {
	db := runProcessorMySQLDB(t)
	python, font := os.Getenv("AGENT_PREVIEW_TEST_PYTHON"), os.Getenv("AGENT_PREVIEW_TEST_FONT")
	if python == "" || font == "" {
		t.Skip("requires bounded PDF renderer and Poppler")
	}
	ctx := context.Background()
	ddl, err := os.ReadFile("../schema-review/agent_material_history_v1.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range strings.Split(string(ddl), ";") {
		if strings.TrimSpace(s) != "" {
			if _, err := db.Exec(s); err != nil {
				t.Fatal(err)
			}
		}
	}
	const stranger = "conv_eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	if _, err := db.Exec("INSERT INTO users(id) VALUES(7)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO agent_conversations(conversation_no,user_id,status) VALUES(?,7,'active'),(?,2,'active')", materialConv, stranger); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO agent_runs(task_no,conversation_id,user_id,status,idempotency_key,user_prompt)
   SELECT 'run_failed_history_fixture',id,7,'failed','fixture','合成失败任务' FROM agent_conversations WHERE conversation_no=?`, materialConv); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		var value string
		if err := db.QueryRow("SELECT CONCAT_WS(':',(SELECT COUNT(*) FROM agent_runs),(SELECT COUNT(*) FROM agent_run_events),(SELECT COUNT(*) FROM agent_model_usage),(SELECT COUNT(*) FROM agent_messages),(SELECT COUNT(*) FROM agent_artifacts))").Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	before := state()

	f, rows, ids := materialSample(t)
	src := ids[5]
	replacement := "art_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	x := f.objects[src]
	x.ObjectKey = "agent/results/7/agt_00000000000000000000000000ff/000000000000000000000000000000ff/raw.png"
	data := acceptancePNG(t, 201)
	x.SHA256 = digestMaterialVersion(data)
	x.Size = int64(len(data))
	x.Revision = 2
	f.data[x.ObjectKey] = data
	f.objects[replacement] = x

	checker := NewMaterialChecker(f, f, f)
	script, _ := filepath.Abs("../reportpdf/agent_materials.py")
	if !checker.EnablePreview(python, script, font, fmt.Sprintf("%064x", 77)) {
		t.Fatal("renderer unavailable")
	}
	repo := model.NewMaterialHistoryModel(db)
	objects := &testPrivateMaterialObjects{files: map[string][]byte{}}
	eligible := true
	uid := int64(7)
	auth := func(context.Context, int64) bool { return eligible }
	h := NewMaterialHistory(repo, checker, objects, auth, bytes.Repeat([]byte{10}, 32), 32, 64<<20, true)
	if h == nil {
		t.Fatal("not configured")
	}
	names := []string{"一层平面", "一层大厅", "一层餐厅", "二层平面", "二层主卧", "二层次卧"}
	var slots []MaterialVersionSlot
	for i, row := range rows {
		slot := MaterialVersionSlot{ID: row["slot_id"], Kind: row["type"], Name: names[i], Image: ids[i]}
		if row["type"] == "room" {
			slot.Floor = rows[(i/3)*3]["slot_id"]
		}
		slots = append(slots, slot)
	}
	command := materialVersionCommand{Save: true, RequestID: fmt.Sprintf("%032x", 1), Slots: slots}
	save := func(h *MaterialHistory, cmd materialVersionCommand, want error) MaterialVersionView {
		t.Helper()
		raw, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		version, err := h.Save(ctx, uid, materialConv, raw)
		if !errors.Is(err, want) {
			t.Fatalf("base %d wanted %v got %v", cmd.Base, want, err)
		}
		return version
	}
	command.Save = false
	save(h, command, model.ErrAgentRunInvalid)
	if objects.putAttempts != 0 {
		t.Fatal("implicit save touched bucket")
	}
	command.Save = true
	missing := f.objects[src]
	delete(f.objects, src)
	save(h, command, model.ErrAgentRunInvalid)
	if objects.putAttempts != 0 {
		t.Fatal("partial archive saved")
	}
	f.objects[src] = missing

	// A failed response after accepted write never exposes a partial archive.
	objects.failure = "after"
	save(h, command, ErrQueryUnavailable)
	if page, err := h.List(ctx, uid, materialConv, ""); err != nil || len(page.Versions) != 0 {
		t.Fatal("pending escaped", page, err)
	}
	if _, err := h.PDF(ctx, uid, materialConv, 1); !errors.Is(err, model.ErrAgentRunNotFound) {
		t.Fatal("pending PDF escaped", err)
	}
	v := save(h, command, nil)
	if v.Version != 1 || objects.putAttempts != 1 || !reflect.DeepEqual(slots, v.Slots) {
		t.Fatal("accepted upload repeated", v, objects.putAttempts)
	}
	first, err := h.PDF(ctx, uid, materialConv, 1)
	if err != nil {
		t.Fatal(err)
	}

	// Same request and command does not render or upload again; changing content
	// under that request ID is refused even if both belong to this account.
	save(h, command, nil)
	command.Slots = append([]MaterialVersionSlot(nil), slots...)
	command.Slots[0].Name = "不同命令"
	save(h, command, model.ErrMaterialVersionConflict)
	cmd := materialVersionCommand{Save: true, Base: 1, RequestID: fmt.Sprintf("%032x", 2), Changes: []materialVersionEdit{{ID: slots[5].ID, Image: &replacement}}}
	// A failure before storage write can repeat with the same immutable PDF
	// digest, not allocate another key or version.
	objects.failure = "before"
	save(h, cmd, ErrQueryUnavailable)
	changed := save(h, cmd, nil)
	if changed.Version != 2 || !reflect.DeepEqual(changed.Slots[:5], slots[:5]) || changed.Slots[5].Image != replacement || len(objects.files) != 2 {
		t.Fatal("room edit did not preserve previous pages", changed)
	}
	verify := `import subprocess,sys,tempfile
from pathlib import Path
from PIL import Image
p=sys.stdin.buffer.read()
texts=subprocess.check_output(["pdftotext","-layout","-","-"],input=p).decode().split("\f")
assert len(texts)==9 and "方案图册" in texts[0] and "目录" in texts[1], texts
with tempfile.TemporaryDirectory() as d:
 for i,title in enumerate(["一层平面","一层大厅","一层餐厅","二层平面","二层主卧","二层次卧"]):
  if i==5 and len(sys.argv)>2: title=sys.argv[2]
  assert title in texts[i+2], texts[i+2]
  pos=str(i+3)
  subprocess.run(["pdfimages","-f",pos,"-l",pos,"-png","-",str(Path(d)/pos)],input=p,check=True)
  photos=list(Path(d).glob(pos+"-*.png"));assert len(photos)==1, photos
  with Image.open(photos[0]) as im:
   want=int(sys.argv[1]) if i==5 else i+1
   assert im.convert("RGB").getpixel((2,2))[0]==want, (i,want)
`
	verifyPDF := func(v uint32, last string, title ...string) {
		t.Helper()
		pdf, e := h.PDF(ctx, uid, materialConv, v)
		if e != nil {
			t.Fatal(e)
		}
		cmd := exec.Command(python, append([]string{"-I", "-B", "-c", verify, last}, title...)...)
		cmd.Stdin = bytes.NewReader(pdf)
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("v%d PDF read back: %v / %s", v, e, out)
		}
	}
	originalFixtureRoom := f.objects[ids[1]]
	verifyPDF(1, "6")
	verifyPDF(2, "201")

	for i := 3; i <= 7; i++ {
		cmd.Base = uint32(i - 1)
		cmd.RequestID = fmt.Sprintf("%032x", i)
		title := fmt.Sprintf("二层次卧第%d稿", i)
		cmd.Changes = []materialVersionEdit{{ID: slots[5].ID, Name: &title}}
		v := save(h, cmd, nil)
		if v.Version != uint32(i) {
			t.Fatal(v.Version)
		}
	}
	cmd.Base = 5
	cmd.RequestID = fmt.Sprintf("%032x", 9)
	cmd.Changes[0].Name = stringPointer("禁止旧基线")
	save(h, cmd, model.ErrMaterialVersionStale)
	if r, err := repo.ByRequest(ctx, uid, materialConv, cmd.RequestID); err != nil || r != nil {
		t.Fatal("stale command unexpectedly reserved", r, err)
	}
	originalCommand := materialVersionCommand{Save: true, RequestID: fmt.Sprintf("%032x", 1), Slots: slots}
	if replayed := save(h, originalCommand, nil); replayed.Version != 1 {
		t.Fatal("an existing same-ID result did not return V1", replayed)
	}
	// Neither a restart nor the failed latest model run hides saved versions.
	readOnly := NewMaterialHistory(repo, NewMaterialChecker(f, nil, nil), objects, auth, bytes.Repeat([]byte{10}, 32), 32, 64<<20, false)
	p, err := readOnly.List(ctx, uid, materialConv, "")
	if err != nil || len(p.Versions) != 6 || p.Versions[0].Version != 7 || p.NextCursor == "" {
		t.Fatal(p, err)
	}
	p2, err := readOnly.List(ctx, uid, materialConv, p.NextCursor)
	if err != nil || len(p2.Versions) != 1 || p2.Versions[0].Version != 1 || p2.NextCursor != "" {
		t.Fatal(p2, err)
	}
	v7, err := readOnly.Detail(ctx, uid, materialConv, 7)
	if err != nil || v7.Slots[5].Name != "二层次卧第7稿" || v7.Slots[5].Image != replacement {
		t.Fatal(v7, err)
	}
	if _, err := readOnly.List(ctx, 2, stranger, p.NextCursor); !errors.Is(err, model.ErrAgentRunInvalid) {
		t.Fatal("cursor foreign scope", err)
	}
	if _, err := readOnly.Detail(ctx, 2, materialConv, 1); !errors.Is(err, model.ErrAgentRunNotFound) {
		t.Fatal("foreign archive metadata", err)
	}
	if _, err := readOnly.PDF(ctx, 2, materialConv, 1); !errors.Is(err, model.ErrAgentRunNotFound) {
		t.Fatal("foreign PDF", err)
	}
	pdf, err := readOnly.PDF(ctx, uid, materialConv, 1)
	if err != nil || !bytes.Equal(first, pdf) {
		t.Fatal("history bytes changed", err)
	}
	verifyPDF(7, "201", "二层次卧第7稿")
	delete(f.objects, ids[1])
	if v, err := readOnly.Detail(ctx, uid, materialConv, 1); err != nil || v.SourceStatus != "needs_review" || len(v.Slots) != 0 {
		t.Fatal("withdrawn source exposed references", v, err)
	}
	if b, err := readOnly.PDF(ctx, uid, materialConv, 1); !errors.Is(err, ErrMaterialArchiveSource) || len(b) != 0 {
		t.Fatal("withdrawn source exposed archived bytes", err)
	}
	// Restore this synthetic fixture only for the independent account proof.
	f.objects[ids[1]] = originalFixtureRoom
	objects.afterRead = func() { eligible = false }
	if b, e := readOnly.PDF(ctx, uid, materialConv, 7); !errors.Is(e, model.ErrAgentRunNotFound) || len(b) > 0 {
		t.Fatal("revoked async read released bytes", e)
	}
	eligible = true
	objects.afterRead = nil
	save(readOnly, cmd, model.ErrAgentRunNotFound)
	if _, err := db.Exec("UPDATE agent_conversations SET status='archived' WHERE conversation_no=?", materialConv); err != nil {
		t.Fatal(err)
	}
	if _, err := readOnly.PDF(ctx, uid, materialConv, 1); !errors.Is(err, model.ErrAgentRunNotFound) {
		t.Fatal("archived conversation scope", err)
	}
	if before != state() {
		t.Fatal("unexpected model, run, artifact or billing side effects")
	}
	t.Log("MySQL and bounded PDF: two floors, four rooms, 8 pages and image readback, unchanged V1 download, V7 with second page, lost write replies, account isolation, disabled writes")
}

type historyArchiveCompetingWriters struct {
	opened  chan struct{}
	release chan struct{}
	mu      sync.Mutex
	bytes   []byte
	key     string
}

func (f *historyArchiveCompetingWriters) Put(ctx context.Context, scope, id string, data []byte, mime string) error {
	return f.write(ctx, scope, id, data, mime, true)
}
func (f *historyArchiveCompetingWriters) PutPrivateArchive(ctx context.Context, scope, id string, data []byte, mime string) error {
	return f.write(ctx, scope, id, data, mime, false)
}
func (f *historyArchiveCompetingWriters) write(ctx context.Context, scope, id string, data []byte, mime string, deletes bool) error {
	f.mu.Lock()
	f.bytes = bytes.Clone(data)
	f.key = scope + "/" + id
	f.mu.Unlock()
	close(f.opened)
	select {
	case <-f.release:
	case <-ctx.Done():
	}
	// The former generic writer would delete accepted bytes on a later probe
	// failure. The reserved archive contract cannot do so after visible PUT.
	if deletes {
		f.mu.Lock()
		f.bytes = nil
		f.mu.Unlock()
	}
	return contentstorage.ErrUnavailable
}
func (f *historyArchiveCompetingWriters) GetPrivate(_ context.Context, scope, id string, max int64) ([]byte, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.key != scope+"/"+id || f.bytes == nil {
		return nil, "", contentstorage.ErrNotFound
	}
	if int64(len(f.bytes)) > max {
		return nil, "", contentstorage.ErrIntegrity
	}
	return bytes.Clone(f.bytes), materialHistoryMIME, nil
}

func TestMaterialHistoryConcurrentPublishMySQL(t *testing.T) {
	first := runProcessorMySQLDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ddl, err := os.ReadFile("../schema-review/agent_material_history_v1.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range strings.Split(string(ddl), ";") {
		if strings.TrimSpace(s) != "" {
			if _, err = first.ExecContext(ctx, s); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err = first.ExecContext(ctx, "INSERT INTO agent_conversations(conversation_no,user_id,status) VALUES(?,7,'active')", materialConv); err != nil {
		t.Fatal(err)
	}
	template, err := mysql.ParseDSN(os.Getenv("AGENT_MYSQL_TEST_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	if err = first.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&template.DBName); err != nil {
		t.Fatal(err)
	}
	template.ParseTime = true
	second, err := sql.Open("mysql", template.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	var connA, connB int64
	if err = first.QueryRowContext(ctx, "SELECT CONNECTION_ID()").Scan(&connA); err != nil {
		t.Fatal(err)
	}
	if err = second.QueryRowContext(ctx, "SELECT CONNECTION_ID()").Scan(&connB); err != nil || connA == connB {
		t.Fatal("not independent MySQL sessions", err)
	}
	f, rows, ids := materialSample(t)
	makeChecker := func() *MaterialChecker {
		s := NewMaterialChecker(f, f, f)
		s.preview = &materialPreview{key: bytes.Repeat([]byte{7}, 32), render: func(context.Context, string, []byte) ([]byte, error) {
			return []byte("%PDF-1.7\nsynthetic race\n%%EOF"), nil
		}}
		return s
	}
	objects := &historyArchiveCompetingWriters{opened: make(chan struct{}), release: make(chan struct{})}
	released := false
	defer func() {
		if !released {
			close(objects.release)
		}
	}()
	auth := func(context.Context, int64) bool { return true }
	a := NewMaterialHistory(model.NewMaterialHistoryModel(first), makeChecker(), objects, auth, bytes.Repeat([]byte{4}, 32), 30, 64<<20, true)
	b := NewMaterialHistory(model.NewMaterialHistoryModel(second), makeChecker(), objects, auth, bytes.Repeat([]byte{4}, 32), 30, 64<<20, true)
	raw, err := json.Marshal(materialVersionCommand{Save: true, RequestID: strings.Repeat("f", 32), Slots: []MaterialVersionSlot{{ID: rows[0]["slot_id"], Kind: "floor_plan", Name: "一层", Image: ids[0]}}})
	if err != nil {
		t.Fatal(err)
	}
	writer := make(chan error, 1)
	go func() { _, err := a.Save(ctx, 7, materialConv, raw); writer <- err }()
	select {
	case <-objects.opened:
	case err := <-writer:
		t.Fatal("writer never accepted private object", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	page, err := b.List(ctx, 7, materialConv, "")
	if err != nil || len(page.Versions) != 0 {
		t.Fatal("visible PUT prematurely published", page, err)
	}
	uploaded, err := b.Save(ctx, 7, materialConv, raw)
	if err != nil || uploaded.Version != 1 {
		t.Fatal("other instance could not validate same exact bytes", uploaded, err)
	}
	close(objects.release)
	released = true
	if err := <-writer; !errors.Is(err, ErrQueryUnavailable) {
		t.Fatal("fixture did not have uncertain writer", err)
	}
	doc, err := b.PDF(ctx, 7, materialConv, uploaded.Version)
	if err != nil || !bytes.Contains(doc, []byte("synthetic race")) {
		t.Fatal("READY survived but the old writer's failure deleted its PDF", err)
	}
	if page, err := a.List(ctx, 7, materialConv, ""); err != nil || len(page.Versions) != 1 || page.Versions[0].Version != 1 {
		t.Fatal("should be one durable version", page, err)
	}
}

func TestMaterialHistorySourceWithdrawalMySQL(t *testing.T) {
	db := runProcessorMySQLDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	ddl, err := os.ReadFile("../schema-review/agent_material_history_v1.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range strings.Split(string(ddl), ";") {
		if strings.TrimSpace(q) != "" {
			if _, err := db.ExecContext(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err = model.NewOSSFileModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "INSERT INTO users(id) VALUES(7)"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "INSERT INTO agent_conversations(conversation_no,user_id,status) VALUES(?,7,'active')", materialConv); err != nil {
		t.Fatal(err)
	}
	addRun := func(id, status string) int64 {
		t.Helper()
		r, e := db.ExecContext(ctx, `INSERT INTO agent_runs(task_no,conversation_id,user_id,status,idempotency_key,user_prompt)
       SELECT ?,id,7,?,?,'合成来源' FROM agent_conversations WHERE conversation_no=?`, id, status, id, materialConv)
		if e != nil {
			t.Fatal(e)
		}
		n, e := r.LastInsertId()
		if e != nil {
			t.Fatal(e)
		}
		return n
	}
	owner := int64(7)
	originalRun := addRun("run_history_source_fixture_first", "completed")
	replacementRun := addRun("run_history_source_fixture_failed", "failed")
	if _, err = db.ExecContext(ctx, "UPDATE agent_conversations SET last_run_id=? WHERE conversation_no=?", replacementRun, materialConv); err != nil {
		t.Fatal(err)
	}
	original, _, ids := materialSample(t)
	chosen := original.objects[ids[0]]
	am := model.NewAgentAttachmentModel(db)
	entry := &model.AgentAttachmentRecord{AgentAttachment: model.AgentAttachment{AttachmentNo: ids[0], FileName: "合成原始平面.png",
		FileKind: "image", MIMEType: chosen.MIMEType, FileSize: uint64(chosen.Size), SHA256: chosen.SHA256}, ObjectKey: chosen.ObjectKey}
	if err = am.Reserve(ctx, owner, materialConv, entry, 1<<20); err != nil {
		t.Fatal(err)
	}
	if err = am.MarkReady(ctx, owner, entry.AttachmentNo); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "UPDATE agent_attachments SET run_id=? WHERE attachment_no=? AND user_id=7", originalRun, entry.AttachmentNo); err != nil {
		t.Fatal(err)
	}
	checker := NewMaterialChecker(model.NewAgentQueryModel(db), original, original)
	checker.preview = &materialPreview{key: bytes.Repeat([]byte{7}, 32), render: func(context.Context, string, []byte) ([]byte, error) {
		return []byte("%PDF-1.7\n synthetic retained bytes \n%%EOF"), nil
	}}
	store := &testPrivateMaterialObjects{files: map[string][]byte{}}
	h := NewMaterialHistory(model.NewMaterialHistoryModel(db), checker, store, func(context.Context, int64) bool { return true }, bytes.Repeat([]byte{9}, 32), 30, 64<<20, true)
	raw, _ := json.Marshal(materialVersionCommand{Save: true, RequestID: strings.Repeat("e", 32),
		Slots: []MaterialVersionSlot{{ID: "floor1", Kind: "floor_plan", Name: "一层", Image: entry.AttachmentNo}}})
	v, err := h.Save(ctx, owner, materialConv, raw)
	if err != nil || v.Version != 1 || v.SourceStatus != "verified" {
		t.Fatal("first store", v, err)
	}
	reads := original.calls
	if pdf, err := h.PDF(ctx, owner, materialConv, 1); err != nil || len(pdf) == 0 {
		t.Fatal("an unrelated latest failed run hid a legitimately owned older source", err)
	}
	if original.calls != reads {
		t.Fatal("archive read downloaded originals")
	}
	store.afterRead = func() {
		// Real MySQL owner withdrawal takes place while the frozen object is
		// being read, after the first authorization but before bytes can leave.
		if _, err := db.ExecContext(ctx, "UPDATE agent_attachments SET deleted_at=NOW(3) WHERE attachment_no=? AND user_id=7", entry.AttachmentNo); err != nil {
			t.Fatal(err)
		}
	}
	if pdf, err := h.PDF(ctx, owner, materialConv, 1); !errors.Is(err, ErrMaterialArchiveSource) || len(pdf) != 0 {
		t.Fatal("withdrawn while streaming exposed bytes", err)
	}
	store.afterRead = func() { t.Fatal("withdrawn source reached private object store on a fresh download") }
	if pdf, err := h.PDF(ctx, owner, materialConv, 1); !errors.Is(err, ErrMaterialArchiveSource) || len(pdf) != 0 {
		t.Fatal("previously withdrawn exposed PDF", err)
	}
	for _, replay := range []bool{false, true} {
		var detail MaterialVersionView
		var err error
		if replay {
			detail, err = h.Save(ctx, owner, materialConv, raw)
		} else {
			detail, err = h.Detail(ctx, owner, materialConv, 1)
		}
		encoded, _ := json.Marshal(detail)
		if err != nil || detail.SourceStatus != "needs_review" || detail.Version != 1 || len(detail.Slots) != 0 ||
			bytes.Contains(encoded, []byte(entry.AttachmentNo)) || bytes.Contains(encoded, []byte(chosen.ObjectKey)) {
			t.Fatal("unsafe metadata after withdrawal", detail, err)
		}
	}
	page, err := h.List(ctx, owner, materialConv, "")
	if err != nil || len(page.Versions) != 1 || page.Versions[0].Version != 1 || page.Versions[0].SourceStatus != "verify_on_open" {
		t.Fatal("safe version history omitted", page, err)
	}
	if reads != original.calls || len(store.files) != 1 || store.putAttempts != 1 {
		t.Fatal("withdrawal mutated storage or downloaded original")
	}
}

func TestMaterialHistoryArchiveMetadataFingerprint(t *testing.T) {
	f, _, ids := materialSample(t)
	h := &MaterialHistory{checker: NewMaterialChecker(f, nil, nil)}
	ctx := context.Background()
	selected := []MaterialVersionSlot{{ID: "f", Kind: "floor_plan", Name: "一层", Image: ids[0]}}
	manifest, err := json.Marshal(selected)
	if err != nil {
		t.Fatal(err)
	}
	exact, _, _, err := h.sources(ctx, 7, materialConv, selected)
	if err != nil {
		t.Fatal(err)
	}
	r := model.MaterialVersionRecord{SourceSHA: exact, Manifest: manifest}
	if !h.archiveSourcesMatch(ctx, 7, materialConv, r) {
		t.Fatal("legitimate older sources rejected")
	}
	if h.archiveSourcesMatch(ctx, 2, materialConv, r) {
		t.Fatal("another owner could verify the source")
	}
	o := f.objects[ids[0]]
	o.Revision++
	f.objects[ids[0]] = o
	if h.archiveSourcesMatch(ctx, 7, materialConv, r) {
		t.Fatal("replacement masqueraded as frozen source")
	}
	delete(f.objects, ids[0])
	if h.archiveSourcesMatch(ctx, 7, materialConv, r) {
		t.Fatal("withdrawn original verified")
	}
	if f.calls != 0 {
		t.Fatal("archive source gate attempted to read original image bytes")
	}
}
