package component

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// PDFPageBatchRenderer is optional. A renderer that only supports the
// original single-page interface continues to work. Visit consumes one page
// at a time, with the original page number and in the caller's order.
type PDFPageBatchRenderer interface {
	RenderPages(context.Context, []byte, []int, []PDFPageSize, int, func(int, []byte, int, int, []PDFTextSpan) error) error
}

const (
	PDFRenderBatchPageLimit = 20
	// Avoid retaining a large batch of intermediate files at once. A caller
	// can use the sequential path if this budget is hit before visiting pages.
	maxPDFRenderBatchBytes = 128 << 20
)

type pdfRasterGroup struct {
	dpi   string
	pages []int
}

func pdfResolution(size PDFPageSize, longEdge int) (string, error) {
	if size.Width <= 0 || size.Height <= 0 || size.Width > 1<<20 || size.Height > 1<<20 ||
		math.IsNaN(size.Width) || math.IsNaN(size.Height) || longEdge < pdfRenderMinLongEdge || longEdge > pdfRenderMaxLongEdge {
		return "", ErrPDFRenderInvalid
	}
	dpi := float64(longEdge) * 72 / max(size.Width, size.Height)
	return strconv.FormatFloat(dpi, 'f', 4, 64), nil
}

func readPDFPagePNG(path string) ([]byte, int, int, error) {
	data, err := readPDFRenderFile(path, maxPDFRenderPNGBytes)
	if err != nil {
		return nil, 0, 0, err
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "png" || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 1<<15 || cfg.Height > 1<<15 {
		return nil, 0, 0, ErrPDFRenderOutput
	}
	return data, cfg.Width, cfg.Height, nil
}

func pdfPageList(pages []int) string {
	list := make([]string, 0, len(pages))
	for _, page := range pages {
		list = append(list, strconv.Itoa(page))
	}
	return strings.Join(list, ",")
}

func (r *GhostscriptPageRenderer) RenderPages(ctx context.Context, pdf []byte, pages []int, sizes []PDFPageSize, longEdge int,
	visit func(int, []byte, int, int, []PDFTextSpan) error) error {
	if len(pages) < 1 || len(pages) > PDFRenderBatchPageLimit || len(sizes) > maxPDFRenderPages || visit == nil {
		return ErrPDFRenderInvalid
	}
	// Ghostscript requires ascending PageList and names its output by the
	// index WITHIN each batch, not the PDF's page number. Keep separate
	// mappings for the text group and each resolution group.
	sorted := slices.Clone(pages)
	slices.Sort(sorted)
	byDPI := make(map[string]int)
	var groups []pdfRasterGroup
	textIndex := make(map[int]int, len(sorted))
	for i, page := range sorted {
		if page < 1 || page > len(sizes) || (i > 0 && page == sorted[i-1]) {
			return ErrPDFRenderInvalid
		}
		dpi, err := pdfResolution(sizes[page-1], longEdge)
		if err != nil {
			return err
		}
		textIndex[page] = i + 1
		group, found := byDPI[dpi]
		if !found {
			group = len(groups)
			byDPI[dpi] = group
			groups = append(groups, pdfRasterGroup{dpi: dpi})
		}
		groups[group].pages = append(groups[group].pages, page)
	}

	return r.withInput(ctx, pdf, func(ctx context.Context, dir string) error {
		input := filepath.Join(dir, "input.pdf")
		const textPattern = "text-%03d.txt"
		_, err := r.invoke(ctx, dir, "-q", "-dBATCH", "-dNOPAUSE", "-sDEVICE=txtwrite", "-dUseCropBox", "-dTextFormat=1",
			"-sPageList="+pdfPageList(sorted), "-sOutputFile="+textPattern, input)
		if err != nil {
			return err
		}
		pngFiles := make(map[int]string, len(sorted))
		for index, group := range groups {
			pattern := fmt.Sprintf("raster-%02d-%%03d.png", index)
			_, err := r.invoke(ctx, dir, "-q", "-dBATCH", "-dNOPAUSE", "-sDEVICE=png16m", "-dUseCropBox", "-r"+group.dpi,
				"-sPageList="+pdfPageList(group.pages), "-sOutputFile="+pattern, input)
			if err != nil {
				return err
			}
			for i, page := range group.pages {
				pngFiles[page] = fmt.Sprintf(pattern, i+1)
			}
		}
		// A renderer that ignores the page list or returns an aggregate text
		// file must not cause pictures/text to be matched to the wrong page.
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 1+len(sorted)*2 {
			return ErrPDFRenderOutput
		}
		var overall int64
		for _, entry := range entries {
			if entry.Name() == "input.pdf" {
				continue
			}
			info, err := entry.Info()
			if err != nil || !info.Mode().IsRegular() {
				return ErrPDFRenderOutput
			}
			overall += info.Size()
			if overall > maxPDFRenderBatchBytes {
				return ErrPDFRenderOutput
			}
		}
		for _, page := range pages {
			if err := ctx.Err(); err != nil {
				return err
			}
			data, width, height, err := readPDFPagePNG(filepath.Join(dir, pngFiles[page]))
			if err != nil {
				return err
			}
			raw, err := readPDFRenderFile(filepath.Join(dir, fmt.Sprintf(textPattern, textIndex[page])), maxPDFRenderTextBytes)
			if err != nil || bytes.Count(raw, []byte("<page>")) != 1 || bytes.Count(raw, []byte("</page>")) != 1 {
				return ErrPDFRenderOutput
			}
			spans, err := parsePDFTextLayer(string(raw))
			if err != nil {
				return err
			}
			if err := visit(page, data, width, height, spans); err != nil {
				return err
			}
		}
		return nil
	})
}
