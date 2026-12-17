package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestAgentMaterialPreviewExcludesBatchCommands(t *testing.T) {
	command := "按计划出图 0123456789abcdef0123456789abcdef room1"
	if visibleMaterialText(command, 240) || visibleMaterialText("  "+command, 240) {
		t.Fatal("internal batch revision must not be included in preview notes")
	}
	if !visibleMaterialText("根据一层平面图布置客厅", 240) {
		t.Fatal("ordinary design brief should remain available")
	}
}

func TestAgentMaterialPreviewBoundToCheck(t *testing.T) {
	ctx := context.Background()
	f, slots, ids := materialSample(t)
	checker := NewMaterialChecker(f, f, f)
	check := func() MaterialCheckResult {
		raw, _ := json.Marshal(map[string]any{"slots": slots})
		view, err := checker.Check(ctx, 7, materialConv, raw)
		if err != nil {
			t.Fatal(err)
		}
		return view
	}
	if checker.EnablePreview("", "", "", "") ||
		checker.EnablePreview("/usr/bin/false", "/usr/bin/false", "/usr/bin/false", "") ||
		checker.EnablePreview("relative", "relative", "relative", fmt.Sprintf("%064x", 12345)) {
		t.Fatal("missing credentials or relative paths must not enable the preview")
	}
	if v := check(); !v.Complete || v.PreviewTicket != "" {
		t.Fatal("disabled preview changed check")
	}
	calls := 0
	checker.preview = &materialPreview{key: bytes.Repeat([]byte{7}, 32), render: func(ctx context.Context, dir string, manifest []byte) ([]byte, error) {
		calls++
		if bytes.Contains(manifest, []byte("art_")) || bytes.Contains(manifest, []byte("att_")) || bytes.Contains(manifest, []byte("agent/")) {
			t.Fatal("private metadata leaked into rendering")
		}
		return []byte("%PDF-1.7\n%%EOF"), nil
	}}
	names := []string{"一层平面", "一层大厅", "一层餐厅", "二层平面", "二层主卧", "二层次卧"}
	ticket := check().PreviewTicket
	if ticket == "" {
		t.Fatal("missing preview binding")
	}
	request := func(user int64, conv, ticket string, want bool) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"slots": slots, "names": names, "ticket": ticket})
		pdf, err := checker.Preview(ctx, user, conv, raw)
		if want != (err == nil) || want != (len(pdf) > 0) {
			t.Fatalf("wanted success %v, got %v / %d", want, err, len(pdf))
		}
	}
	request(7, materialConv, ticket, true)
	for _, notes := range []any{true, map[string]string{"s0": "说明：附件"}, map[string]string{"s1": "INTERNAL_TOOL_PROMPT"}, map[string]string{"s1": "说明：https://example.invalid"}, map[string]string{"missing": "说明：不应显示"}} {
		body, _ := json.Marshal(map[string]any{"slots": slots, "names": names, "ticket": ticket, "notes": notes})
		if data, err := checker.Preview(ctx, 7, materialConv, body); err == nil || len(data) > 0 {
			t.Fatal("invalid note accepted")
		}
	}
	request(9, materialConv, ticket, false)
	request(7, "conv_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", ticket, false)
	request(7, materialConv, ticket+"0", false)
	raw, _ := json.Marshal(map[string]any{"slots": slots})
	rows, _ := materialSlots(raw)
	request(7, materialConv, checker.preview.ticket(7, materialConv, rows, f.objects, time.Now().Unix()-1), false)
	all, n := slots, names
	slots, names = slots[:5], names[:5]
	request(7, materialConv, ticket, false)
	slots, names = all, n
	slots[3]["type"] = "room"
	request(7, materialConv, ticket, false)
	slots[3]["type"] = "floor_plan"
	slots[1], slots[2] = slots[2], slots[1]
	request(7, materialConv, ticket, false)
	slots[1], slots[2] = slots[2], slots[1]
	for _, id := range ids {
		obj := f.objects[id]
		delete(f.objects, id)
		if check().PreviewTicket != "" {
			t.Fatal("issued ticket for missing image")
		}
		request(7, materialConv, ticket, false)
		f.objects[id] = obj
		saved := f.data[obj.ObjectKey]
		delete(f.data, obj.ObjectKey)
		request(7, materialConv, ticket, false)
		f.data[obj.ObjectKey] = saved
		obj.Revision++
		f.objects[id] = obj
		request(7, materialConv, ticket, false)
		obj.Revision--
		f.objects[id] = obj
	}
	if calls != 1 {
		t.Fatal("incomplete or changed list rendered", calls)
	}
	checker.preview.render = func(context.Context, string, []byte) ([]byte, error) {
		delete(f.objects, ids[5])
		return []byte("%PDF-1.7\n%%EOF"), nil
	}
	request(7, materialConv, ticket, false)
}

func TestAgentMaterialPreviewRealPDF(t *testing.T) {
	python := os.Getenv("AGENT_PREVIEW_TEST_PYTHON")
	font := os.Getenv("AGENT_PREVIEW_TEST_FONT")
	if python == "" || font == "" {
		t.Skip("set AGENT_PREVIEW_TEST_PYTHON and AGENT_PREVIEW_TEST_FONT for isolated renderer")
	}
	script, _ := filepath.Abs("../reportpdf/agent_materials.py")
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	f, slots, ids := materialSample(t)
	names := []string{"一层平面", "一层大厅", "一层餐厅", "二层平面", "二层主卧", "二层次卧"}
	notes := map[string]string{}
	for i, id := range ids {
		obj := f.objects[id]
		if i%3 != 0 {
			notes[slots[i]["slot_id"]] = "说明：" + names[i]
			obj.Revision = 2
		}
		img := acceptancePNG(t, byte(i+1))
		f.data[obj.ObjectKey] = img
		obj.SHA256 = fmt.Sprintf("%x", sha256.Sum256(img))
		f.objects[id] = obj
	}
	s := NewMaterialChecker(f, f, f)
	if !s.EnablePreview(python, script, font, fmt.Sprintf("%064x", 12345)) {
		t.Fatal("renderer not configured")
	}
	raw, _ := json.Marshal(map[string]any{"slots": slots})
	view, err := s.Check(context.Background(), 7, materialConv, raw)
	if err != nil || view.PreviewTicket == "" {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(map[string]any{"slots": slots, "names": names, "ticket": view.PreviewTicket, "notes": notes})
	pdf, err := s.Preview(context.Background(), 7, materialConv, raw)
	if err != nil {
		t.Fatal(err)
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Fatalf("private files not removed %v %v", left, err)
	}
	verify := `import subprocess,sys,tempfile
from pathlib import Path
from PIL import Image
binary=sys.stdin.buffer.read()
pages=subprocess.check_output(["pdftotext","-layout","-","-"],input=binary).decode().split("\f")
assert len(pages)==9 and not pages[-1].strip(),len(pages)
assert "方案图册" in pages[0] and "目录" in pages[1]
with tempfile.TemporaryDirectory() as root:
 for i,label in enumerate(["一层平面","一层大厅","一层餐厅","二层平面","二层主卧","二层次卧"]):
  text=pages[i+2]
  assert label in text and (("说明："+label in text) == (i%3!=0)),text
  assert "INTERNAL_TOOL_PROMPT" not in text
  number=str(i+3)
  subprocess.run(["pdfimages","-f",number,"-l",number,"-png","-",str(Path(root)/number)],input=binary,check=True)
  refs=list(Path(root).glob(number+"-*.png"))
  assert len(refs)==1
  with Image.open(refs[0]) as image:
   assert image.convert("RGB").getpixel((2,2))[0]==i+1
  print(number,label)
`
	cmd := exec.Command(python, "-I", "-B", "-c", verify)
	cmd.Stdin = bytes.NewReader(pdf)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, output)
	} else {
		t.Log(string(output))
	}

}
