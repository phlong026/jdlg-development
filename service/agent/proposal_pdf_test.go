package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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
