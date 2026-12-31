package main

import (
	"bytes"
	"context"
	"service/component"
	"strings"
	"testing"
)

type pageRenderer struct{ component.PDFPageRenderer }

func (pageRenderer) PageSizes(context.Context, []byte) ([]component.PDFPageSize, error) {
	return []component.PDFPageSize{{Width: 120, Height: 80}, {Width: 99, Height: 64}}, nil
}
func (pageRenderer) RenderPage(_ context.Context, data []byte, n int, size component.PDFPageSize, edge int) ([]byte, int, int, error) {
	if string(data) != "source" || n != 2 || size.Width != 99 || edge != 2560 {
		return nil, 0, 0, component.ErrPDFRenderInvalid
	}
	return []byte("exact saved page"), 2560, 1655, nil
}
func TestRoomSourcePage(t *testing.T) {
	for _, key := range []string{"2", "02", "0", "3", "1.2", "-1"} {
		var b bytes.Buffer
		err := runSourcePage(strings.NewReader("source"), &b, key, pageRenderer{})
		if key == "2" && (err != nil || b.String() != "exact saved page") {
			t.Fatal(key, err)
		}
		if key != "2" && (err == nil || b.Len() != 0) {
			t.Fatal(key)
		}
	}
}
