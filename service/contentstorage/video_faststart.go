package contentstorage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// VideoFastStartMaxBytes limits the optional local playback job, not upload or
// playback itself. A source outside the pilot envelope remains unchanged.
const VideoFastStartMaxBytes int64 = 32 << 20
const fastStartMaxMoov = 2 << 20

var ErrVideoFastStartIneligible = errors.New("video not eligible for fast start")

type fastStartLayout struct {
	ftypEnd, moovAt, moovSize, dataStart, dataEnd int64
}

func inspectFastStartLayout(r io.ReaderAt, size int64) (fastStartLayout, error) {
	var layout fastStartLayout
	if size <= 0 || size > VideoFastStartMaxBytes {
		return layout, ErrVideoFastStartIneligible
	}
	var hdr [8]byte
	for pos, n := int64(0), 0; pos < size; n++ {
		if n >= 32 || size-pos < int64(len(hdr)) {
			return layout, ErrVideoFastStartIneligible
		}
		if _, err := r.ReadAt(hdr[:], pos); err != nil {
			return layout, err
		}
		length := int64(binary.BigEndian.Uint32(hdr[:4]))
		if length < 8 || length > size-pos {
			return layout, ErrVideoFastStartIneligible // No extended or open-ended atoms in this pilot.
		}
		switch string(hdr[4:]) {
		case "ftyp":
			if pos != 0 || length < 16 || length > 64<<10 {
				return layout, ErrVideoFastStartIneligible
			}
			layout.ftypEnd = length
		case "moov":
			if layout.moovSize != 0 || length > fastStartMaxMoov {
				return layout, ErrVideoFastStartIneligible
			}
			layout.moovAt, layout.moovSize = pos, length
		case "mdat":
			if layout.dataStart != 0 || length <= 8 {
				return layout, ErrVideoFastStartIneligible
			}
			layout.dataStart, layout.dataEnd = pos+8, pos+length
		case "free", "skip", "wide":
		default:
			return layout, ErrVideoFastStartIneligible // Includes fragmented, indexed and private top-level atoms.
		}
		pos += length
	}
	if layout.ftypEnd == 0 || layout.moovSize == 0 || layout.dataStart == 0 {
		return layout, ErrVideoFastStartIneligible
	}
	return layout, nil
}

// FastStartToolAvailable checks only the explicit opt-in tool. There is no
// PATH search, shell, network converter or automatic dependency installation.
func FastStartToolAvailable(tool string) bool {
	if runtime.GOOS != "linux" || !filepath.IsAbs(tool) || filepath.Base(tool) != "qt-faststart" {
		return false
	}
	info, err := os.Stat(tool)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0
}

// GenerateVideoFastStart uses the installed FFmpeg qt-faststart utility, which
// relocates metadata but never encodes or decodes media. It verifies the output
// before returning; callers must work in a fresh 0700 temporary directory and
// publish the result atomically. The source is open read-only and the tool sees
// that descriptor rather than a path that could be replaced or unlinked.
func GenerateVideoFastStart(ctx context.Context, tool string, source *os.File, size int64, sourceDigest, output string) error {
	if !FastStartToolAvailable(tool) || source == nil || !filepath.IsAbs(output) {
		return ErrVideoFastStartIneligible
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	info, err := source.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != size {
		return ErrVideoFastStartIneligible
	}
	wantDigest, err := hex.DecodeString(sourceDigest)
	if err != nil || len(wantDigest) != sha256.Size {
		return ErrVideoFastStartIneligible
	}
	if _, err := os.Lstat(output); !errors.Is(err, os.ErrNotExist) {
		return ErrVideoFastStartIneligible
	}
	layout, err := inspectFastStartLayout(source, size)
	if err != nil {
		return err
	}
	if layout.moovAt < layout.dataEnd || layout.moovAt+layout.moovSize != size {
		return ErrVideoFastStartIneligible
	}
	oldMoov := make([]byte, layout.moovSize)
	if _, err := source.ReadAt(oldMoov, layout.moovAt); err != nil {
		return err
	}
	if err := checkFastStartMoov(oldMoov, oldMoov, layout, 0); err != nil {
		return err
	}
	originalHash, err := fastStartRangeHash(ctx, source, 0, size)
	if err != nil {
		return err
	}
	if !bytes.Equal(originalHash[:], wantDigest) {
		return ErrIntegrity
	}
	toolCall := exec.CommandContext(ctx, tool, "/proc/self/fd/3", output)
	toolCall.ExtraFiles = []*os.File{source}
	toolCall.Env = []string{"LC_ALL=C"}
	if err := toolCall.Run(); err != nil {
		return fmt.Errorf("fast-start utility: %w", err)
	}
	out, err := os.Open(output)
	if err != nil {
		return err
	}
	defer out.Close()
	outInfo, err := out.Stat()
	if err != nil {
		return err
	}
	if !outInfo.Mode().IsRegular() || outInfo.Size() != size {
		return ErrIntegrity
	}
	got, err := inspectFastStartLayout(out, size)
	if err != nil {
		return err
	}
	if got.moovAt != layout.ftypEnd || got.ftypEnd != layout.ftypEnd || got.moovSize != layout.moovSize ||
		got.dataStart != layout.dataStart+layout.moovSize || got.dataEnd != layout.dataEnd+layout.moovSize {
		return ErrIntegrity
	}
	newMoov := make([]byte, got.moovSize)
	if _, err := out.ReadAt(newMoov, got.moovAt); err != nil {
		return err
	}
	// Time tables, edit lists, sample descriptions and all non-offset bytes
	// must be exact. Chunk offsets must move by exactly the media data shift.
	if err := checkFastStartMoov(oldMoov, newMoov, layout, got.dataStart-layout.dataStart); err != nil {
		return err
	}
	fromFtyp, err := fastStartRangeHash(ctx, source, 0, layout.ftypEnd)
	if err != nil {
		return err
	}
	toFtyp, err := fastStartRangeHash(ctx, out, 0, got.ftypEnd)
	if err != nil {
		return err
	}
	fromBody, err := fastStartRangeHash(ctx, source, layout.ftypEnd, layout.moovAt-layout.ftypEnd)
	if err != nil {
		return err
	}
	toBody, err := fastStartRangeHash(ctx, out, got.moovAt+got.moovSize, layout.moovAt-layout.ftypEnd)
	if err != nil {
		return err
	}
	if fromFtyp != toFtyp || fromBody != toBody {
		return ErrIntegrity // Includes the entire original mdat and all non-index payloads.
	}
	unchanged, err := fastStartRangeHash(ctx, source, 0, size)
	if err != nil {
		return err
	}
	if unchanged != originalHash {
		return ErrIntegrity
	}
	return ctx.Err()
}

func fastStartRangeHash(ctx context.Context, r io.ReaderAt, from, size int64) ([sha256.Size]byte, error) {
	h := sha256.New()
	var digest [sha256.Size]byte
	var buf [64 << 10]byte
	for size > 0 {
		if err := ctx.Err(); err != nil {
			return digest, err
		}
		chunk := buf[:min(int64(len(buf)), size)]
		if _, err := r.ReadAt(chunk, from); err != nil {
			return digest, err
		}
		_, _ = h.Write(chunk)
		copied := int64(len(chunk))
		size -= copied
		from += copied
	}
	copy(digest[:], h.Sum(nil))
	return digest, nil
}

type fastStartTrack struct {
	handler, codec string
	offsets        int
	localReference bool
}

func checkFastStartMoov(source, output []byte, layout fastStartLayout, shift int64) error {
	var total, videos, audio int
	var walk func(string, []byte, []byte, *fastStartTrack) error
	walk = func(parent string, a, b []byte, track *fastStartTrack) error {
		seen := map[string]bool{}
		for len(a) > 0 {
			total++
			if total > 256 || len(a) != len(b) || len(a) < 8 || !bytes.Equal(a[:8], b[:8]) {
				return ErrVideoFastStartIneligible
			}
			size := int(binary.BigEndian.Uint32(a[:4]))
			if size < 8 || size > len(a) {
				return ErrVideoFastStartIneligible
			}
			kind := string(a[4:8])
			old, moved := a[8:size], b[8:size]
			a, b = a[size:], b[size:]
			if seen[kind] && kind != "trak" {
				return ErrVideoFastStartIneligible
			}
			seen[kind] = true
			switch {
			case parent == "" && kind == "moov",
				parent == "trak" && kind == "mdia",
				parent == "mdia" && kind == "minf",
				parent == "minf" && (kind == "stbl" || kind == "dinf"):
				if err := walk(kind, old, moved, track); err != nil {
					return err
				}
			case parent == "moov" && kind == "trak":
				var local fastStartTrack
				if err := walk(kind, old, moved, &local); err != nil {
					return err
				}
				if !local.localReference || local.offsets != 1 {
					return ErrVideoFastStartIneligible
				}
				switch {
				case local.handler == "vide" && (local.codec == "avc1" || local.codec == "avc3"):
					videos++
				case local.handler == "soun" && local.codec == "mp4a":
					audio++
				default:
					return ErrVideoFastStartIneligible
				}
			case parent == "stbl" && (kind == "stco" || kind == "co64"):
				if err := checkFastStartOffsets(kind, old, moved, layout, shift); err != nil {
					return err
				}
				track.offsets++
			default:
				if !bytes.Equal(old, moved) {
					return ErrIntegrity
				}
				switch {
				case parent == "mdia" && kind == "hdlr" && len(old) >= 12:
					track.handler = string(old[8:12])
				case parent == "stbl" && kind == "stsd" && len(old) >= 24:
					if binary.BigEndian.Uint32(old[:4]) != 0 || binary.BigEndian.Uint32(old[4:8]) != 1 ||
						int(binary.BigEndian.Uint32(old[8:12])) != len(old)-8 || binary.BigEndian.Uint16(old[22:24]) != 1 {
						return ErrVideoFastStartIneligible
					}
					track.codec = string(old[12:16])
				case parent == "dinf" && kind == "dref" && len(old) == 20:
					if binary.BigEndian.Uint32(old[:4]) != 0 || binary.BigEndian.Uint32(old[4:8]) != 1 ||
						binary.BigEndian.Uint32(old[8:12]) != 12 || string(old[12:16]) != "url " ||
						binary.BigEndian.Uint32(old[16:20]) != 1 {
						return ErrVideoFastStartIneligible
					}
					track.localReference = true
				case parent == "moov" && (kind == "mvhd" || kind == "udta"),
					parent == "trak" && (kind == "tkhd" || kind == "edts"),
					parent == "mdia" && kind == "mdhd",
					parent == "minf" && (kind == "vmhd" || kind == "smhd"),
					parent == "stbl" && fastStartAllowedSampleAtom(kind):
				default:
					return ErrVideoFastStartIneligible
				}
			}
		}
		if len(b) != 0 {
			return ErrIntegrity
		}
		switch parent {
		case "":
			if !seen["moov"] {
				return ErrVideoFastStartIneligible
			}
		case "moov":
			if !seen["mvhd"] || !seen["trak"] {
				return ErrVideoFastStartIneligible
			}
		case "trak":
			if !seen["tkhd"] || !seen["mdia"] {
				return ErrVideoFastStartIneligible
			}
		case "mdia":
			if !seen["mdhd"] || !seen["hdlr"] || !seen["minf"] {
				return ErrVideoFastStartIneligible
			}
		case "minf":
			if !(seen["vmhd"] || seen["smhd"]) || !seen["dinf"] || !seen["stbl"] {
				return ErrVideoFastStartIneligible
			}
		case "dinf":
			if !seen["dref"] {
				return ErrVideoFastStartIneligible
			}
		case "stbl":
			if !seen["stsd"] || !seen["stts"] || !seen["stsc"] || !(seen["stsz"] || seen["stz2"]) {
				return ErrVideoFastStartIneligible
			}
		}
		return nil
	}
	if len(source) != len(output) || len(source) < 8 {
		return ErrVideoFastStartIneligible
	}
	if err := walk("", source, output, nil); err != nil {
		return err
	}
	if videos != 1 || audio > 1 {
		return ErrVideoFastStartIneligible
	}
	return nil
}

func fastStartAllowedSampleAtom(kind string) bool {
	switch kind {
	case "stts", "stss", "ctts", "cslg", "stsc", "stsz", "stz2", "sdtp", "sbgp", "sgpd":
		return true
	default:
		return false
	}
}

func checkFastStartOffsets(kind string, source, output []byte, layout fastStartLayout, shift int64) error {
	width := 4
	if kind == "co64" {
		width = 8
	}
	if len(source) < 8+width || len(source) != len(output) || !bytes.Equal(source[:8], output[:8]) ||
		binary.BigEndian.Uint32(source[:4]) != 0 || (len(source)-8)%width != 0 ||
		int(binary.BigEndian.Uint32(source[4:8])) != (len(source)-8)/width {
		return ErrVideoFastStartIneligible
	}
	value := func(b []byte) uint64 {
		if width == 8 {
			return binary.BigEndian.Uint64(b)
		}
		return uint64(binary.BigEndian.Uint32(b))
	}
	for pos := 8; pos < len(source); pos += width {
		before := value(source[pos:])
		if before < uint64(layout.dataStart) || before >= uint64(layout.dataEnd) {
			return ErrVideoFastStartIneligible
		}
		after := value(output[pos:])
		if shift < 0 || after != before+uint64(shift) {
			return ErrIntegrity
		}
	}
	return nil
}
