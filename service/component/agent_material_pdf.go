package component

import (
	"context"
	"os/exec"
	"time"
)

// The preview shares report's private workspace, bounded PDF reader and
// deadline. No credentials, inherited modules, shell or user-supplied paths.
type materialPDFRunner struct{ root string }

func (r materialPDFRunner) Run(ctx context.Context, executable string, args ...string) error {
	limits := []string{"--as=671088640", "--cpu=15", "--fsize=12582912", "--nofile=64", "--core=0", "--", executable, "-I", "-B"}
	cmd := exec.CommandContext(ctx, "/usr/bin/prlimit", append(limits, args...)...)
	cmd.Dir = r.root
	cmd.Env = []string{"LANG=C.UTF-8", "HOME=" + r.root, "TMPDIR=" + r.root}
	return cmd.Run()
}

func RenderMaterialPreview(ctx context.Context, cfg ReportPDFConfig, manifest []byte, pages int) ([]byte, error) {
	if !absolutePath(cfg.AssetRoot) || pages < 3 || pages > 14 {
		return nil, ErrReportPDFInvalidArgument
	}
	cfg.Timeout = 18 * time.Second
	renderer, err := newReportPDFRenderer(cfg, materialPDFRunner{cfg.AssetRoot})
	if err != nil {
		return nil, err
	}
	pdf, err := renderer.Render(ctx, manifest, ReportPDFModePreview)
	if err != nil {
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
