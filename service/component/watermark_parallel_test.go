package component

import (
	"bytes"
	"image"
	"image/png"
	"sync"
	"testing"
)

func TestParallelImageWatermarksUseIndependentFaces(t *testing.T) {
	a, b := loadWatermarkFace(), loadWatermarkFace()
	if a == nil || b == nil {
		t.Skip("font fixture not installed")
	}
	if a == b {
		t.Fatal("opentype.Face is mutable and cannot be shared between output slots")
	}
	a.Close()
	b.Close()
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 640, 200))); err != nil {
		t.Fatal(err)
	}
	want, err := AddWatermark(encoded.Bytes(), "建筑效果图")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			data, e := AddWatermark(encoded.Bytes(), "建筑效果图")
			if e != nil || !bytes.Equal(data, want) {
				t.Errorf("parallel watermark changed: %v", e)
			}
		}()
	}
	wg.Wait()
}
