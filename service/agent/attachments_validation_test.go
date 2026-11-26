package agent

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
	"unicode/utf8"
)

func attachmentTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 200, G: 150, B: 50, A: 255})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

var attachmentTestPDF = []byte("%PDF-1.7\n1 0 obj\n<< /Type /Catalog >>\nendobj\n%%EOF\n")

func TestAgentAttachmentValidInputs(t *testing.T) {
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	webp, err := base64.StdEncoding.DecodeString("UklGRh4AAABXRUJQVlA4TBEAAAAvAUAAAAdQ1UoXqv+BiOh/AAA=")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		data       []byte
		kind, mime string
	}{
		{"设计需求.pdf", attachmentTestPDF, "pdf", "application/pdf"},
		{"参考.PNG", attachmentTestPNG(t), "image", "image/png"},
		{"参考.jpeg", jpg.Bytes(), "image", "image/jpeg"},
		{"参考.webp", webp, "image", "image/webp"},
		{"需求.txt", []byte("两层别墅\n保留庭院。"), "text", "text/plain; charset=utf-8"},
		{"需求.md", []byte("# 风格\n现代中式"), "text", "text/markdown; charset=utf-8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := validateAttachment(tc.name, tc.data)
			if err != nil || got.kind != tc.kind || got.mime != tc.mime {
				t.Fatalf("validation: %+v %v", got, err)
			}
		})
	}
}

func TestAgentAttachmentRejectsSpoofsTruncationAndDecodeBombs(t *testing.T) {
	pngData := attachmentTestPNG(t)
	bomb := append([]byte{}, pngData...)
	binary.BigEndian.PutUint32(bomb[16:20], 8193)
	binary.BigEndian.PutUint32(bomb[29:33], crc32.ChecksumIEEE(bomb[12:29]))
	for _, tc := range []struct {
		name, filename string
		data           []byte
	}{
		{"empty", "a.pdf", nil},
		{"spoof PDF", "a.pdf", []byte("<html>not a PDF</html>")},
		{"truncated PDF", "a.pdf", attachmentTestPDF[:len(attachmentTestPDF)-8]},
		{"spoof image", "a.png", []byte("plain text")},
		{"image extension mismatch", "a.jpg", pngData},
		{"truncated image", "a.png", pngData[:len(pngData)-12]},
		{"expanded image limit", "a.png", bomb},
		{"unsupported SVG", "a.svg", []byte("<svg></svg>")},
		{"unsupported archive", "a.zip", []byte("PK\x03\x04")},
		{"binary text", "a.txt", []byte{'h', 0, 'i'}},
		{"non UTF8", "a.md", []byte{0xff, 0xfe, 0x61}},
		{"terminal escape", "a.txt", []byte("hello\x1b[31m")},
		{"oversize PDF", "a.pdf", bytes.Repeat([]byte("p"), attachmentPDFLimit+1)},
		{"oversize image", "a.png", bytes.Repeat([]byte("p"), attachmentImageLimit+1)},
		{"oversize text", "a.txt", bytes.Repeat([]byte("a"), attachmentTextLimit+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := validateAttachment(tc.filename, tc.data); !errors.Is(err, ErrInvalidFile) {
				t.Fatalf("accepted invalid input: %v", err)
			}
		})
	}
}

func TestAgentAttachmentSafeNamesAndKeys(t *testing.T) {
	name, err := safeAttachmentName("C:\\fakepath\\需求\r\n\u202e.pdf")
	if err != nil || name != "需求.pdf" {
		t.Fatalf("unsafe filename: %q %v", name, err)
	}
	name, err = safeAttachmentName(strings.Repeat("需求", 200) + ".pdf")
	if err != nil || len(name) > 200 || !utf8.ValidString(name) || !strings.HasSuffix(name, ".pdf") {
		t.Fatalf("filename limit: %q %v", name, err)
	}
	no := "att_" + strings.Repeat("a", 32)
	for _, key := range []string{"agent/attachments/9/" + no + ".pdf", "ai_assets/agent/attachments/9/" + no + ".pdf"} {
		if !ownedAttachmentKey(key, 9, no) {
			t.Fatalf("rejected valid historical key: %s", key)
		}
	}
	for _, key := range []string{"../agent/attachments/9/" + no + ".pdf", "ai_assets/agent/attachments/8/" + no + ".pdf", "/agent/attachments/9/" + no + ".pdf", "agent/attachments/9/" + no + ".svg", "agent/attachments/9/" + no + ".pdf?token=bad"} {
		if ownedAttachmentKey(key, 9, no) {
			t.Fatalf("accepted unsafe key: %s", key)
		}
	}
}
