package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"testing"
)

func exampleProfile(t *testing.T, m image.Image) ([]byte, string) {
	t.Helper()
	var data bytes.Buffer
	if err := png.Encode(&data, m); err != nil {
		t.Fatal(err)
	}
	return data.Bytes(), fmt.Sprintf("%x", sha256.Sum256(data.Bytes()))
}

func TestProfilesVisibleStrokes(t *testing.T) {
	m := image.NewNRGBA(image.Rect(0, 0, 256, 160))
	draw.Draw(m, m.Bounds(), image.White, image.Point{}, draw.Src)
	ink := func(rect image.Rectangle, c color.Color) {
		draw.Draw(m, rect, image.NewUniform(c), image.Point{}, draw.Src)
	}
	ink(image.Rect(20, 22, 125, 23), color.Black)
	ink(image.Rect(20, 45, 125, 48), color.Gray{227})
	ink(image.Rect(20, 78, 125, 79), color.Gray{189})
	ink(image.Rect(20, 79, 125, 80), color.Black)
	ink(image.Rect(20, 80, 125, 81), color.Black)
	ink(image.Rect(20, 49, 125, 50), color.Transparent)
	ink(image.Rect(20, 54, 125, 55), color.RGBA{150, 0, 0, 255})
	ink(image.Rect(20, 56, 59, 57), color.Black)
	ink(image.Rect(20, 57, 125, 58), color.Gray{238})
	for x := 20; x < 125; x += 10 {
		ink(image.Rect(x, 60, x+8, 61), color.Black)
	}
	ink(image.Rect(178, 6, 179, 150), color.Black)
	ink(image.Rect(196, 0, 199, 158), color.Gray{96})
	ink(image.Rect(0, 0, 1, 160), color.Black)
	pngBytes, sha := exampleProfile(t, m)
	header := fmt.Sprintf(`{"sha":"%s","scale":0.01,"spans":[[124,50,20,50],[185,5,185,152],[130,122,72,122],[2,136,2,10]]}`, sha)
	var out bytes.Buffer
	if e := runProfiles(bytes.NewReader(append([]byte(header+"\n"), pngBytes...)), &out); e != nil {
		t.Fatal(e)
	}
	want := `[{"axis":0,"tracks":[22,46,57,78]},{"axis":1,"tracks":[178,197]},{"axis":0,"tracks":[]},{"axis":1,"tracks":[0]}]`
	if strings.TrimSpace(out.String()) != want {
		t.Fatal(out.String())
	}
}

func TestProfilesRejectBrokenBatch(t *testing.T) {
	pngBytes, sha := exampleProfile(t, image.NewGray(image.Rect(0, 0, 70, 72)))
	valid := fmt.Sprintf(`{"sha":"%s","scale":0.01,"spans":[[6,2,65,2]]}`, sha)
	for _, bad := range []string{
		strings.Replace(valid, sha, strings.ToUpper(sha), 1),
		strings.Replace(valid, "0.01", "0", 1),
		strings.Replace(valid, "0.01", "2", 1),
		strings.Replace(valid, "0.01", `0.012,"scale":0.01`, 1),
		strings.Replace(valid, "0.01", `0.01,"other":0.01`, 1),
		strings.Replace(valid, "[6,2,65,2]", "[6,2,65,2],[7,8,9,10]", 1),
		strings.Replace(valid, "[6,2,65,2]", "[1,2,70,2]", 1),
		strings.Replace(valid, "[6,2,65,2]", "[1,2,1,2]", 1),
		strings.Replace(valid, "[6,2,65,2]", "[6,2,65,2,3]", 1),
		strings.Replace(valid, "[6,2,65,2]", "[6,2,65]", 1),
		strings.Replace(valid, "[6,2,65,2]", "[null,2,65,2]", 1),
		strings.Replace(valid, "[6,2,65,2]", "[-1,2,65,2]", 1),
		strings.Replace(valid, "[[6,2,65,2]]", "null", 1),
		valid + "{}",
		strings.Repeat(" ", 65537) + valid,
	} {
		var out bytes.Buffer
		if e := runProfiles(bytes.NewReader(append([]byte(bad+"\n"), pngBytes...)), &out); e == nil || out.Len() != 0 {
			t.Fatal("accepted invalid header", bad[:min(140, len(bad))])
		}
	}
	for _, raw := range [][]byte{[]byte(valid), append([]byte(valid+"\n"), pngBytes[:10]...), append([]byte(valid+"\n"), append(pngBytes, 0)...)} {
		var out bytes.Buffer
		if runProfiles(bytes.NewReader(raw), &out) == nil || out.Len() != 0 {
			t.Fatal("invalid image")
		}
	}
}
