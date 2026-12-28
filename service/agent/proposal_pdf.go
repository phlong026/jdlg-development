package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
	PDFToPPM   string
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

type proposalPDFReceipt struct {
	Status       string   `json:"status"`
	SHA256       string   `json:"sha256"`
	Pages        int      `json:"pages"`
	CheckedPages int      `json:"checked_pages"`
	Sections     int      `json:"sections"`
	Materials    int      `json:"materials"`
	Images       int      `json:"images"`
	Attempts     int      `json:"attempts"`
	Adjustments  []string `json:"adjustments"`
}

func NewProposalPDFRenderer(config ProposalPDFConfig) (*ProposalPDFRenderer, error) {
	if !filepath.IsAbs(config.PythonPath) || !filepath.IsAbs(config.ScriptPath) ||
		(config.PDFToPPM != "" && !proposalCommandExecutable(config.PDFToPPM)) ||
		(config.FontDir != "" && !filepath.IsAbs(config.FontDir)) || (config.AssetRoot != "" && !filepath.IsAbs(config.AssetRoot)) {
		return nil, ErrProposalPDFInvalid
	}
	if config.Timeout <= 0 || config.Timeout > 5*time.Minute {
		config.Timeout = 2 * time.Minute
	}
	return &ProposalPDFRenderer{config: config, runner: runProposalCommand}, nil
}

func proposalCommandExecutable(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

// CheckProposalPDFRuntime proves all renderer dependencies once at startup.
// Render then reuses the verified binaries instead of probing every document.
func CheckProposalPDFRuntime(ctx context.Context, config ProposalPDFConfig) error {
	return checkPDFRuntime(ctx, config, "--check-runtime")
}

func CheckReportPDFRuntime(ctx context.Context, config ProposalPDFConfig) error {
	return checkPDFRuntime(ctx, config, "--check-report-runtime")
}

func checkPDFRuntime(ctx context.Context, config ProposalPDFConfig, probe string) error {
	if ctx == nil || !proposalCommandExecutable(config.PythonPath) ||
		!proposalCommandExecutable(config.PDFToPPM) || !filepath.IsAbs(config.ScriptPath) {
		return ErrProposalPDFInvalid
	}
	timeout := config.Timeout
	if timeout <= 0 || timeout > 30*time.Second {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := []string{config.ScriptPath, probe, "--pdftoppm", config.PDFToPPM}
	if config.FontDir != "" {
		args = append(args, "--font-dir", config.FontDir)
	}
	out, err := runProposalCommand(ctx, "", config.PythonPath, args...)
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if ctx.Err() == context.DeadlineExceeded || errors.Is(err, ErrProposalPDFTimeout) {
		return ErrProposalPDFTimeout
	}
	if err != nil || string(bytes.TrimSpace(out)) != "ready" {
		return ErrProposalPDFProcess
	}
	return nil
}

func newProposalCommand(ctx context.Context, binary string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, binary, args...)
	isolateProposalProcess(cmd)
	// Bound pipe draining if a detached child survives its launcher. Never
	// accept incomplete output as a successful runtime check.
	cmd.WaitDelay = 200 * time.Millisecond
	return cmd
}

func runProposalCommand(ctx context.Context, dir, python string, args ...string) ([]byte, error) {
	cmd := newProposalCommand(ctx, python, args...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	err := cmd.Run()
	// A killed launcher normally reports an ExitError instead of the reason
	// for cancellation. Never accept partial output from a canceled command.
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// render.py reports the inner Poppler deadline separately from PDF validation.
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 124 {
		return nil, ErrProposalPDFTimeout
	}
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
	if r.config.PDFToPPM != "" {
		args = append(args, "--pdftoppm", r.config.PDFToPPM)
	}
	if r.config.FontDir != "" {
		args = append(args, "--font-dir", r.config.FontDir)
	}
	if r.config.AssetRoot != "" {
		args = append(args, "--asset-root", r.config.AssetRoot)
	}
	receiptData, err := r.runner(ctx, dir, r.config.PythonPath, args...)
	switch {
	case ctx.Err() == context.Canceled || errors.Is(err, context.Canceled):
		return nil, context.Canceled
	case ctx.Err() == context.DeadlineExceeded || errors.Is(err, ErrProposalPDFTimeout):
		return nil, ErrProposalPDFTimeout
	case err != nil:
		return nil, ErrProposalPDFProcess
	}
	data, err := readProposalPDF(output)
	if err != nil {
		return nil, err
	}
	if err := validateProposalPDFReceipt(snapshot, data, receiptData); err != nil {
		return nil, err
	}
	return data, nil
}

func validateProposalPDFReceipt(snapshot, pdf, raw []byte) error {
	if len(raw) == 0 || len(raw) > 64<<10 {
		return ErrProposalPDFOutput
	}
	var expected struct {
		Comparison bool              `json:"comparison"`
		Sections   []json.RawMessage `json:"sections"`
		Pages      []struct {
			Image string `json:"image"`
		} `json:"pages"`
	}
	if err := json.Unmarshal(snapshot, &expected); err != nil {
		return ErrProposalPDFInvalid
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || len(fields) != 9 {
		return ErrProposalPDFOutput
	}
	for _, name := range []string{"status", "sha256", "pages", "checked_pages", "sections", "materials", "images", "attempts", "adjustments"} {
		if _, ok := fields[name]; !ok {
			return ErrProposalPDFOutput
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var receipt proposalPDFReceipt
	if err := decoder.Decode(&receipt); err != nil {
		return ErrProposalPDFOutput
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return ErrProposalPDFOutput
	}
	images := 0
	for _, page := range expected.Pages {
		if page.Image != "" {
			images++
		}
	}
	sum := sha256.Sum256(pdf)
	wantHash := fmt.Sprintf("%x", sum[:])
	if receipt.Status != "passed" || receipt.SHA256 != wantHash ||
		receipt.Pages <= 0 || receipt.Pages > 256 || receipt.CheckedPages != receipt.Pages ||
		receipt.Sections != len(expected.Sections) || receipt.Images != images || receipt.Materials < 0 ||
		expected.Comparison && (images == 0 || images != len(expected.Pages) || receipt.Pages != images+1) ||
		receipt.Attempts <= 0 || receipt.Attempts > 3 || receipt.Adjustments == nil {
		return ErrProposalPDFOutput
	}
	for _, adjustment := range receipt.Adjustments {
		if strings.TrimSpace(adjustment) == "" || len(adjustment) > 64 {
			return ErrProposalPDFOutput
		}
	}
	return nil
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

// Match designproposalpdf.preflight for direct archived-page and cover renders.
// A relocated distribution can have launchers at any of these three levels.
// Never change the parent environment or override an operator's font settings.
func proposalPoppler(ctx context.Context, binary string, args ...string) *exec.Cmd {
	cmd := newProposalCommand(ctx, binary, args...)
	for _, name := range []string{"FONTCONFIG_FILE", "FONTCONFIG_PATH", "FONTCONFIG_SYSROOT"} {
		if _, ok := os.LookupEnv(name); ok {
			return cmd
		}
	}
	file, err := filepath.EvalSymlinks(binary)
	if err != nil {
		return cmd
	}
	directory := filepath.Dir(file)
	var root string
	switch {
	case strings.HasSuffix(directory, "/bin/override"):
		root = filepath.Join(directory, "../../native/poppler/poppler")
	case strings.HasSuffix(directory, "/native/poppler/bin"):
		root = filepath.Join(directory, "../poppler")
	case strings.HasSuffix(directory, "/poppler/poppler/bin"):
		root = filepath.Dir(directory)
	default:
		return cmd
	}
	config := filepath.Join(root, "etc/fonts/fonts.conf")
	for _, path := range []string{config, filepath.Join(root, "bin/pdftoppm")} {
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			return cmd
		}
	}
	cmd.Env = append(cmd.Environ(), "FONTCONFIG_FILE="+config, "FONTCONFIG_PATH="+filepath.Dir(config))
	return cmd
}
