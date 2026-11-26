package agent

import (
	"bytes"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	_ "golang.org/x/image/webp"
)

const (
	attachmentPDFLimit   = 20 << 20
	attachmentImageLimit = 10 << 20
	attachmentTextLimit  = 2 << 20
	attachmentMaxPixels  = 16 * 1024 * 1024
)

type attachmentMetadata struct{ name, mime, kind, extension string }

func safeAttachmentName(name string) (string, error) {
	if !utf8.ValidString(name) {
		return "", ErrInvalidFile
	}
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return "", ErrInvalidFile
	}
	ext := path.Ext(name)
	base := strings.TrimSuffix(name, ext)
	if base == "" || len(ext) > 12 {
		return "", ErrInvalidFile
	}
	for len(base)+len(ext) > 200 {
		_, size := utf8.DecodeLastRuneInString(base)
		base = base[:len(base)-size]
	}
	return base + ext, nil
}

func validateAttachment(fileName string, data []byte) (attachmentMetadata, error) {
	bad := func(message string) (attachmentMetadata, error) {
		return attachmentMetadata{}, fmt.Errorf("%w：%s", ErrInvalidFile, message)
	}
	if len(data) == 0 || len(data) > attachmentPDFLimit {
		return bad("文件为空或超过 20 MB")
	}
	name, err := safeAttachmentName(fileName)
	if err != nil {
		return bad("文件名无效")
	}
	ext := strings.ToLower(path.Ext(name))
	meta := attachmentMetadata{name: name, extension: ext}
	switch ext {
	case ".pdf":
		// The same bounded structural checks used by existing document uploads:
		// MIME/header, version, object delimiters and final EOF marker. Semantic
		// parsing (including encrypted PDFs) belongs to the model preparation step.
		if http.DetectContentType(data) != "application/pdf" || len(data) < 16 ||
			(data[5] != '1' && data[5] != '2') || data[6] != '.' || data[7] < '0' || data[7] > '9' ||
			!bytes.HasSuffix(bytes.TrimSpace(data), []byte("%%EOF")) ||
			!bytes.Contains(data, []byte(" obj")) || !bytes.Contains(data, []byte("endobj")) {
			return bad("PDF 内容无效或文件不完整")
		}
		meta.mime, meta.kind = "application/pdf", "pdf"
	case ".jpg", ".jpeg", ".png", ".webp":
		if len(data) > attachmentImageLimit {
			return bad("图片不能超过 10 MB")
		}
		wantFormat := strings.TrimPrefix(ext, ".")
		if wantFormat == "jpg" {
			wantFormat = "jpeg"
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || format != wantFormat || http.DetectContentType(data) != "image/"+wantFormat {
			return bad("图片内容与文件格式不匹配")
		}
		if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 8192 || cfg.Height > 8192 || int64(cfg.Width)*int64(cfg.Height) > attachmentMaxPixels {
			return bad("图片尺寸过大，请缩小后重试")
		}
		// DecodeConfig alone accepts truncated/corrupt image payloads. Decode
		// fully only after checking dimensions, bounding expanded memory first.
		decoded, decodedFormat, err := image.Decode(bytes.NewReader(data))
		if err != nil || decodedFormat != wantFormat || decoded.Bounds().Dx() != cfg.Width || decoded.Bounds().Dy() != cfg.Height {
			return bad("图片内容损坏或不完整")
		}
		meta.mime, meta.kind = "image/"+wantFormat, "image"
		if wantFormat == "jpeg" {
			meta.extension = ".jpg"
		}
	case ".txt", ".md":
		if len(data) > attachmentTextLimit {
			return bad("文字文件不能超过 2 MB")
		}
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return bad("文字文件需使用 UTF-8 编码且不能包含空字节")
		}
		for _, r := range string(data) {
			if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
				return bad("文字文件包含无效控制字符")
			}
		}
		meta.kind, meta.mime = "text", "text/plain; charset=utf-8"
		if ext == ".md" {
			meta.mime = "text/markdown; charset=utf-8"
		}
	default:
		return bad("支持 PDF、JPG、PNG、WebP、TXT 和 Markdown")
	}
	return meta, nil
}
