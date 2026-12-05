package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

var (
	ErrProposalPDFInvalid = errors.New("proposal pdf: invalid argument")
	ErrProposalPDFProcess = errors.New("proposal pdf: renderer failed")
	ErrProposalPDFTimeout = errors.New("proposal pdf: renderer timed out")
	ErrProposalPDFIO      = errors.New("proposal pdf: file operation failed")
	ErrProposalPDFOutput  = errors.New("proposal pdf: invalid output")
)

// ProposalPDFConfig pins the server-side renderer. Empty paths disable the
// tool; nothing is inferred from user input.
type ProposalPDFConfig struct {
	PythonPath string
	ScriptPath string
	FontDir    string
	AssetRoot  string
	Timeout    time.Duration
}

// ProposalPDFRenderer runs designproposalpdf/render.py on a validated
// snapshot. It owns its temporary directory and never exposes file paths.
type ProposalPDFRenderer struct {
	config ProposalPDFConfig
	runner func(ctx context.Context, dir, python string, args ...string) ([]byte, error)
}

func NewProposalPDFRenderer(config ProposalPDFConfig) (*ProposalPDFRenderer, error) {
	if !filepath.IsAbs(config.PythonPath) || !filepath.IsAbs(config.ScriptPath) ||
		(config.FontDir != "" && !filepath.IsAbs(config.FontDir)) || (config.AssetRoot != "" && !filepath.IsAbs(config.AssetRoot)) {
		return nil, ErrProposalPDFInvalid
	}
	if config.Timeout <= 0 || config.Timeout > 5*time.Minute {
		config.Timeout = 2 * time.Minute
	}
	return &ProposalPDFRenderer{config: config, runner: runProposalCommand}, nil
}

func runProposalCommand(ctx context.Context, dir, python string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, python, args...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	err := cmd.Run()
	return out.Bytes(), err
}

// Render writes the snapshot to a private temp dir, invokes the renderer and
// returns the PDF bytes. Assets referenced by the snapshot must already be
// files under AssetRoot; this method does not read object storage.
func (r *ProposalPDFRenderer) Render(ctx context.Context, snapshot []byte, mode string) ([]byte, error) {
	if r == nil || ctx == nil || len(snapshot) == 0 || len(snapshot) > 8<<20 || !json.Valid(snapshot) || mode != proposalRenderMode {
		return nil, ErrProposalPDFInvalid
	}
	dir, err := os.MkdirTemp("", "agent-proposal-")
	if err != nil {
		return nil, ErrProposalPDFIO
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			log.Printf("[proposal-pdf] warn: temporary-file cleanup failed")
		}
	}()
	input := filepath.Join(dir, "input.json")
	output := filepath.Join(dir, "result.pdf")
	if err := os.WriteFile(input, snapshot, 0o600); err != nil {
		return nil, ErrProposalPDFIO
	}
	ctx, cancel := context.WithTimeout(ctx, r.config.Timeout)
	defer cancel()
	args := []string{r.config.ScriptPath, "--input", input, "--output", output}
	if r.config.FontDir != "" {
		args = append(args, "--font-dir", r.config.FontDir)
	}
	if r.config.AssetRoot != "" {
		args = append(args, "--asset-root", r.config.AssetRoot)
	}
	_, err = r.runner(ctx, dir, r.config.PythonPath, args...)
	switch {
	case err == nil:
	case ctx.Err() == context.DeadlineExceeded:
		return nil, ErrProposalPDFTimeout
	case errors.Is(err, context.Canceled):
		return nil, err
	default:
		return nil, ErrProposalPDFProcess
	}
	data, err := readProposalPDF(output)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func readProposalPDF(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, ErrProposalPDFOutput
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 8 || info.Size() > 64<<20 {
		return nil, ErrProposalPDFOutput
	}
	data, err := io.ReadAll(io.LimitReader(file, 64<<20))
	if err != nil || !bytes.HasPrefix(data, []byte("%PDF-")) {
		return nil, ErrProposalPDFOutput
	}
	return data, nil
}
