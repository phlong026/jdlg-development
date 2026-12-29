package route

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"github.com/gin-gonic/gin"
	_ "golang.org/x/image/webp"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"service/function"
	"service/tracking"
	"strings"
)

func addDocumentExpanded(total, size uint64) (uint64, bool) {
	if total > documentExpandedMax || size > documentExpandedMax-total {
		return total, false
	}
	return total + size, true
}

func validatePDF(data []byte) bool {
	if len(data) < 16 || !bytes.HasPrefix(data, []byte("%PDF-")) || (data[5] != '1' && data[5] != '2') || data[6] != '.' || data[7] < '0' || data[7] > '9' {
		return false
	}
	trimmed := bytes.TrimSpace(data)
	return bytes.HasSuffix(trimmed, []byte("%%EOF")) && bytes.Contains(data, []byte(" obj")) && bytes.Contains(data, []byte("endobj"))
}

const (
	documentMaxBytes        = int64(20 << 20)
	documentExpandedMax     = uint64(100 << 20)
	documentContentTypeMax  = int64(1 << 20)
	workbenchCoverMaxBytes  = 256 << 10
	workbenchCoverMaxPixels = 1_000_000
)

func uploadedWorkbenchCover(c *gin.Context, kind string) []byte {
	raw := strings.TrimSpace(c.PostForm("cover_base64"))
	if raw == "" {
		return nil
	}
	if kind != "image" {
		log.Printf("[content-media] warn operation=uploaded_cover_rejected reason=non_image_asset")
		return nil
	}
	if len(raw) > base64.StdEncoding.EncodedLen(workbenchCoverMaxBytes) {
		log.Printf("[content-media] warn operation=uploaded_cover_rejected reason=encoded_size")
		return nil
	}
	data, err := base64.StdEncoding.Strict().DecodeString(raw)
	if err != nil || len(data) == 0 {
		log.Printf("[content-media] warn operation=uploaded_cover_rejected reason=invalid_base64")
		return nil
	}
	if len(data) > workbenchCoverMaxBytes {
		log.Printf("[content-media] warn operation=uploaded_cover_rejected reason=decoded_size")
		return nil
	}
	info, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || info.Width <= 0 || info.Height <= 0 || info.Width > workbenchCoverMaxPixels/info.Height {
		log.Printf("[content-media] warn operation=uploaded_cover_rejected reason=dimensions")
		return nil
	}
	cover, err := function.BuildWorkbenchCover(data)
	if err != nil {
		log.Printf("[content-media] warn operation=uploaded_cover_rejected reason=decode")
		return nil
	}
	return cover
}

func validateDOCX(data []byte) bool {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(reader.File) == 0 || len(reader.File) > 5000 {
		return false
	}
	foundTypes, foundDocument := false, false
	var expanded uint64
	for _, file := range reader.File {
		name := strings.ReplaceAll(file.Name, "\\", "/")
		if strings.HasPrefix(name, "/") || strings.Contains(name, "../") {
			return false
		}
		var ok bool
		expanded, ok = addDocumentExpanded(expanded, file.UncompressedSize64)
		if !ok {
			return false
		}
		if strings.EqualFold(path.Base(name), "vbaProject.bin") {
			return false
		}
		switch name {
		case "word/document.xml":
			foundDocument = true
		case "[Content_Types].xml":
			if file.UncompressedSize64 > uint64(documentContentTypeMax) {
				return false
			}
			input, err := file.Open()
			if err != nil {
				return false
			}
			content, err := io.ReadAll(io.LimitReader(input, documentContentTypeMax+1))
			closeErr := input.Close()
			lower := bytes.ToLower(content)
			if err != nil || closeErr != nil || int64(len(content)) > documentContentTypeMax || bytes.Contains(lower, []byte("macroenabled")) || bytes.Contains(lower, []byte("application/vnd.ms-office.vbaproject")) {
				return false
			}
			foundTypes = bytes.Contains(content, []byte("application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"))
		}
	}
	return foundTypes && foundDocument
}

// validatePPTX 与 DOCX 同源的 OOXML 结构校验：zip 局部路径、解压总量、宏载体、
// Content_Types 声明与幻灯片主部件一一确认（B4：方案汇报/招商宣讲的高频形态）。
func validatePPTX(data []byte) bool {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(reader.File) == 0 || len(reader.File) > 5000 {
		return false
	}
	foundTypes, foundSlide := false, false
	var expanded uint64
	for _, file := range reader.File {
		name := strings.ReplaceAll(file.Name, "\\", "/")
		if strings.HasPrefix(name, "/") || strings.Contains(name, "../") {
			return false
		}
		var ok bool
		expanded, ok = addDocumentExpanded(expanded, file.UncompressedSize64)
		if !ok {
			return false
		}
		if strings.EqualFold(path.Base(name), "vbaProject.bin") {
			return false
		}
		switch {
		case name == "ppt/presentation.xml":
			foundSlide = true
		case name == "[Content_Types].xml":
			if file.UncompressedSize64 > uint64(documentContentTypeMax) {
				return false
			}
			input, err := file.Open()
			if err != nil {
				return false
			}
			content, err := io.ReadAll(io.LimitReader(input, documentContentTypeMax+1))
			closeErr := input.Close()
			lower := bytes.ToLower(content)
			if err != nil || closeErr != nil || int64(len(content)) > documentContentTypeMax || bytes.Contains(lower, []byte("macroenabled")) || bytes.Contains(lower, []byte("application/vnd.ms-office.vbaproject")) {
				return false
			}
			foundTypes = bytes.Contains(content, []byte("application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"))
		}
	}
	return foundTypes && foundSlide
}

func trackingMediaRoot() (string, error) {
	root := os.Getenv("TRACKING_MEDIA_DIR")
	if root == "" || !filepath.IsAbs(root) {
		return "", tracking.ErrUnavailable
	}
	if e := os.MkdirAll(root, 0700); e != nil {
		return "", e
	}
	return root, nil
}
func uploadTrackingMedia(c *gin.Context, s *tracking.Service, scope tracking.Scope) {
	if !scope.Manage || len(scope.Owners) == 0 {
		trackingResponse(c, nil, &tracking.Error{Status: 403, Message: "无媒体上传权限"})
		return
	}
	if os.Getenv("CONTENT_MEDIA_STORAGE") == "cos" && (s == nil || s.MediaObjects == nil) {
		trackingResponse(c, nil, tracking.ErrUnavailable)
		return
	}
	root := ""
	var e error
	if s == nil || s.MediaObjects == nil {
		root, e = trackingMediaRoot()
	}
	if e != nil {
		trackingResponse(c, nil, e)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 51<<20)
	if e = c.Request.ParseMultipartForm(1 << 20); e != nil {
		trackingResponse(c, nil, &tracking.Error{Status: 413, Message: "上传体积超过限制"})
		return
	}
	defer c.Request.MultipartForm.RemoveAll()
	owner := c.PostForm("owner_id")
	if !scope.Allows(owner) {
		trackingResponse(c, nil, &tracking.Error{Status: 403, Message: "请选择已授权媒体归属"})
		return
	}
	rights := c.PostForm("rights")
	if rights != "own" && rights != "authorized" {
		trackingResponse(c, nil, &tracking.Error{Status: 400, Message: "请声明媒体权属"})
		return
	}
	source, header, e := c.Request.FormFile("file")
	if e != nil {
		trackingResponse(c, nil, &tracking.Error{Status: 400, Message: "缺少媒体文件"})
		return
	}
	defer source.Close()
	sniff := make([]byte, 512)
	n, _ := io.ReadFull(source, sniff)
	sniff = sniff[:n]
	mime := http.DetectContentType(sniff)
	kind := "image"
	max := int64(workbenchImageMaxBytes)
	filename := filepath.Base(header.Filename)
	if original := strings.TrimSpace(c.PostForm("original_name")); original != "" {
		normalized := strings.ReplaceAll(original, "\\", "/")
		declared := path.Base(normalized)
		if len(original) > 200 || declared == "." || declared == "/" || declared != normalized {
			trackingResponse(c, nil, &tracking.Error{Status: 400, Message: "原文件名声明无效"})
			return
		}
		filename = declared
	}
	extension := strings.ToLower(filepath.Ext(filename))
	imageUpload := c.PostForm("kind") == "image"
	convertHEIF := imageUpload && isWorkbenchHEIF(sniff)
	standardImage := mime == "image/png" || mime == "image/jpeg" || mime == "image/gif" || mime == "image/webp"
	if imageUpload && !standardImage && !convertHEIF {
		trackingResponse(c, nil, &tracking.Error{Status: 400, Message: "图片格式不支持，请使用 JPG、PNG、GIF、WebP 或 HEIC/HEIF"})
		return
	}
	var documentData []byte
	switch {
	case extension == ".pdf" && mime == "application/pdf":
		if _, err := source.Seek(0, io.SeekStart); err != nil {
			trackingResponse(c, nil, err)
			return
		}
		data, err := io.ReadAll(io.LimitReader(source, documentMaxBytes+1))
		if err != nil || int64(len(data)) > documentMaxBytes {
			trackingResponse(c, nil, &tracking.Error{Status: 413, Message: "PDF文档体积超过限制"})
			return
		}
		if !validatePDF(data) {
			trackingResponse(c, nil, &tracking.Error{Status: 400, Message: "PDF基本结构或尾标无效"})
			return
		}
		documentData = data
		kind = "document"
		max = documentMaxBytes
		_, _ = source.Seek(0, io.SeekStart)
	case extension == ".docx" && (mime == "application/zip" || mime == "application/octet-stream"):
		if _, err := source.Seek(0, io.SeekStart); err != nil {
			trackingResponse(c, nil, err)
			return
		}
		data, err := io.ReadAll(io.LimitReader(source, documentMaxBytes+1))
		if err != nil || int64(len(data)) > documentMaxBytes {
			trackingResponse(c, nil, &tracking.Error{Status: 413, Message: "DOCX文档体积超过限制"})
			return
		}
		if !validateDOCX(data) {
			trackingResponse(c, nil, &tracking.Error{Status: 400, Message: "DOCX结构无效或包含宏"})
			return
		}
		documentData = data
		kind = "document"
		mime = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
		max = documentMaxBytes
		_, _ = source.Seek(0, io.SeekStart)
	case extension == ".pptx" && (mime == "application/zip" || mime == "application/octet-stream" || mime == "application/vnd.openxmlformats-officedocument.presentationml.presentation"):
		if _, err := source.Seek(0, io.SeekStart); err != nil {
			trackingResponse(c, nil, err)
			return
		}
		data, err := io.ReadAll(io.LimitReader(source, documentMaxBytes+1))
		if err != nil || int64(len(data)) > documentMaxBytes {
			trackingResponse(c, nil, &tracking.Error{Status: 413, Message: "PPT文档体积超过限制"})
			return
		}
		if !validatePPTX(data) {
			trackingResponse(c, nil, &tracking.Error{Status: 400, Message: "PPT结构无效或包含宏"})
			return
		}
		documentData = data
		kind = "document"
		mime = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
		max = documentMaxBytes
		_, _ = source.Seek(0, io.SeekStart)
	case standardImage || convertHEIF:
	case mime == "video/mp4":
		kind = "video"
		max = 50 << 20
	default:
		trackingResponse(c, nil, &tracking.Error{Status: 400, Message: "仅支持经过类型校验的PNG/JPEG/GIF/WebP、MP4、PDF、无宏DOCX和无宏PPTX文件"})
		return
	}
	if header.Size > max {
		trackingResponse(c, nil, &tracking.Error{Status: 413, Message: "媒体体积超过限制"})
		return
	}
	if _, e = source.Seek(0, io.SeekStart); e != nil {
		trackingResponse(c, nil, e)
		return
	}
	var mediaSource io.ReadSeeker = source
	var uploadedCover []byte
	if convertHEIF {
		jpeg, err := convertWorkbenchHEIF(c.Request.Context(), source)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		mediaSource = bytes.NewReader(jpeg)
		mime = "image/jpeg"
		filename = strings.TrimSuffix(filename, filepath.Ext(filename)) + ".jpg"
	} else {
		uploadedCover = uploadedWorkbenchCover(c, kind)
	}
	width, height := 0, 0
	if kind == "image" {
		config, _, err := image.DecodeConfig(mediaSource)
		if err != nil {
			trackingResponse(c, nil, &tracking.Error{Status: 400, Message: "图片文件已损坏或不完整，请重新选择"})
			return
		}
		if config.Width < 1 || config.Height < 1 || config.Width > 20000 || config.Height > 20000 {
			trackingResponse(c, nil, &tracking.Error{Status: 400, Message: "图片宽高各不能超过 20,000 像素，且至少为 1 像素"})
			return
		}
		width, height = config.Width, config.Height
		_, _ = mediaSource.Seek(0, io.SeekStart)
	}
	if kind == "video" {
		data, err := io.ReadAll(io.LimitReader(mediaSource, (50<<20)+1))
		if err != nil || len(data) > 50<<20 {
			trackingResponse(c, nil, &tracking.Error{Status: 413, Message: "视频超过限制"})
			return
		}
		width, height, err = trackingMP4Dimensions(data)
		if err != nil {
			trackingResponse(c, nil, &tracking.Error{Status: 400, Message: "无法识别MP4尺寸，请选择标准MP4原文件"})
			return
		}
		_, _ = mediaSource.Seek(0, io.SeekStart)
	}
	bytes := make([]byte, 24)
	if _, e = rand.Read(bytes); e != nil {
		trackingResponse(c, nil, e)
		return
	}
	id := base64.RawURLEncoding.EncodeToString(bytes)
	if s.MediaObjects != nil {
		// Document validation has already read and bounded the whole file.
		data := documentData
		var err error
		if data == nil {
			data, err = io.ReadAll(io.LimitReader(mediaSource, max+1))
		}
		if err != nil || int64(len(data)) > max {
			trackingResponse(c, nil, &tracking.Error{Status: 413, Message: "上传失败或超出限制"})
			return
		}
		asset := tracking.Asset{ID: id, Kind: kind, URL: "/api/v1/miniprogram/tracking/media/" + id, Width: width, Height: height, MIME: mime, Title: filename}
		if len(asset.Title) > 200 {
			asset.Title = "已上传媒体"
		}
		digest := sha256.Sum256(data)
		operation, _, err := s.PrepareMediaObject(c.Request.Context(), scope, asset, owner, fmt.Sprintf("%x", digest), "upload")
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		if err = storeContentMedia(c.Request.Context(), s, id, data, mime); err != nil {
			importResponse(c, nil, err)
			return
		}
		saved, err := s.FinalizeMediaObject(c.Request.Context(), scope, id, operation)
		coverStored := false
		if err == nil && len(uploadedCover) > 0 {
			if coverStoreErr := storeUploadedWorkbenchCover(c.Request.Context(), s, id, uploadedCover); coverStoreErr != nil {
				log.Printf("[content-media] warn asset=%s operation=uploaded_cover_store error_type=%T", id, coverStoreErr)
			} else {
				coverStored = true
			}
		}
		if err == nil {
			if documentData != nil {
				if preview, ok := s.DocumentPreview.(interface{ RememberUpload(tracking.Asset, []byte) }); ok {
					preview.RememberUpload(saved, documentData)
				}
			}
			if !enqueueUploadedReaderImage(s, saved, false, !coverStored) && !coverStored {
				prewarmUploadedWorkbenchCover(s, saved)
			}
		}
		trackingResponse(c, workbenchMediaUploadResponse{Asset: saved, ConvertedFromHEIF: convertHEIF}, err)
		return
	}
	file, e := os.OpenFile(filepath.Join(root, id), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		trackingResponse(c, nil, e)
		return
	}
	size, copyErr := io.Copy(file, io.LimitReader(mediaSource, max+1))
	closeErr := file.Close()
	if copyErr != nil || closeErr != nil || size > max {
		_ = os.Remove(filepath.Join(root, id))
		trackingResponse(c, nil, &tracking.Error{Status: 413, Message: "上传失败或超出限制"})
		return
	}
	asset := tracking.Asset{ID: id, Kind: kind, URL: "/api/v1/miniprogram/tracking/media/" + id, Width: width, Height: height, MIME: mime, Title: filename}
	if len(asset.Title) > 200 {
		asset.Title = "已上传媒体"
	}
	e = s.AddMedia(c.Request.Context(), scope, asset, owner)
	coverStored := false
	if e != nil {
		_ = os.Remove(filepath.Join(root, id))
	} else if len(uploadedCover) > 0 {
		if coverStoreErr := storeUploadedWorkbenchCover(c.Request.Context(), s, id, uploadedCover); coverStoreErr != nil {
			log.Printf("[content-media] warn asset=%s operation=uploaded_cover_store error_type=%T", id, coverStoreErr)
		} else {
			coverStored = true
		}
	}
	if e == nil && !coverStored {
		prewarmUploadedWorkbenchCover(s, asset)
	}
	trackingResponse(c, workbenchMediaUploadResponse{Asset: asset, ConvertedFromHEIF: convertHEIF}, e)
}
func serveTrackingMedia(c *gin.Context, s *tracking.Service, scope *tracking.Scope) {
	id := c.Param("id")
	if len(id) != 32 || strings.ContainsAny(id, "/\\.") {
		trackingResponse(c, nil, &tracking.Error{Status: 404, Message: "媒体不可访问"})
		return
	}
	asset, e := s.Media(c.Request.Context(), scope, id)
	if e != nil {
		trackingResponse(c, nil, e)
		return
	}
	if c.Query("variant") == "preview" {
		serveProjectNoteMedia(c, s, asset)
		return
	}
	serveContentMediaBytes(c, s, asset)
}
