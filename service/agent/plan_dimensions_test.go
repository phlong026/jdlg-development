package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

func horizontalDimensionChain(y, totalY float64, values []int, total int) []readDocumentTextSpan {
	const (
		start = 24.0
		scale = 0.004
	)
	spans := make([]readDocumentTextSpan, 0, len(values)+1)
	position := start
	for _, value := range values {
		width := float64(value) * scale
		spans = append(spans, readDocumentTextSpan{Text: strconv.Itoa(value), CX: position + width/2, CY: y})
		position += width
	}
	spans = append(spans, readDocumentTextSpan{Text: strconv.Itoa(total), CX: (start + position) / 2, CY: totalY})
	return spans
}

func verticalDimensionChain(x, totalX float64, values []int, total int) []readDocumentTextSpan {
	chain := horizontalDimensionChain(x, totalX, values, total)
	for i := range chain {
		chain[i].CX, chain[i].CY = chain[i].CY, chain[i].CX
	}
	return chain
}

func TestCheckPlanDimensionsRecognizesClosedAndConflictingChains(t *testing.T) {
	tests := []struct {
		name     string
		spans    []readDocumentTextSpan
		checked  int
		conflict bool
	}{
		{
			name:    "closed horizontal bottom chain",
			spans:   horizontalDimensionChain(86.4, 89.4, []int{3900, 120, 1960, 120, 5500}, 11600),
			checked: 1,
		},
		{
			name:     "changed segment with unchanged total",
			spans:    horizontalDimensionChain(86.4, 89.4, []int{3900, 120, 1980, 120, 5500}, 11600),
			checked:  1,
			conflict: true,
		},
		{
			name:    "closed vertical left chain",
			spans:   verticalDimensionChain(14.2, 11.5, []int{1040, 1960, 1400, 200, 2700, 250, 1300, 450, 1050}, 10350),
			checked: 1,
		},
		{
			name:     "page four top total is wrong",
			spans:    horizontalDimensionChain(10.9, 7.9, []int{3060, 1040, 200, 1700, 100, 5500}, 13300),
			checked:  1,
			conflict: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checked, conflict := checkPlanDimensions(tt.spans)
			if checked != tt.checked || conflict != tt.conflict {
				t.Fatalf("checkPlanDimensions() = (%d, %v), want (%d, %v)", checked, conflict, tt.checked, tt.conflict)
			}
		})
	}
}

func TestCheckPlanDimensionsTreatsSidesIndependently(t *testing.T) {
	spans := horizontalDimensionChain(10.9, 7.9, []int{3000, 4000, 5000}, 12000)
	spans = append(spans, horizontalDimensionChain(86.4, 89.4, []int{3000, 4000, 4500}, 11500)...)
	spans = append(spans, verticalDimensionChain(14.2, 11.5, []int{2500, 3000, 4500}, 10000)...)
	right := verticalDimensionChain(86.0, 88.2, []int{2500, 3000, 5000}, 10500)
	for i := range right {
		right[i].CY = 100 - right[i].CY // PDF extractors may use the opposite Y direction.
	}
	spans = append(spans, right...)

	checked, conflict := checkPlanDimensions(spans)
	if checked != 4 || conflict {
		t.Fatalf("checkPlanDimensions() = (%d, %v), want (4, false)", checked, conflict)
	}
}

func TestCheckPlanDimensionsAcceptsClosedRotatedTotalAwayFromCenter(t *testing.T) {
	spans := verticalDimensionChain(86.0, 88.2, []int{3000, 2980, 3120, 200, 1050}, 10350)
	spans[len(spans)-1].CY += 6

	checked, conflict := checkPlanDimensions(spans)
	if checked != 1 || conflict {
		t.Fatalf("checkPlanDimensions() = (%d, %v), want (1, false)", checked, conflict)
	}
}

func TestCheckPlanDimensionsSkipsIncompleteOrAmbiguousMarks(t *testing.T) {
	tests := []struct {
		name  string
		spans []readDocumentTextSpan
	}{
		{
			name: "missing middle segment",
			spans: func() []readDocumentTextSpan {
				spans := horizontalDimensionChain(86.4, 89.4, []int{3900, 120, 1960, 120, 5500}, 11600)
				return append(spans[:2], spans[3:]...)
			}(),
		},
		{
			name: "missing edge segment",
			spans: func() []readDocumentTextSpan {
				spans := horizontalDimensionChain(86.4, 89.4, []int{3900, 120, 1960, 120, 5500}, 11600)
				return append(spans[:4], spans[5])
			}(),
		},
		{
			name:  "missing total",
			spans: horizontalDimensionChain(86.4, 89.4, []int{3900, 120, 1960, 120, 5500}, 11600)[:5],
		},
		{
			name: "two possible totals",
			spans: append(
				horizontalDimensionChain(86.4, 89.4, []int{3900, 120, 1960, 120, 5500}, 11600),
				readDocumentTextSpan{Text: "11600", CX: 47.2, CY: 90.0},
			),
		},
		{
			name: "body numbers and internal dimensions",
			spans: []readDocumentTextSpan{
				{Text: "4", CX: 50, CY: 4}, {Text: "2026", CX: 60, CY: 4},
				{Text: "3000", CX: 35, CY: 50}, {Text: "4000", CX: 50, CY: 50}, {Text: "5000", CX: 65, CY: 50},
				{Text: "12000", CX: 50, CY: 47}, {Text: "H=3600", CX: 10, CY: 30},
			},
		},
		{
			name: "blurred and invalid labels",
			spans: []readDocumentTextSpan{
				{Text: "390O", CX: 30, CY: 86}, {Text: "120mm", CX: 40, CY: 86},
				{Text: "1960", CX: -1, CY: 86}, {Text: "120", CX: 50, CY: 101},
				{Text: "5500", CX: 60, CY: 86}, {Text: "11600", CX: 47, CY: 89},
			},
		},
		{
			name: "duplicate positions",
			spans: []readDocumentTextSpan{
				{Text: "3000", CX: 30, CY: 86}, {Text: "4000", CX: 30, CY: 86},
				{Text: "5000", CX: 60, CY: 86}, {Text: "12000", CX: 45, CY: 89},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checked, conflict := checkPlanDimensions(tt.spans)
			if checked != 0 || conflict {
				t.Fatalf("checkPlanDimensions() = (%d, %v), want (0, false)", checked, conflict)
			}
		})
	}
}

func replayPlanDimensions(ctx context.Context, pdf []byte) ([][]readDocumentTextSpan, error) {
	const script = `
import fitz, json, re, sys
doc = fitz.open(stream=sys.stdin.buffer.read(), filetype="pdf")
pages = []
for page in doc:
    width, height = page.rect.width, page.rect.height
    spans = []
    for x0, y0, x1, y1, text, *_ in page.get_text("words"):
        text = text.strip()
        if re.fullmatch(r"[0-9]+", text):
            spans.append({"text": text, "cx": round(50 * (x0 + x1) / width, 1), "cy": round(50 * (y0 + y1) / height, 1)})
    pages.append(spans)
print(json.dumps(pages))
`
	cmd := exec.CommandContext(ctx, "python3", "-c", script)
	cmd.Stdin = bytes.NewReader(pdf)
	output, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var pages [][]readDocumentTextSpan
	err = json.Unmarshal(output, &pages)
	return pages, err
}

func TestCheckPlanDimensionsFourStoreyPDF(t *testing.T) {
	path := os.Getenv("JDLG_PLAN_DIMENSIONS_PDF")
	if path == "" {
		t.Skip("set JDLG_PLAN_DIMENSIONS_PDF to run the private four-storey PDF regression")
	}
	pdf, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pages, err := replayPlanDimensions(ctx, pdf)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 5 {
		t.Fatalf("PDF pages = %d, want 5", len(pages))
	}
	for i, spans := range pages {
		checked, conflict := checkPlanDimensions(spans)
		if checked != 4 || conflict {
			t.Errorf("original page %d = (%d, %v), want (4, false)", i+1, checked, conflict)
		}
	}

	// Reproduce the historical second-floor colour-plan error: the lower
	// 1960 segment became 1980 while its 11600 total remained unchanged.
	secondFloor := append([]readDocumentTextSpan(nil), pages[1]...)
	if !replacePlanDimension(secondFloor, "1960", "1980", func(span readDocumentTextSpan) bool { return span.CY > 80 }) {
		t.Fatal("second-floor lower 1960 dimension not found")
	}
	if checked, conflict := checkPlanDimensions(secondFloor); checked != 4 || !conflict {
		t.Errorf("mutated second floor = (%d, %v), want (4, true)", checked, conflict)
	}

	// The fifth PDF page is the fourth storey. Change one top segment but keep
	// the original total to prove that a local digit error cannot pass closure.
	fourthStorey := append([]readDocumentTextSpan(nil), pages[4]...)
	if !replacePlanDimension(fourthStorey, "1680", "1700", func(span readDocumentTextSpan) bool { return span.CY < 20 }) {
		t.Fatal("fourth-storey upper 1680 dimension not found")
	}
	if checked, conflict := checkPlanDimensions(fourthStorey); checked != 4 || !conflict {
		t.Errorf("mutated fourth storey = (%d, %v), want (4, true)", checked, conflict)
	}
}

func replacePlanDimension(spans []readDocumentTextSpan, old, replacement string, match func(readDocumentTextSpan) bool) bool {
	for i := range spans {
		if spans[i].Text == old && match(spans[i]) {
			spans[i].Text = replacement
			return true
		}
	}
	return false
}

func TestPlanDimensionsKeepMergedAdjacentLabelsAndDetectBadSegment(t *testing.T) {
	// Ghostscript txtwrite sometimes reports two close labels as one span.
	spans := []readDocumentTextSpan{
		{Text: "11600", CX: 51.4, CY: 7.9}, {Text: "3060", CX: 30, CY: 11},
		{Text: "1040 200", CX: 41.6, CY: 11}, {Text: "1700", CX: 48.1, CY: 11},
		{Text: "100", CX: 52.6, CY: 11}, {Text: "5500", CX: 66.7, CY: 11},
	}
	for _, tc := range []struct {
		label string
		bad   bool
	}{{"1040 200", false}, {"1040  200", false}, {"1040 220", true}} {
		spans[2].Text = tc.label
		if n, bad := checkPlanDimensions(spans); n != 1 || bad != tc.bad {
			t.Errorf("%q got %d chains, conflict=%v", tc.label, n, bad)
		}
	}
}
