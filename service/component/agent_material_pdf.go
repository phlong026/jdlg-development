package component

import (
	"context"
	"errors"
	"os/exec"
	"time"
)

// The preview shares report's private workspace, bounded PDF reader and
// deadline. No credentials, inherited modules, shell or user-supplied paths.
// MaterialPreviewTextError contains only a 1-based input slot and allowlisted
// field, never the rendered label, original text or an unsupported character.
type MaterialPreviewTextError struct {
	Slot  int
	Field string
}

func (*MaterialPreviewTextError) Error() string { return "material preview: unsupported text" }

type materialPDFRunner struct {
	root      string
	textIssue *MaterialPreviewTextError
}

func (r materialPDFRunner) Run(ctx context.Context, executable string, args ...string) error {
	limits := []string{"--as=671088640", "--cpu=15", "--fsize=12582912", "--nofile=64", "--core=0", "--", executable, "-I", "-B"}
	cmd := exec.CommandContext(ctx, "/usr/bin/prlimit", append(limits, args...)...)
	cmd.Dir = r.root
	cmd.Env = []string{"LANG=C.UTF-8", "HOME=" + r.root, "TMPDIR=" + r.root}
	err := cmd.Run()
	var process *exec.ExitError
	// agent_materials.py emits these codes only on its pre-render glyph check.
	if ctx.Err() == nil && r.textIssue != nil && errors.As(err, &process) {
		code := process.ExitCode()
		if code >= 80 && code <= 103 {
			r.textIssue.Slot = (code-80)/2 + 1
			r.textIssue.Field = "title"
			if code%2 == 1 {
				r.textIssue.Field = "note"
			}
		}
	}
	return err
}

func RenderMaterialPreview(ctx context.Context, cfg ReportPDFConfig, manifest []byte, pages int) ([]byte, error) {
	if !absolutePath(cfg.AssetRoot) || pages < 3 || pages > 14 {
		return nil, ErrReportPDFInvalidArgument
	}
	cfg.Timeout = 18 * time.Second
	issue := &MaterialPreviewTextError{}
	renderer, err := newReportPDFRenderer(cfg, materialPDFRunner{root: cfg.AssetRoot, textIssue: issue})
	if err != nil {
		return nil, err
	}
	pdf, err := renderer.Render(ctx, manifest, ReportPDFModePreview)
	if err != nil {
		if errors.Is(err, ErrReportPDFProcess) && issue.Slot > 0 && issue.Slot <= pages-2 {
			return nil, issue
		}
		return nil, err
	}
	if len(pdf) > 12<<20 {
		return nil, ErrReportPDFTooLarge
	}
	sizes, err := NewConstrainedPDFRenderer().PageSizes(ctx, pdf)
	if err != nil || len(sizes) != pages {
		return nil, ErrReportPDFInvalidOutput
	}
	return pdf, nil
}
