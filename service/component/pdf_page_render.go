package component

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// The upload boundary admits PDFs up to 20 MiB; nothing larger reaches here.
	maxPDFRenderInputBytes = 20 << 20
	maxPDFRenderPNGBytes   = 32 << 20
	maxPDFRenderTextBytes  = 8 << 20
	maxPDFRenderPages      = 500
	maxPDFRenderStdout     = 64 << 10
	pdfRenderMinLongEdge   = 256
	pdfRenderMaxLongEdge   = 8192
)

var (
	ErrPDFRenderInvalid = errors.New("pdf render: invalid argument")
	ErrPDFRenderProcess = errors.New("pdf render: ghostscript failed")
	ErrPDFRenderTimeout = errors.New("pdf render: ghostscript timed out")
	ErrPDFRenderOutput  = errors.New("pdf render: unexpected ghostscript output")
	ErrPDFRenderIO      = errors.New("pdf render: temporary file operation failed")
)

// PDFPageSize is a page's box in points, the way it is rendered: already
// turned by the page's rotation, origin at the top-left corner.
type PDFPageSize struct{ Width, Height float64 }

// PDFTextSpan is one run of text on a page, in points. Ghostscript reports
// both y values on the baseline; Center gives the middle of the glyphs.
type PDFTextSpan struct {
	Text string  `json:"text"`
	X0   float64 `json:"x0"`
	Y0   float64 `json:"y0"`
	X1   float64 `json:"x1"`
	Y1   float64 `json:"y1"`
	Size float64 `json:"size"`
}

// Center is approximately the middle of the glyphs, not of the baseline.
func (s PDFTextSpan) Center() (x, y float64) {
	return (s.X0 + s.X1) / 2, s.Y0 - 0.36*s.Size
}

// PDFPageRenderer turns an uploaded PDF into page images and text layers.
type PDFPageRenderer interface {
	PageSizes(ctx context.Context, pdf []byte) ([]PDFPageSize, error)
	// RenderPage returns one page as PNG whose long edge is longEdge pixels.
	RenderPage(ctx context.Context, pdf []byte, page int, size PDFPageSize, longEdge int) (png []byte, width, height int, err error)
	TextLayer(ctx context.Context, pdf []byte, page int) ([]PDFTextSpan, error)
}

// GhostscriptPageRenderer runs the server's Ghostscript on one PDF at a time.
// Every call works in its own temporary directory, with absolute paths and
// under Ghostscript's default safe mode; the exit code decides, stderr never
// does (10.02 prints a harmless finalization message on success).
type GhostscriptPageRenderer struct {
	path    string
	timeout time.Duration
	runner  pdfRunner
}

type pdfRunner interface {
	// Run starts Ghostscript in dir with the arguments given and returns its
	// standard output. It returns when the context ends.
	Run(ctx context.Context, dir, path string, args ...string) ([]byte, error)
}

type commandPDFRunner struct{ limited bool }

// Interactive page selection runs only with the server-installed Linux tools.
// Do not inherit credentials, shell options or search paths into the renderer.
// If either binary is missing, fail just this optional action; never fall back
// to launching an unconstrained child.
func NewConstrainedPDFRenderer() *GhostscriptPageRenderer {
	return &GhostscriptPageRenderer{path: "/usr/bin/gs", timeout: 8 * time.Second, runner: commandPDFRunner{limited: true}}
}

func (r commandPDFRunner) Run(ctx context.Context, dir, path string, args ...string) ([]byte, error) {
	if r.limited {
		args = append([]string{"--as=536870912", "--fsize=33554432", "--cpu=6", "--nofile=64", "--core=0", "--", path, "-dSAFER"}, args...)
		path = "/usr/bin/prlimit"
	}
	cmd := exec.CommandContext(ctx, path, args...)
	if r.limited {
		cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "LANG=C"}
	}
	cmd.Dir = dir
	var out boundedWriter
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	// Run first, then read the buffer: evaluating out.buf.Bytes() in the
	// return expression would read it before cmd.Run() had written anything.
	err := cmd.Run()
	return out.buf.Bytes(), err
}

// boundedWriter keeps a chatty process from growing memory without limit.
type boundedWriter struct {
	buf bytes.Buffer
}

func (w *boundedWriter) Write(p []byte) (int, error) {
	if room := maxPDFRenderStdout - w.buf.Len(); room < len(p) {
		p = p[:max(0, room)]
	}
	return w.buf.Write(p)
}

func NewGhostscriptPageRenderer(path string) (*GhostscriptPageRenderer, error) {
	return newGhostscriptPageRenderer(path, commandPDFRunner{})
}

func newGhostscriptPageRenderer(path string, runner pdfRunner) (*GhostscriptPageRenderer, error) {
	if !absolutePath(path) || runner == nil {
		return nil, ErrPDFRenderInvalid
	}
	return &GhostscriptPageRenderer{path: path, timeout: 2 * time.Minute, runner: runner}, nil
}

// pdfPageSizeProgram prints, for every page, its crop box (or media box) and
// its rotation, one per line. It is appended to the PostScript that opens the
// PDF: Ghostscript's safe mode refuses relative paths here, so the absolute
// input path is granted explicitly.
const pdfPageSizeProgram = ` (r) file runpdfbegin 1 1 pdfpagecount { pdfgetpage dup /CropBox pget { == } { dup /MediaBox pget pop == } ifelse /Rotate pget { = } { (none) = } ifelse } for quit`

// pdfPostScriptString quotes a path for a PostScript string literal.
func pdfPostScriptString(path string) string {
	return strings.NewReplacer(`\`, `\\`, "(", `\(`, ")", `\)`).Replace(path)
}

// withInput places the PDF in a private temporary directory for one call and
// removes the directory afterwards, whatever happened.
func (r *GhostscriptPageRenderer) withInput(ctx context.Context, pdf []byte, run func(ctx context.Context, dir string) error) error {
	// The same sniff as the upload boundary: what it admitted is renderable.
	if ctx == nil || len(pdf) == 0 || len(pdf) > maxPDFRenderInputBytes || http.DetectContentType(pdf) != "application/pdf" {
		return ErrPDFRenderInvalid
	}
	dir, err := os.MkdirTemp("", "agent-pdf-")
	if err != nil {
		return ErrPDFRenderIO
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "input.pdf"), pdf, 0o600); err != nil {
		return ErrPDFRenderIO
	}
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	return run(ctx, dir)
}

func (r *GhostscriptPageRenderer) invoke(ctx context.Context, dir string, args ...string) ([]byte, error) {
	out, err := r.runner.Run(ctx, dir, r.path, args...)
	switch {
	case err == nil:
		return out, nil
	case ctx.Err() == context.DeadlineExceeded:
		return nil, ErrPDFRenderTimeout
	case errors.Is(err, context.Canceled):
		return nil, context.Canceled
	default:
		return nil, ErrPDFRenderProcess
	}
}

func (r *GhostscriptPageRenderer) PageSizes(ctx context.Context, pdf []byte) ([]PDFPageSize, error) {
	var sizes []PDFPageSize
	err := r.withInput(ctx, pdf, func(ctx context.Context, dir string) error {
		input := filepath.Join(dir, "input.pdf")
		out, err := r.invoke(ctx, dir, "-q", "-dNODISPLAY", "--permit-file-read="+input, "-c", "("+pdfPostScriptString(input)+")"+pdfPageSizeProgram)
		if err != nil {
			return err
		}
		sizes, err = parsePDFPageSizes(string(out))
		return err
	})
	return sizes, err
}

// parsePDFPageSizes reads the page-size program's output: a box, then a
// rotation, for each page.
func parsePDFPageSizes(out string) ([]PDFPageSize, error) {
	lines := make([]string, 0, 64)
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 || len(lines)%2 != 0 || len(lines)/2 > maxPDFRenderPages {
		return nil, ErrPDFRenderOutput
	}
	sizes := make([]PDFPageSize, 0, len(lines)/2)
	for i := 0; i < len(lines); i += 2 {
		if !strings.HasPrefix(lines[i], "[") || !strings.HasSuffix(lines[i], "]") {
			return nil, ErrPDFRenderOutput
		}
		box := strings.Fields(lines[i][1 : len(lines[i])-1])
		if len(box) != 4 {
			return nil, ErrPDFRenderOutput
		}
		var value [4]float64
		for j := range box {
			n, err := strconv.ParseFloat(box[j], 64)
			if err != nil {
				return nil, ErrPDFRenderOutput
			}
			value[j] = n
		}
		// Ghostscript prints "none" for a page without /Rotate.
		rotation := 0.0
		if lines[i+1] != "none" {
			var err error
			if rotation, err = strconv.ParseFloat(lines[i+1], 64); err != nil {
				return nil, ErrPDFRenderOutput
			}
		}
		size := PDFPageSize{Width: value[2] - value[0], Height: value[3] - value[1]}
		// Ghostscript turns the page by its rotation before rendering.
		if int(rotation)%360 == 90 || int(rotation)%360 == 270 {
			size.Width, size.Height = size.Height, size.Width
		}
		if size.Width <= 0 || size.Height <= 0 {
			return nil, ErrPDFRenderOutput
		}
		sizes = append(sizes, size)
	}
	return sizes, nil
}

// RenderPage renders straight to the target size. Plan drawings have thin
// lines: rendered small they stay dark and crisp, while rendering large and
// scaling down fades them.
func (r *GhostscriptPageRenderer) RenderPage(ctx context.Context, pdf []byte, page int, size PDFPageSize, longEdge int) ([]byte, int, int, error) {
	if page < 1 || page > maxPDFRenderPages {
		return nil, 0, 0, ErrPDFRenderInvalid
	}
	dpi, err := pdfResolution(size, longEdge)
	if err != nil {
		return nil, 0, 0, err
	}
	var data []byte
	width, height := 0, 0
	err = r.withInput(ctx, pdf, func(ctx context.Context, dir string) error {
		output := filepath.Join(dir, "page.png")
		_, err := r.invoke(ctx, dir, "-q", "-dBATCH", "-dNOPAUSE", "-sDEVICE=png16m", "-dUseCropBox", "-r"+dpi,
			"-dFirstPage="+strconv.Itoa(page), "-dLastPage="+strconv.Itoa(page), "-sOutputFile="+output, filepath.Join(dir, "input.pdf"))
		if err != nil {
			return err
		}
		data, width, height, err = readPDFPagePNG(output)
		return err
	})
	if err != nil {
		return nil, 0, 0, err
	}
	return data, width, height, nil
}

func (r *GhostscriptPageRenderer) TextLayer(ctx context.Context, pdf []byte, page int) ([]PDFTextSpan, error) {
	if page < 1 || page > maxPDFRenderPages {
		return nil, ErrPDFRenderInvalid
	}
	var spans []PDFTextSpan
	err := r.withInput(ctx, pdf, func(ctx context.Context, dir string) error {
		output := filepath.Join(dir, "page.txt")
		_, err := r.invoke(ctx, dir, "-q", "-dBATCH", "-dNOPAUSE", "-sDEVICE=txtwrite", "-dUseCropBox", "-dTextFormat=1",
			"-dFirstPage="+strconv.Itoa(page), "-dLastPage="+strconv.Itoa(page), "-sOutputFile="+output, filepath.Join(dir, "input.pdf"))
		if err != nil {
			return err
		}
		raw, err := readPDFRenderFile(output, maxPDFRenderTextBytes)
		if err != nil {
			return err
		}
		spans, err = parsePDFTextLayer(string(raw))
		return err
	})
	return spans, err
}

func readPDFRenderFile(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, ErrPDFRenderOutput
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, ErrPDFRenderOutput
	}
	// Read one byte past the limit: a file that grew between Stat and Read
	// is still refused.
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, ErrPDFRenderOutput
	}
	return data, nil
}

var (
	pdfSpanTag  = regexp.MustCompile(`(?s)<span\b([^>]*)>(.*?)</span>`)
	pdfSpanBox  = regexp.MustCompile(`\bbbox="([^"]*)"`)
	pdfSpanSize = regexp.MustCompile(`\bsize="([^"]*)"`)
	pdfSpanChar = regexp.MustCompile(`\bc="([^"]*)"`)
	// pdfEntity covers what txtwrite writes for characters that XML cannot
	// hold literally.
	pdfEntity = regexp.MustCompile(`&(?:#x[0-9a-fA-F]+|#[0-9]+|amp|lt|gt|quot|apos);`)
)

// parsePDFTextLayer reads txtwrite's XML-like output without a strict XML
// parser, so a stray character in the drawing's text cannot make the page
// unreadable.
func parsePDFTextLayer(raw string) ([]PDFTextSpan, error) {
	if strings.Count(raw, "<page>") > 1 {
		return nil, ErrPDFRenderOutput
	}
	var spans []PDFTextSpan
	for _, tag := range pdfSpanTag.FindAllStringSubmatch(raw, -1) {
		box := pdfSpanBox.FindStringSubmatch(tag[1])
		size := pdfSpanSize.FindStringSubmatch(tag[1])
		if box == nil || size == nil {
			return nil, ErrPDFRenderOutput
		}
		fields := strings.Fields(box[1])
		if len(fields) != 4 {
			return nil, ErrPDFRenderOutput
		}
		span := PDFTextSpan{}
		for i, target := range []*float64{&span.X0, &span.Y0, &span.X1, &span.Y1} {
			value, err := strconv.ParseFloat(fields[i], 64)
			if err != nil {
				return nil, ErrPDFRenderOutput
			}
			*target = value
		}
		sizeValue, err := strconv.ParseFloat(size[1], 64)
		if err != nil || sizeValue <= 0 {
			return nil, ErrPDFRenderOutput
		}
		span.Size = sizeValue
		for _, char := range pdfSpanChar.FindAllStringSubmatch(tag[2], -1) {
			span.Text += pdfUnescape(char[1])
		}
		if strings.TrimSpace(span.Text) != "" {
			spans = append(spans, span)
		}
	}
	return spans, nil
}

func pdfUnescape(value string) string {
	if !strings.Contains(value, "&") {
		return value
	}
	return pdfEntity.ReplaceAllStringFunc(value, func(entity string) string {
		switch entity {
		case "&amp;":
			return "&"
		case "&lt;":
			return "<"
		case "&gt;":
			return ">"
		case "&quot;":
			return `"`
		case "&apos;":
			return "'"
		}
		digits := strings.TrimSuffix(entity[2:], ";")
		base := 10
		if strings.HasPrefix(digits, "x") {
			digits, base = digits[1:], 16
		}
		if n, err := strconv.ParseUint(digits, base, 32); err == nil {
			return string(rune(n))
		}
		return entity
	})
}
