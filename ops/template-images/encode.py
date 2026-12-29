#!/usr/bin/env python3
"""Create a verified, same-format candidate for a single local JPEG or PNG."""

import argparse
import hashlib
import json
import os
import struct
import subprocess
import sys
import tempfile
import zlib
from pathlib import Path

MAX_BYTES = 32 * 1024 * 1024
MAX_PIXELS = 16 * 1024 * 1024
MAX_SIDE = 16384
MAX_SEGMENTS = 16384
PNG_SIGNATURE = b"\x89PNG\r\n\x1a\n"


def check_size(width, height):
    if not (0 < width <= MAX_SIDE and 0 < height <= MAX_SIDE and width * height <= MAX_PIXELS):
        raise ValueError("invalid dimensions or image exceeds size limit")


def run(args, data):
    result = subprocess.run(args, input=data, capture_output=True, timeout=30)
    if result.returncode:
        raise ValueError(f"{args[0]} failed (exit {result.returncode})")
    return result.stdout


def pixel_hash(data, decoder):
    # Hash the decoder's native planes, without EXIF rotation or RGB conversion.
    result = run([
        "ffmpeg", "-v", "error", "-xerror", "-abort_on", "empty_output",
        "-max_pixels", str(MAX_PIXELS), "-err_detect", "explode", "-noautorotate",
        "-threads", "1", "-f", "image2pipe", "-c:v", decoder, "-i", "pipe:0",
        "-frames:v", "1", "-c:v", "rawvideo", "-threads", "1",
        "-f", "hash", "-hash", "sha256", "pipe:1",
    ], data).strip()
    if not result.startswith(b"SHA256=") or len(result) != 71:
        raise ValueError("missing decoded pixel hash")
    return result[7:].decode("ascii")


def jpeg_parts(data):
    """Split APP/COM from the coding stream, including markers between scans."""
    frame = None
    metadata, coding = [], []
    pos = start = 2
    for _ in range(MAX_SEGMENTS):
        if data[pos:pos + 1] != b"\xff":
            break
        while data[pos:pos + 1] == b"\xff":
            pos += 1
        if pos >= len(data):
            break
        kind = data[pos]
        pos += 1
        if kind == 0xd9 and frame:
            coding.append(data[start:pos])
            return frame, b"".join(metadata), b"".join(coding), pos
        length = int.from_bytes(data[pos:pos + 2], "big")
        end = pos + length
        if length < 2 or end > len(data):
            break
        if kind in (0xc0, 0xc1, 0xc2):
            if frame or length < 8:
                break
            frame = data[pos + 2:end]
            height, width = struct.unpack_from(">HH", frame, 1)
            check_size(width, height)
        elif 0xe0 <= kind <= 0xef or kind == 0xfe:
            metadata.append(data[pos - 2:end])
            coding.append(data[start:pos - 2])
            start = end
        pos = end
        if kind == 0xda:
            # Entropy-coded bytes escape FF with 00. Restart markers have no length.
            while True:
                pos = data.find(b"\xff", pos)
                if pos < 0 or pos + 1 >= len(data):
                    raise ValueError("truncated JPEG scan")
                following = data[pos + 1]
                if following != 0 and not 0xd0 <= following <= 0xd7:
                    break
                pos += 2
    raise ValueError("invalid or unsupported JPEG")


def jpegtran(data, progressive=False):
    args = ["jpegtran", "-strict", "-maxscans", "64", "-maxmemory", "256m",
            "-copy", "all", "-optimize"]
    if progressive:
        args.append("-progressive")
    return run(args, data)


def jpeg_candidate(data, progressive):
    frame, metadata, _, end = jpeg_parts(data)
    height, width = struct.unpack_from(">HH", frame, 1)
    pixels = pixel_hash(data[:end], "mjpeg")
    method, best = "original", data
    # An appended image or an MPF index can depend on absolute byte offsets.
    if end == len(data) and b"MPF\0" not in metadata:
        baseline = jpegtran(data)
        for mode in (False, True) if progressive else (False,):
            encoded = jpegtran(data, True) if mode else baseline
            new_frame, _, coding, _ = jpeg_parts(encoded)
            if new_frame != frame:
                raise ValueError("JPEG dimensions, precision or component layout changed")
            # jpegtran may synthesize a JFIF APP0 or rewrite an existing one.
            candidate = b"\xff\xd8" + metadata + coding
            if len(candidate) < len(best):
                best = candidate
                method = "jpegtran-progressive" if mode else "jpegtran-optimize"
        if best is not data:
            # Equal deterministic sequential streams verify quantizers and DCT coefficients.
            if jpeg_parts(best)[1] != metadata or jpegtran(best) != baseline:
                raise ValueError("JPEG metadata or coefficient verification failed")
            if pixel_hash(best, "mjpeg") != pixels:
                raise ValueError("JPEG pixels changed")
    return width, height, method, best, pixels


def png_candidate(data):
    if data[8:16] != b"\0\0\0\rIHDR" or len(data) < 33:
        raise ValueError("invalid PNG header")
    width, height = struct.unpack_from(">II", data, 16)
    check_size(width, height)
    pos, start, end = 8, None, None
    blocks = []
    for _ in range(MAX_SEGMENTS):
        if pos + 12 > len(data):
            raise ValueError("truncated PNG")
        length, kind = struct.unpack_from(">I4s", data, pos)
        crc = pos + 8 + length
        if crc + 4 > len(data) or zlib.crc32(data[pos + 4:crc]) != struct.unpack_from(">I", data, crc)[0]:
            raise ValueError("invalid PNG chunk or checksum")
        if kind == b"IDAT":
            if start is None:
                start = pos
            elif end != pos:
                raise ValueError("nonconsecutive PNG image data")
            blocks.append(data[pos + 8:crc])
            end = crc + 4
        elif kind == b"IEND":
            if length or crc + 4 != len(data) or not blocks:
                raise ValueError("invalid PNG ending")
            break
        elif kind == b"acTL" or (kind == b"IHDR" and pos != 8):
            raise ValueError("only a single PNG image is supported")
        pos = crc + 4
    else:
        raise ValueError("too many PNG chunks")

    inflater = zlib.decompressobj()
    # At most four 16-bit channels, plus filter bytes and Adam7 row padding.
    limit = (width * 8 + 16) * height
    raw = inflater.decompress(b"".join(blocks), limit + 1)
    if len(raw) > limit or not inflater.eof or inflater.unused_data:
        raise ValueError("invalid or oversized PNG image data")
    pixels = pixel_hash(data, "png")
    packed = zlib.compress(raw, 9)
    if len(packed) + 12 >= end - start:
        return width, height, "original", data, pixels
    payload = b"IDAT" + packed
    chunk = struct.pack(">I", len(packed)) + payload + struct.pack(">I", zlib.crc32(payload))
    best = data[:start] + chunk + data[end:]
    if zlib.decompress(packed) != raw or pixel_hash(best, "png") != pixels:
        raise ValueError("PNG verification failed")
    return width, height, "png-deflate", best, pixels


def encode(source, output, progressive=False):
    if "://" in source or "://" in output or not Path(source).is_file():
        raise ValueError("input must be a regular local file and output a local path")
    if os.path.lexists(output):
        raise ValueError("output must not already exist")
    with open(source, "rb") as stream:
        data = stream.read(MAX_BYTES + 1)
    if len(data) > MAX_BYTES:
        raise ValueError("input exceeds 32 MiB")
    if data.startswith(b"\xff\xd8"):
        fmt = "jpeg"
        width, height, method, best, pixels = jpeg_candidate(data, progressive)
    elif data.startswith(PNG_SIGNATURE):
        fmt = "png"
        width, height, method, best, pixels = png_candidate(data)
    else:
        raise ValueError("expected JPEG or PNG")

    # Publish only a complete file. link() also refuses a newly created target.
    with tempfile.NamedTemporaryFile(dir=Path(output).parent) as temp:
        temp.write(best)
        temp.flush()
        os.link(temp.name, output)
    return {
        "format": fmt, "width": width, "height": height, "method": method,
        "original_bytes": len(data), "candidate_bytes": len(best),
        "original_sha256": hashlib.sha256(data).hexdigest(),
        "candidate_sha256": hashlib.sha256(best).hexdigest(), "pixels_sha256": pixels,
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("input")
    parser.add_argument("output", help="new local file, never overwritten")
    parser.add_argument("--progressive", action="store_true",
                        help="also try progressive JPEG (experimental, may decode slower)")
    args = parser.parse_args()
    try:
        print(json.dumps(encode(args.input, args.output, args.progressive)))
    except (OSError, ValueError, zlib.error, subprocess.TimeoutExpired) as exc:
        print(f"encode: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
