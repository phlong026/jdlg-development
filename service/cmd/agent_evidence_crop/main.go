// Command agent_evidence_crop prepares a whitebox/result crop pair for focused
// inspection of a component that is clipped by the frame or partly occluded.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	maxImageBytes = 64 << 20
	maxSide       = 640
	padPercent    = 12.0
)

var marker = color.RGBA{R: 255, G: 0, B: 168, A: 255}

type cropResult struct {
	WhiteSize     [2]int     `json:"white_size"`
	ImageSize     [2]int     `json:"image_size"`
	WhiteCropSize [2]int     `json:"white_crop_size"`
	ImageCropSize [2]int     `json:"image_crop_size"`
	ROI           [4]float64 `json:"roi"`
	ExactMask     bool       `json:"exact_mask"`
}

func parseBox(raw string) ([4]float64, error) {
	var box [4]float64
	fields := strings.Split(raw, ",")
	if len(fields) != 4 {
		return box, errors.New("box must contain x0,y0,x1,y1")
	}
	for i, field := range fields {
		v, err := strconv.ParseFloat(strings.TrimSpace(field), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return box, errors.New("invalid box coordinate")
		}
		box[i] = v
	}
	if box[0] < 0 || box[1] < 0 || box[2] > 100 || box[3] > 100 ||
		box[2]-box[0] < .01 || box[3]-box[1] < .01 {
		return box, errors.New("box must be an ordered region inside 0..100")
	}
	return box, nil
}

func contextROI(box [4]float64) [4]float64 {
	return [4]float64{
		math.Max(0, box[0]-padPercent),
		math.Max(0, box[1]-padPercent),
		math.Min(100, box[2]+padPercent),
		math.Min(100, box[3]+padPercent),
	}
}

func loadPNG(path string) (*image.RGBA, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxImageBytes || filepath.Ext(path) != ".png" {
		return nil, errors.New("missing, linked or oversized PNG")
	}
	stream, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	decoded, err := png.Decode(stream)
	if err != nil {
		return nil, fmt.Errorf("decode PNG: %w", err)
	}
	rgba := image.NewRGBA(image.Rect(0, 0, decoded.Bounds().Dx(), decoded.Bounds().Dy()))
	draw.Draw(rgba, rgba.Bounds(), decoded, decoded.Bounds().Min, draw.Src)
	if rgba.Bounds().Dx() < 2 || rgba.Bounds().Dy() < 2 {
		return nil, errors.New("PNG too small")
	}
	return rgba, nil
}

func cropAnnotated(src *image.RGBA, roi, target [4]float64) *image.RGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	x0 := int(math.Floor(roi[0] * float64(w) / 100))
	x1 := int(math.Ceil(roi[2] * float64(w) / 100))
	y0 := int(math.Floor(roi[1] * float64(h) / 100))
	y1 := int(math.Ceil(roi[3] * float64(h) / 100))
	x0, y0 = max(0, min(w-2, x0)), max(0, min(h-2, y0))
	x1, y1 = max(x0+2, min(w, x1)), max(y0+2, min(h, y1))
	out := image.NewRGBA(image.Rect(0, 0, x1-x0, y1-y0))
	draw.Draw(out, out.Bounds(), src, image.Pt(x0, y0), draw.Src)
	mapX := func(v float64) float64 {
		return (v - roi[0]) / (roi[2] - roi[0]) * float64(out.Bounds().Dx())
	}
	mapY := func(v float64) float64 {
		return (v - roi[1]) / (roi[3] - roi[1]) * float64(out.Bounds().Dy())
	}
	left, top := int(math.Round(mapX(target[0]))), int(math.Round(mapY(target[1])))
	right, bottom := int(math.Round(mapX(target[2]))), int(math.Round(mapY(target[3])))
	left, right = max(0, left), min(out.Bounds().Dx()-1, right)
	top, bottom = max(0, top), min(out.Bounds().Dy()-1, bottom)
	thick := max(2, min(out.Bounds().Dx(), out.Bounds().Dy())/160)
	for t := 0; t < thick; t++ {
		for x := max(0, left-t); x <= min(out.Bounds().Dx()-1, right+t); x++ {
			out.SetRGBA(x, max(0, top-t), marker)
			out.SetRGBA(x, min(out.Bounds().Dy()-1, bottom+t), marker)
		}
		for y := max(0, top-t); y <= min(out.Bounds().Dy()-1, bottom+t); y++ {
			out.SetRGBA(max(0, left-t), y, marker)
			out.SetRGBA(min(out.Bounds().Dx()-1, right+t), y, marker)
		}
	}
	return out
}

func resizeMax(src *image.RGBA, limit int) *image.RGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	scale := float64(limit) / float64(max(w, h))
	nw, nh := max(1, int(math.Round(float64(w)*scale))), max(1, int(math.Round(float64(h)*scale)))
	out := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		sy := min(h-1, y*h/nh)
		for x := 0; x < nw; x++ {
			sx := min(w-1, x*w/nw)
			out.SetRGBA(x, y, src.RGBAAt(sx, sy))
		}
	}
	return out
}

func overlayMask(dst *image.RGBA, mask image.Image, roi [4]float64) {
	mw, mh := mask.Bounds().Dx(), mask.Bounds().Dy()
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	inside := make([]bool, w*h)
	for y := 0; y < h; y++ {
		my := int((roi[1] + (float64(y)+.5)/float64(h)*(roi[3]-roi[1])) / 100 * float64(mh))
		my = max(0, min(mh-1, my))
		for x := 0; x < w; x++ {
			mx := int((roi[0] + (float64(x)+.5)/float64(w)*(roi[2]-roi[0])) / 100 * float64(mw))
			mx = max(0, min(mw-1, mx))
			r, _, _, _ := mask.At(mx, my).RGBA()
			inside[y*w+x] = r > 0x7fff
		}
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if !inside[y*w+x] {
				continue
			}
			edge := x < 2 || y < 2 || x >= w-2 || y >= h-2 ||
				!inside[y*w+x-2] || !inside[y*w+x+2] || !inside[(y-2)*w+x] || !inside[(y+2)*w+x]
			if edge {
				dst.SetRGBA(x, y, marker)
				continue
			}
			old := dst.RGBAAt(x, y)
			dst.SetRGBA(x, y, color.RGBA{
				R: uint8((65*int(old.R) + 35*255) / 100),
				G: uint8((65 * int(old.G)) / 100),
				B: uint8((65*int(old.B) + 35*168) / 100),
				A: 255,
			})
		}
	}
}

func writePNG(path string, im image.Image) error {
	stream, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := png.Encode(stream, im); err != nil {
		stream.Close()
		return err
	}
	return stream.Close()
}

func run(whitePath, imagePath, rawBox, whiteOut, imageOut, maskPath string) (cropResult, error) {
	whitePath, imagePath = filepath.Clean(whitePath), filepath.Clean(imagePath)
	whiteOut, imageOut = filepath.Clean(whiteOut), filepath.Clean(imageOut)
	if whiteOut == whitePath || whiteOut == imagePath || imageOut == whitePath || imageOut == imagePath || whiteOut == imageOut {
		return cropResult{}, errors.New("output must not overwrite an input or the other output")
	}
	box, err := parseBox(rawBox)
	if err != nil {
		return cropResult{}, err
	}
	white, err := loadPNG(whitePath)
	if err != nil {
		return cropResult{}, err
	}
	imageRGBA, err := loadPNG(imagePath)
	if err != nil {
		return cropResult{}, err
	}
	var mask *image.RGBA
	if maskPath != "" {
		mask, err = loadPNG(filepath.Clean(maskPath))
		if err != nil {
			return cropResult{}, err
		}
	}
	roi := contextROI(box)
	whiteCrop := resizeMax(cropAnnotated(white, roi, box), maxSide)
	imageCrop := resizeMax(cropAnnotated(imageRGBA, roi, box), maxSide)
	if mask != nil {
		overlayMask(whiteCrop, mask, roi)
		overlayMask(imageCrop, mask, roi)
	}
	if err := writePNG(whiteOut, whiteCrop); err != nil {
		return cropResult{}, err
	}
	if err := writePNG(imageOut, imageCrop); err != nil {
		return cropResult{}, err
	}
	return cropResult{
		WhiteSize:     [2]int{white.Bounds().Dx(), white.Bounds().Dy()},
		ImageSize:     [2]int{imageRGBA.Bounds().Dx(), imageRGBA.Bounds().Dy()},
		WhiteCropSize: [2]int{whiteCrop.Bounds().Dx(), whiteCrop.Bounds().Dy()},
		ImageCropSize: [2]int{imageCrop.Bounds().Dx(), imageCrop.Bounds().Dy()},
		ROI:           roi, ExactMask: mask != nil,
	}, nil
}

func main() {
	white := flag.String("white", "", "whitebox PNG")
	result := flag.String("image", "", "effect image PNG")
	box := flag.String("box", "", "target box in normalized percentages")
	whiteOut := flag.String("white-out", "", "annotated whitebox crop output")
	imageOut := flag.String("image-out", "", "annotated result crop output")
	mask := flag.String("mask", "", "optional full-frame target mask PNG")
	flag.Parse()
	if *white == "" || *result == "" || *box == "" || *whiteOut == "" || *imageOut == "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	summary, err := run(*white, *result, *box, *whiteOut, *imageOut, *mask)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := json.NewEncoder(os.Stdout).Encode(summary); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
