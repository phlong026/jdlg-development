package component

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

type pdfTestBatch interface {
	RenderPages(context.Context, []byte, []int, []PDFPageSize, int, func(int, []byte, int, int, []PDFTextSpan) error) error
}

type countingPDFRunner struct{ calls int }

func (r *countingPDFRunner) Run(ctx context.Context, dir, path string, args ...string) ([]byte, error) {
	r.calls++
	return (commandPDFRunner{}).Run(ctx, dir, path, args...)
}

// Build a reproducible local PDF without using any customer drawings or
// requiring a second rendering tool. Each page encodes its original number.
func pdfBatchFixture(n int, mixed bool) []byte {
	var kids []string
	for i := 0; i < n; i++ {
		kids = append(kids, strconv.Itoa(4+2*i)+" 0 R")
	}
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		fmt.Sprintf("<< /Type /Pages /Count %d /Kids [%s] >>", n, strings.Join(kids, " ")),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	for i := 1; i <= n; i++ {
		box := "0 0 720 900"
		layout := ""
		if mixed && i == 5 {
			layout = " /Rotate 90"
		}
		if mixed && i == 6 {
			box = "0 0 595 842"
		}
		body := fmt.Sprintf("22 30 %d %d re S\n", 57+i, 80+i)
		if !mixed || i != 3 {
			body += fmt.Sprintf("BT /F1 18 Tf 80 115 Td (Floor plan original page %d) Tj ET\n", i)
		}
		objects = append(objects, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [%s]%s /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>",
			box, layout, 3+2*i), fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(body), body))
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := []int{0}
	for i, object := range objects {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(offsets))
	for _, offset := range offsets[1:] {
		fmt.Fprintf(&b, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets), xref)
	return b.Bytes()
}

func pdfTestGhostscript(t *testing.T) string {
	t.Helper()
	gs, err := exec.LookPath("gs")
	if err != nil {
		if os.Getenv("AGENT_PDF_REQUIRE_GS") == "1" {
			t.Fatal("Ghostscript is required for the PDF gate")
		}
		t.Skip("requires local Ghostscript")
	}
	return gs
}

func TestPDFPageBatchRealGhostscriptPreservesOriginalOrderAndText(t *testing.T) {
	gs := pdfTestGhostscript(t)
	counter := &countingPDFRunner{}
	r, err := newGhostscriptPageRenderer(gs, counter)
	if err != nil {
		t.Fatal(err)
	}
	batch, ok := any(r).(pdfTestBatch)
	if !ok {
		t.Fatal("Ghostscript renderer still starts two processes per selected page")
	}
	ctx := context.Background()
	pdf := pdfBatchFixture(6, true)
	// Useful for stripped-down Ghostscript installs without fallback fonts:
	// use an equivalent six-page fixture with an embedded test font.
	if fixture := os.Getenv("AGENT_PDF_BATCH_FIXTURE"); fixture != "" {
		pdf, err = os.ReadFile(fixture)
		if err != nil {
			t.Fatal(err)
		}
	}
	sizes, err := r.PageSizes(ctx, pdf)
	if err != nil || len(sizes) != 6 || sizes[4].Width != 900 || sizes[4].Height != 720 {
		t.Fatalf("PDF fixture page dimensions: %+v %v", sizes, err)
	}
	type page struct {
		data          []byte
		width, height int
		spans         []PDFTextSpan
	}
	want := map[int]page{}
	for i, size := range sizes {
		number := i + 1
		data, width, height, err := r.RenderPage(ctx, pdf, number, size, 1024)
		spans, textErr := r.TextLayer(ctx, pdf, number)
		if err != nil || textErr != nil || (len(spans) == 0) != (number == 3) {
			t.Fatalf("legacy fixture page %d: %v %v %v", number, err, textErr, spans)
		}
		want[number] = page{data, width, height, spans}
	}
	for _, pages := range [][]int{{2, 3, 4, 5, 6}, {6, 3, 2}, {3, 1}} {
		before := counter.calls
		var returned []int
		err := batch.RenderPages(ctx, pdf, pages, sizes, 1024, func(number int, data []byte, width, height int, spans []PDFTextSpan) error {
			returned = append(returned, number)
			p := want[number]
			if width != p.width || height != p.height || !bytes.Equal(p.data, data) || !reflect.DeepEqual(spans, p.spans) {
				t.Fatalf("wrong rendering/text for original page %d (%v, %dx%d): %+v", number, pages, width, height, spans)
			}
			return nil
		})
		wantCalls := 3 // two distinct resolutions plus one text process
		if len(pages) == 2 {
			wantCalls = 2
		}
		if err != nil || !reflect.DeepEqual(returned, pages) || counter.calls-before != wantCalls {
			t.Fatalf("selected %v -> %v (%d processes, want %d): %v", pages, returned, counter.calls-before, wantCalls, err)
		}
	}
}

func TestPDFPageBatchRealGhostscriptTwentyPages(t *testing.T) {
	runner := &countingPDFRunner{}
	r, err := newGhostscriptPageRenderer(pdfTestGhostscript(t), runner)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const count = 20
	pdf := pdfBatchFixture(count, false)
	sizes, err := r.PageSizes(ctx, pdf)
	if err != nil || len(sizes) != count {
		t.Fatalf("page count %d: %v", len(sizes), err)
	}
	pages := make([]int, count)
	for i := range pages {
		pages[i] = count - i
	}
	seen := 0
	err = r.RenderPages(ctx, pdf, pages, sizes, 512, func(n int, data []byte, width, height int, spans []PDFTextSpan) error {
		if n != pages[seen] || len(data) == 0 || width < 1 || height != 512 || len(spans) == 0 {
			t.Fatalf("render page %d: %dx%d, spans=%v", n, width, height, spans)
		}
		var label string
		for _, span := range spans {
			label += span.Text
		}
		if label != "Floor plan original page "+strconv.Itoa(n) {
			t.Fatalf("text/page mismatch for %d: %q", n, label)
		}
		seen++
		return nil
	})
	if err != nil || seen != count || runner.calls != 3 {
		t.Fatalf("pages=%d processes=%d: %v", seen, runner.calls, err)
	}
}

func TestAgentPDFBatchRejectsInvalidWindowsBeforeStarting(t *testing.T) {
	fake := &pdfRunnerFake{}
	r := newPDFRendererFake(t, fake)
	sizes := []PDFPageSize{{720, 900}, {720, 900}}
	for _, pages := range [][]int{nil, {0}, {1, 3}, {1, 1}, make([]int, 21)} {
		err := r.RenderPages(context.Background(), pdfBatchFixture(2, false), pages, sizes, 1024,
			func(int, []byte, int, int, []PDFTextSpan) error { t.Fatal("visited an invalid window"); return nil })
		if !errors.Is(err, ErrPDFRenderInvalid) || len(fake.calls) != 0 {
			t.Fatalf("window %v: %v / %d calls", pages, err, len(fake.calls))
		}
	}
}
