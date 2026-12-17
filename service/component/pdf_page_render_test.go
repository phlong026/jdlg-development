package component

import (
	"bytes"
	"context"
	"errors"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pdfRunnerFake answers Ghostscript the way the real program does: it writes
// the file named by -sOutputFile and prints the page-size program's output.
type pdfRunnerFake struct {
	sizes    string // stdout of the page-size program
	output   []byte // written to -sOutputFile
	fail     error  // returned instead of running
	block    bool   // wait for the context, as a hung process would
	calls    [][]string
	dirs     []string
	inputs   [][]byte
	leftover []string
}

func (f *pdfRunnerFake) Run(ctx context.Context, dir, _ string, args ...string) ([]byte, error) {
	// Tests compare the shape of the invocation, not the random directory.
	for i, arg := range args {
		args[i] = strings.ReplaceAll(arg, dir, "<dir>")
	}
	f.calls = append(f.calls, append([]string(nil), args...))
	f.dirs = append(f.dirs, dir)
	if data, err := os.ReadFile(filepath.Join(dir, "input.pdf")); err == nil {
		f.inputs = append(f.inputs, data)
	}
	if f.fail != nil {
		return nil, f.fail
	}
	if f.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	for _, arg := range args {
		if strings.HasPrefix(arg, "-sOutputFile=") {
			path := strings.ReplaceAll(strings.TrimPrefix(arg, "-sOutputFile="), "<dir>", dir)
			if err := os.WriteFile(path, f.output, 0o600); err != nil {
				return nil, err
			}
			f.leftover = append(f.leftover, path)
		}
	}
	return []byte(f.sizes), nil
}

func newPDFRendererFake(t *testing.T, fake *pdfRunnerFake) *GhostscriptPageRenderer {
	t.Helper()
	r, err := newGhostscriptPageRenderer("/usr/bin/gs", fake)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// assertTemporaryFilesGone checks that a call left neither its directory nor
// the files Ghostscript wrote behind.
func assertTemporaryFilesGone(t *testing.T, fake *pdfRunnerFake) {
	t.Helper()
	for _, path := range append(append([]string(nil), fake.dirs...), fake.leftover...) {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("temporary path left behind: %s (%v)", path, err)
		}
	}
}

func TestPDFPageRendererSizesFollowCropBoxAndRotation(t *testing.T) {
	fake := &pdfRunnerFake{sizes: "[0 0 5649 4572]\nnone\n[0 0 5936 4572.0]\n90\n[20.5 30 620.5 830]\nnone\n"}
	sizes, err := newPDFRendererFake(t, fake).PageSizes(context.Background(), []byte("%PDF-1.4 fixture"))
	want := []PDFPageSize{{5649, 4572}, {4572, 5936}, {600, 800}}
	// The crop box wins over the media box, and a rotated page is already turned.
	if err != nil || len(sizes) != len(want) {
		t.Fatalf("page sizes: %+v %v", sizes, err)
	}
	for i := range want {
		if sizes[i] != want[i] {
			t.Fatalf("page %d is %+v, want %+v", i+1, sizes[i], want[i])
		}
	}
	args := strings.Join(fake.calls[0], " ")
	// The PDF is granted by absolute path; Ghostscript's safe mode stays on.
	if strings.Contains(args, "NOSAFER") || !strings.HasPrefix(args, "-q -dNODISPLAY --permit-file-read=<dir>/input.pdf -c (<dir>/input.pdf) (r) file runpdfbegin") ||
		!strings.Contains(args, "pdfpagecount") || !strings.Contains(args, "/CropBox") || !strings.Contains(args, "/MediaBox") || !strings.Contains(args, "/Rotate") {
		t.Fatalf("unexpected page-size invocation: %s", args)
	}
	if len(fake.inputs) != 1 || string(fake.inputs[0]) != "%PDF-1.4 fixture" {
		t.Fatalf("the PDF was not handed over as a private file: %q", fake.inputs)
	}
	assertTemporaryFilesGone(t, fake)
	for name, out := range map[string]string{"empty": "", "odd_lines": "[0 0 1 1]\n", "malformed": "[0 0 1]\nnone\n", "unterminated": "[0 0 10 10]\n=bad\n"} {
		fake := &pdfRunnerFake{sizes: out}
		if _, err := newPDFRendererFake(t, fake).PageSizes(context.Background(), []byte("%PDF-1.4")); !errors.Is(err, ErrPDFRenderOutput) {
			t.Fatalf("%s page-size output accepted: %v", name, err)
		}
		assertTemporaryFilesGone(t, fake)
	}
}

func TestPDFPageRendererRenderComputesResolutionFromLongEdge(t *testing.T) {
	fake := &pdfRunnerFake{output: agentDrawPNG(t, 7)}
	r := newPDFRendererFake(t, fake)
	data, width, height, err := r.RenderPage(context.Background(), []byte("%PDF-1.4 fixture"), 2, PDFPageSize{Width: 5649, Height: 4572}, 1024)
	if err != nil || width != 24 || height != 24 || len(data) == 0 {
		t.Fatalf("render: %dx%d %v", width, height, err)
	}
	// 1024 pixels over 5649 points is 13.0515 dpi; one page per run, so the
	// output name is fixed and cannot collide between pages.
	args := strings.Join(fake.calls[0], " ")
	if want := "-q -dBATCH -dNOPAUSE -sDEVICE=png16m -dUseCropBox -r13.0515 -dFirstPage=2 -dLastPage=2 -sOutputFile=<dir>/page.png <dir>/input.pdf"; args != want {
		t.Fatalf("unexpected render invocation:\n got %s\nwant %s", args, want)
	}
	if strings.Contains(args, "NOSAFER") || strings.Contains(args, "AlphaBits") {
		t.Fatal("rendering must stay in Ghostscript's safe mode without anti-aliasing")
	}
	assertTemporaryFilesGone(t, fake)

	for name, tc := range map[string]struct {
		page int
		size PDFPageSize
		long int
		pdf  []byte
	}{
		"zero_page":  {0, PDFPageSize{10, 10}, 1024, []byte("%PDF-1.4")},
		"blank_size": {1, PDFPageSize{}, 1024, []byte("%PDF-1.4")},
		"too_small":  {1, PDFPageSize{10, 10}, 255, []byte("%PDF-1.4")},
		"too_large":  {1, PDFPageSize{10, 10}, 8193, []byte("%PDF-1.4")},
		"no_pdf":     {1, PDFPageSize{10, 10}, 1024, nil},
	} {
		fake := &pdfRunnerFake{output: agentDrawPNG(t, 7)}
		if _, _, _, err := newPDFRendererFake(t, fake).RenderPage(context.Background(), tc.pdf, tc.page, tc.size, tc.long); !errors.Is(err, ErrPDFRenderInvalid) || len(fake.calls) != 0 {
			t.Fatalf("%s render reached Ghostscript: %v calls=%d", name, err, len(fake.calls))
		}
	}
	for name, out := range map[string][]byte{"empty": nil, "not_png": []byte("not an image")} {
		fake := &pdfRunnerFake{output: out}
		if _, _, _, err := newPDFRendererFake(t, fake).RenderPage(context.Background(), []byte("%PDF-1.4"), 1, PDFPageSize{10, 10}, 1024); !errors.Is(err, ErrPDFRenderOutput) {
			t.Fatalf("%s render output accepted: %v", name, err)
		}
		assertTemporaryFilesGone(t, fake)
	}
}

func TestPDFPageRendererTextLayerSpans(t *testing.T) {
	// An excerpt of txtwrite -dTextFormat=1: Chinese arrives as hex entities,
	// attributes keep their own order, and both y values sit on the baseline.
	text := "<page>\n<block>\n<line>\n<span bbox=\"2801 389 3003 389\" font=\"SimSun-Identity-H\" size=\"81.0588\">\n" +
		"<char bbox=\"2801 389 2841 389\" c=\"1\"/>\n<char bbox=\"2841 389 2882 389\" c=\"&#x53a8;\"/>\n<char bbox=\"2882 389 2922 389\" c=\" \"/>\n</span>\n</line>\n</block>\n" +
		"<span size=\"60\" font=\"X\" bbox=\"3189 1070 3311 1070\">\n<char bbox=\"3189 1070 3238 1070\" c=\"&#x53a8;\"/>\n<char bbox=\"3262 1070 3311 1070\" c=\"&#x623f;\"/>\n</span>\n" +
		"<span bbox=\"1 2 3 2\" font=\"X\" size=\"9\">\n<char bbox=\"1 2 3 2\" c=\" \"/>\n</span>\n" +
		"<span bbox=\"5 6 9 6\" font=\"X\" size=\"9\">\n<char bbox=\"5 6 9 6\" c=\"&amp;\"/><char bbox=\"5 6 9 6\" c=\"&lt;\"/><char bbox=\"5 6 9 6\" c=\"&#65;\"/>\n</span>\n</page>\n"
	fake := &pdfRunnerFake{output: []byte(text)}
	spans, err := newPDFRendererFake(t, fake).TextLayer(context.Background(), []byte("%PDF-1.4"), 3)
	if err != nil || len(spans) != 3 || spans[0] != (PDFTextSpan{Text: "1厨 ", X0: 2801, Y0: 389, X1: 3003, Y1: 389, Size: 81.0588}) ||
		spans[1].Text != "厨房" || spans[1].X0 != 3189 || spans[1].Size != 60 || spans[2].Text != "&<A" {
		t.Fatalf("text layer: %+v %v", spans, err)
	}
	if x, y := spans[1].Center(); x != 3250 || y < 1048.3 || y > 1048.5 {
		t.Fatalf("glyph centre of the baseline box: %f %f", x, y)
	}
	if args := strings.Join(fake.calls[0], " "); args != "-q -dBATCH -dNOPAUSE -sDEVICE=txtwrite -dUseCropBox -dTextFormat=1 -dFirstPage=3 -dLastPage=3 -sOutputFile=<dir>/page.txt <dir>/input.pdf" {
		t.Fatalf("unexpected text-layer invocation: %s", args)
	}
	assertTemporaryFilesGone(t, fake)
	// A run that answers with more than one page is not the page asked for.
	fake = &pdfRunnerFake{output: []byte("<page>\n</page>\n<page>\n</page>\n")}
	if _, err := newPDFRendererFake(t, fake).TextLayer(context.Background(), []byte("%PDF-1.4"), 1); !errors.Is(err, ErrPDFRenderOutput) {
		t.Fatalf("several pages in one text layer accepted: %v", err)
	}
	fake = &pdfRunnerFake{output: []byte("<span bbox=\"1 1 1 1\" size=\"x\"><char c=\"a\"/></span>\n")}
	if _, err := newPDFRendererFake(t, fake).TextLayer(context.Background(), []byte("%PDF-1.4"), 1); !errors.Is(err, ErrPDFRenderOutput) {
		t.Fatalf("unreadable span accepted: %v", err)
	}
	if _, err := newPDFRendererFake(t, fake).TextLayer(context.Background(), []byte("%PDF-1.4"), 0); !errors.Is(err, ErrPDFRenderInvalid) {
		t.Fatalf("page zero accepted: %v", err)
	}
}

func TestPDFPostScriptStringQuotesPaths(t *testing.T) {
	if got := pdfPostScriptString(`/tmp/a(1)\b/x.pdf`); got != `/tmp/a\(1\)\\b/x.pdf` {
		t.Fatalf("path not quoted for PostScript: %s", got)
	}
}

func TestPDFPageRendererMapsFailuresAndCleansUp(t *testing.T) {
	for name, tc := range map[string]struct {
		fake *pdfRunnerFake
		want error
	}{
		"process": {&pdfRunnerFake{fail: errors.New("exit status 1")}, ErrPDFRenderProcess},
		"timeout": {&pdfRunnerFake{block: true}, ErrPDFRenderTimeout},
	} {
		r := newPDFRendererFake(t, tc.fake)
		r.timeout = 20 * time.Millisecond
		if _, err := r.PageSizes(context.Background(), []byte("%PDF-1.4")); !errors.Is(err, tc.want) {
			t.Fatalf("%s: %v", name, err)
		}
		assertTemporaryFilesGone(t, tc.fake)
	}
	// A caller that gives up is reported as such, not as a renderer fault.
	fake := &pdfRunnerFake{block: true}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	if _, err := newPDFRendererFake(t, fake).PageSizes(ctx, []byte("%PDF-1.4")); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation reported as %v", err)
	}
	if _, err := NewGhostscriptPageRenderer("gs"); !errors.Is(err, ErrPDFRenderInvalid) {
		t.Fatalf("relative Ghostscript path accepted: %v", err)
	}
}

// TestPDFPageRendererRealGhostscript runs against a real Ghostscript and a real
// PDF when both are pointed to; it is the evidence for the server's 10.02.1.
//
//	AGENT_GS_TEST_PATH=/usr/bin/gs AGENT_GS_TEST_PDF=/path/plan.pdf go test ./component -run RealGhostscript
func TestPDFPageRendererRealGhostscript(t *testing.T) {
	path, pdfPath := os.Getenv("AGENT_GS_TEST_PATH"), os.Getenv("AGENT_GS_TEST_PDF")
	if path == "" && pdfPath == "" {
		renderer, err := NewGhostscriptPageRenderer(pdfTestGhostscript(t))
		if err != nil {
			t.Fatal(err)
		}
		sizes, err := renderer.PageSizes(context.Background(), pdfBatchFixture(1, false))
		if err != nil || len(sizes) != 1 || sizes[0] != (PDFPageSize{720, 900}) {
			t.Fatalf("synthetic page sizes: %+v %v", sizes, err)
		}
		return
	}
	if path == "" || pdfPath == "" {
		t.Fatal("set both AGENT_GS_TEST_PATH and AGENT_GS_TEST_PDF for an optional reference file")
	}
	pdf, err := os.ReadFile(pdfPath)
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewGhostscriptPageRenderer(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sizes, err := r.PageSizes(ctx, pdf)
	if err != nil || len(sizes) != 5 || sizes[0] != (PDFPageSize{5649, 4572}) || sizes[1] != (PDFPageSize{5936, 4572}) {
		t.Fatalf("real page sizes: %+v %v", sizes, err)
	}
	data, width, height, err := r.RenderPage(ctx, pdf, 1, sizes[0], 1024)
	if _, format, _ := image.DecodeConfig(bytes.NewReader(data)); err != nil || format != "png" || len(data) == 0 {
		t.Fatalf("real render: %v %v", format, err)
	}
	if width < 1022 || width > 1026 || height < 826 || height > 830 {
		t.Fatalf("real render is %dx%d, want about 1024x828", width, height)
	}
	spans, err := r.TextLayer(ctx, pdf, 1)
	if err != nil || len(spans) < 30 {
		t.Fatalf("real text layer: %d spans %v", len(spans), err)
	}
	var title *PDFTextSpan
	for i := range spans {
		if spans[i].Text == "一层平面图" {
			title = &spans[i]
		}
	}
	if title == nil || title.Size < 130 || title.X0 < 2200 || title.Y0 < 4400 {
		t.Fatalf("floor title not found where the PDF has it: %+v", title)
	}
}
