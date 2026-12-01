package route

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image/jpeg"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"service/tracking"
)

const workbenchImageMaxBytes = 10 << 20

// Bound concurrent native decoders independently of the HTTP upload requests.
var workbenchHEIFWorkers = make(chan struct{}, 2)

type workbenchMediaUploadResponse struct {
	tracking.Asset
	ConvertedFromHEIF bool `json:"converted_from_heif,omitempty"`
}

func isWorkbenchHEIF(header []byte) bool {
	if len(header) < 16 || string(header[4:8]) != "ftyp" {
		return false
	}
	end := uint64(binary.BigEndian.Uint32(header[:4]))
	if end < 16 || end > uint64(len(header)) || end%4 != 0 {
		return false
	}
	found := false
	for offset := uint64(8); offset+4 <= end; offset += 4 {
		if offset == 12 {
			continue // The major brand is followed by a minor version, not another brand.
		}
		switch string(header[offset : offset+4]) {
		case "avif", "avis":
			return false
		case "mif1", "heic", "heix", "heim", "heis", "hevc", "hevx", "hevm", "hevs":
			found = true
		}
	}
	return found
}

func workbenchHEIFEnabled() bool { return os.Getenv("CONTENT_WORKBENCH_HEIF_ENABLED") == "true" }

func convertWorkbenchHEIF(ctx context.Context, source io.Reader) ([]byte, error) {
	if !workbenchHEIFEnabled() {
		return nil, &tracking.Error{Status: http.StatusServiceUnavailable, Message: "HEIC/HEIF 转换尚未开启，请转为 JPG 后上传"}
	}

	select {
	case workbenchHEIFWorkers <- struct{}{}:
		defer func() { <-workbenchHEIFWorkers }()
	default:
		return nil, &tracking.Error{Status: http.StatusServiceUnavailable, Message: "图片转换繁忙，请稍后重试"}
	}
	convert, err := exec.LookPath("convert")
	if err != nil {
		return nil, workbenchHEIFUnavailable("missing_convert")
	}
	limitCommand := convert
	if runtime.GOOS == "linux" {
		limitCommand, err = exec.LookPath("/usr/bin/prlimit")
		if err != nil {
			return nil, workbenchHEIFUnavailable("missing_prlimit")
		}
	}

	dir, err := os.MkdirTemp("", "jdlg-workbench-heif-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	input, err := os.Create(filepath.Join(dir, "source.heic"))
	if err != nil {
		return nil, err
	}
	size, writeErr := io.Copy(input, io.LimitReader(source, workbenchImageMaxBytes+1))
	if err := errors.Join(writeErr, input.Close()); err != nil {
		return nil, err
	}
	if size > workbenchImageMaxBytes {
		return nil, &tracking.Error{Status: http.StatusRequestEntityTooLarge, Message: "单张原图最大 10 MB"}
	}

	output := filepath.Join(dir, "converted.jpg")
	args := []string{
		"-limit", "thread", "1", "-limit", "memory", "512MiB", "-limit", "map", "0", "-limit", "disk", "0",
		"-limit", "width", "12000", "-limit", "height", "12000", "-limit", "area", "64MP",
		"HEIC:" + input.Name() + "[0]", "-auto-orient", "-colorspace", "sRGB", "-strip",
		"-quality", "88", "JPEG:" + output,
	}
	if runtime.GOOS == "linux" {
		// Bound the HEIF delegate's allocations as well as ImageMagick's pixel cache.
		args = append([]string{"--as=" + strconv.Itoa(768<<20), "--fsize=" + strconv.Itoa(32<<20), "--", convert}, args...)
	}
	convertCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	command := exec.CommandContext(convertCtx, limitCommand, args...)
	command.Dir = dir
	command.Env = []string{"MAGICK_TEMPORARY_PATH=" + dir, "OMP_NUM_THREADS=1"}
	if _, err := command.Output(); err != nil {
		if info, statErr := os.Stat(output); statErr == nil && info.Size() > workbenchImageMaxBytes {
			return nil, workbenchHEIFOutputTooLarge()
		}
		return nil, workbenchHEIFCommandError(convertCtx, err)
	}

	converted, err := os.Open(output)
	if err != nil {
		return nil, err
	}
	defer converted.Close()
	data, err := io.ReadAll(io.LimitReader(converted, workbenchImageMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > workbenchImageMaxBytes {
		return nil, workbenchHEIFOutputTooLarge()
	}
	if _, err := jpeg.DecodeConfig(bytes.NewReader(data)); err != nil {
		log.Printf("[content-media] error operation=convert_heif reason=invalid_jpeg error_type=%T", err)
		return nil, &tracking.Error{Status: http.StatusBadRequest, Message: "HEIC/HEIF 图片无法转换，请转为 JPG 后重新选择"}
	}
	return data, nil
}

func workbenchHEIFCommandError(ctx context.Context, err error) error {
	var failure *exec.ExitError
	if !errors.As(err, &failure) {
		return workbenchHEIFUnavailable("start_failed")
	}
	message := strings.ToLower(string(failure.Stderr))
	switch {
	case strings.Contains(message, "no decode delegate"),
		strings.Contains(message, "no decoding plugin installed"),
		strings.Contains(message, "not authorized"),
		strings.Contains(message, "security policy"),
		strings.Contains(message, "prlimit: failed to execute"):
		return workbenchHEIFUnavailable("decoder_unavailable")
	case ctx.Err() != nil,
		strings.Contains(message, "resource limit"),
		strings.Contains(message, "cache resources exhausted"),
		strings.Contains(message, "allocation"),
		strings.Contains(message, "exceeds user limit"):
		log.Printf("[content-media] warn operation=convert_heif reason=decode_limit timeout=%t", ctx.Err() != nil)
		return &tracking.Error{Status: http.StatusBadRequest, Message: "HEIC/HEIF 解码超限，请缩小图片或转为 JPG 后重新选择"}
	default:
		log.Printf("[content-media] warn operation=convert_heif reason=invalid_input error_type=%T", err)
		return &tracking.Error{Status: http.StatusBadRequest, Message: "HEIC/HEIF 图片无法转换，请转为 JPG 后重新选择"}
	}
}

func workbenchHEIFUnavailable(reason string) error {
	log.Printf("[content-media] error operation=convert_heif reason=%s", reason)
	return &tracking.Error{Status: http.StatusServiceUnavailable, Message: "HEIC/HEIF 转换暂不可用，请转为 JPG 后上传"}
}

func workbenchHEIFOutputTooLarge() error {
	return &tracking.Error{Status: http.StatusRequestEntityTooLarge, Message: "转换后的 JPG 超过 10 MB，请换一张较小的图片"}
}
