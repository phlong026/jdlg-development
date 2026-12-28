package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func rendererSnapshot(t *testing.T) []byte {
	t.Helper()
	raw, err := json.Marshal(proposalSnapshot{
		Title:    "方案",
		Sections: []proposalSection{{Kind: "design_note", Title: "说明", Content: "正文"}},
		Pages:    []proposalPage{{Title: "客厅", Image: "room1", ArtifactID: "art_11111111111111111111111111111111"}},
		Assets:   map[string]map[string]string{"room1": {"path": "/tmp/room1.png"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func rendererWithReceipt(t *testing.T, mutate func(*proposalPDFReceipt), output []byte) *ProposalPDFRenderer {
	t.Helper()
	r, err := NewProposalPDFRenderer(ProposalPDFConfig{PythonPath: "/usr/bin/python3", ScriptPath: "/tmp/render.py", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	r.runner = func(_ context.Context, dir, _ string, _ ...string) ([]byte, error) {
		if err := os.WriteFile(filepath.Join(dir, "result.pdf"), output, 0o600); err != nil {
			return nil, err
		}
		sum := sha256.Sum256(output)
		receipt := proposalPDFReceipt{Status: "passed", SHA256: hex.EncodeToString(sum[:]), Pages: 2, CheckedPages: 2, Sections: 1, Images: 1, Materials: 0, Attempts: 1, Adjustments: []string{}}
		if mutate != nil {
			mutate(&receipt)
		}
		return json.Marshal(receipt)
	}
	return r
}

func TestProposalPDFRendererAcceptsMatchingQualityReceipt(t *testing.T) {
	pdf := []byte("%PDF-1.4 verified content")
	r := rendererWithReceipt(t, nil, pdf)
	got, err := r.Render(context.Background(), rendererSnapshot(t), proposalRenderMode)
	if err != nil || string(got) != string(pdf) {
		t.Fatalf("verified PDF rejected: %q %v", got, err)
	}
}

func TestProposalPDFRendererRejectsMismatchedQualityReceipt(t *testing.T) {
	pdf := []byte("%PDF-1.4 verified content")
	for name, mutate := range map[string]func(*proposalPDFReceipt){
		"status":         func(r *proposalPDFReceipt) { r.Status = "failed" },
		"hash":           func(r *proposalPDFReceipt) { r.SHA256 = string(make([]byte, 64)) },
		"unchecked_page": func(r *proposalPDFReceipt) { r.CheckedPages-- },
		"zero_pages":     func(r *proposalPDFReceipt) { r.Pages = 0; r.CheckedPages = 0 },
		"sections":       func(r *proposalPDFReceipt) { r.Sections++ },
		"images":         func(r *proposalPDFReceipt) { r.Images-- },
	} {
		t.Run(name, func(t *testing.T) {
			r := rendererWithReceipt(t, mutate, pdf)
			if _, err := r.Render(context.Background(), rendererSnapshot(t), proposalRenderMode); !errors.Is(err, ErrProposalPDFOutput) {
				t.Fatalf("bad receipt accepted: %v", err)
			}
		})
	}
}

func TestProposalPDFRendererRejectsMissingOrExtraReceiptData(t *testing.T) {
	for name, raw := range map[string][]byte{
		"missing":       nil,
		"missing_field": []byte(`{"status":"passed","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","pages":1,"checked_pages":1,"sections":1,"materials":0,"images":1,"attempts":1}`),
		"extra":         []byte(`{"status":"passed","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","pages":1,"checked_pages":1,"sections":1,"materials":0,"images":1,"attempts":1,"adjustments":[],"path":"private"}`),
	} {
		t.Run(name, func(t *testing.T) {
			r, err := NewProposalPDFRenderer(ProposalPDFConfig{PythonPath: "/usr/bin/python3", ScriptPath: "/tmp/render.py", Timeout: time.Second})
			if err != nil {
				t.Fatal(err)
			}
			r.runner = func(_ context.Context, dir, _ string, _ ...string) ([]byte, error) {
				if err := os.WriteFile(filepath.Join(dir, "result.pdf"), []byte("%PDF-1.4 output"), 0o600); err != nil {
					return nil, err
				}
				return raw, nil
			}
			if _, err := r.Render(context.Background(), rendererSnapshot(t), proposalRenderMode); !errors.Is(err, ErrProposalPDFOutput) {
				t.Fatalf("%s receipt accepted: %v", name, err)
			}
		})
	}
}

func TestProposalPDFRendererPassesResolvedPDFToPPMToEveryRender(t *testing.T) {
	pdf := []byte("%PDF-1.4 verified content")
	r := rendererWithReceipt(t, nil, pdf)
	r.config.PDFToPPM = "/absolute/bin/pdftoppm"
	base := r.runner
	r.runner = func(ctx context.Context, dir, python string, args ...string) ([]byte, error) {
		found := false
		for i := range args {
			if args[i] == "--pdftoppm" && i+1 < len(args) && args[i+1] == r.config.PDFToPPM {
				found = true
			}
		}
		if !found {
			t.Fatalf("render command omitted verified pdftoppm: %v", args)
		}
		return base(ctx, dir, python, args...)
	}
	if _, err := r.Render(context.Background(), rendererSnapshot(t), proposalRenderMode); err != nil {
		t.Fatal(err)
	}
}

func TestProposalPDFRendererRejectsInvalidConfiguredPDFToPPM(t *testing.T) {
	dir := t.TempDir()
	nonExecutable := filepath.Join(dir, "pdftoppm")
	if err := os.WriteFile(nonExecutable, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, binary := range map[string]string{
		"relative":       "pdftoppm",
		"non_executable": nonExecutable,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewProposalPDFRenderer(ProposalPDFConfig{
				PythonPath: "/usr/bin/python3", ScriptPath: "/tmp/render.py", PDFToPPM: binary,
			})
			if !errors.Is(err, ErrProposalPDFInvalid) {
				t.Fatalf("invalid pdftoppm accepted: %v", err)
			}
		})
	}
}

// Exercise the Python/Go failure boundary even when the outer process still
// has time left. No timeout may be mistaken for a publishable PDF.
func TestProposalRasterizerTimeoutIsDistinctFromBadInput(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("requires python3")
	}
	dir := t.TempDir()
	worker := filepath.Join(dir, "renderer.py")
	script, err := filepath.Abs("../designproposalpdf/render.py")
	if err != nil {
		t.Fatal(err)
	}
	program := `import runpy, subprocess, sys
from pathlib import Path
path = ` + strconv.Quote(script) + `
sys.path.insert(0, str(Path(path).parent))
def timeout(*args, **kwargs):
    raise subprocess.TimeoutExpired("pdftoppm", 50)
subprocess.run=timeout
runpy.run_path(path, run_name="__main__")
`
	if err := os.WriteFile(worker, []byte(program), 0600); err != nil {
		t.Fatal(err)
	}
	raster, err := exec.LookPath("pdftoppm")
	if err != nil {
		t.Skip("requires pdftoppm")
	}
	cfg := ProposalPDFConfig{PythonPath: python, ScriptPath: worker, PDFToPPM: raster, Timeout: time.Minute}
	if err := CheckProposalPDFRuntime(context.Background(), cfg); !errors.Is(err, ErrProposalPDFTimeout) {
		t.Fatalf("startup probe returned %v, want rasterizer timeout", err)
	}
	renderer, err := NewProposalPDFRenderer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := []byte(`{"title":"方案","sections":[{"kind":"design_note","title":"说明","content":"正文"}],"pages":[],"assets":{}}`)
	if data, err := renderer.Render(context.Background(), snapshot, proposalRenderMode); !errors.Is(err, ErrProposalPDFTimeout) || len(data) > 0 {
		t.Fatalf("got %d bytes, %v, want timeout without output", len(data), err)
	}
	if _, err := renderer.Render(context.Background(), []byte("{}"), proposalRenderMode); !errors.Is(err, ErrProposalPDFProcess) {
		t.Fatalf("invalid payload classified as %v", err)
	}
}

func TestProposalDirectPopplerAndPageTimeout(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(root, "bin/override/pdftoppm")
	config := filepath.Join(root, "native/poppler/poppler/etc/fonts/fonts.conf")
	for _, file := range []string{config, filepath.Join(root, "native/poppler/poppler/bin/pdftoppm"), binary} {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Capture only these two settings, never the process environment.
	probe := "#!/bin/sh\nprintf '%s\\n%s' \"$FONTCONFIG_FILE\" \"$FONTCONFIG_PATH\" > \"$TEST_FONT_CAPTURE\"\n"
	if err := os.WriteFile(binary, []byte(probe), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(binary, 0700); err != nil {
		t.Fatal(err)
	}
	capture := filepath.Join(root, "observed")
	t.Setenv("TEST_FONT_CAPTURE", capture)
	t.Setenv("AGENT_PROPOSAL_PYTHON", filepath.Join(root, "absent"))
	for _, name := range []string{"FONTCONFIG_SYSROOT", "FONTCONFIG_PATH", "FONTCONFIG_FILE"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	for _, explicit := range []bool{false, true} {
		want := config + "\n" + filepath.Dir(config)
		if explicit {
			t.Setenv("FONTCONFIG_FILE", "/chosen")
			want = "/chosen\n"
		}
		(&ProposalPublisher{PDFToPPM: binary}).firstPage(context.Background(), analysisPDF("Cover"))
		data, err := os.ReadFile(capture)
		if err != nil || string(data) != want {
			t.Errorf("direct cover process used unexpected font settings, explicit=%v err=%v got=%q want=%q", explicit, err, data, want)
		}
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "deadline")
	if err := os.WriteFile(script, []byte("exit 124\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, page := range []int{0, 1} {
		_, err = pageBookRenderer(ProposalPDFConfig{PythonPath: sh}, script)(context.Background(), root, page, 2)
		if !errors.Is(err, ErrProposalPDFTimeout) {
			t.Errorf("page=%d returned %v", page, err)
		}
	}
}
