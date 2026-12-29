import hashlib
import json
import os
import struct
import subprocess
import sys
import tempfile
import unittest
import zlib
from pathlib import Path

SCRIPT = Path(__file__).with_name("encode.py")


def ffmpeg(*args, data=None):
    return subprocess.run(
        ["ffmpeg", "-v", "error", "-xerror", *args, "pipe:1"],
        input=data, capture_output=True, check=True, timeout=20,
    ).stdout


def raw_pixels(image):
    return ffmpeg("-noautorotate", "-f", "image2pipe", "-i", "pipe:0",
                  "-frames:v", "1", "-f", "rawvideo", data=image)


def marker(kind, payload):
    return b"\xff" + bytes([kind]) + struct.pack(">H", len(payload) + 2) + payload


def chunk(kind, payload):
    return struct.pack(">I", len(payload)) + kind + payload + struct.pack(">I", zlib.crc32(kind + payload))


def png_parts():
    # A 32 x 12 RGBA image with two IDATs, metadata before and after the image.
    header = struct.pack(">IIBBBBB", 32, 12, 8, 6, 0, 0, 0)
    prefix = b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", header) + chunk(b"tEXt", b"Title\0House")
    data = zlib.compress((b"\0" + bytes(range(128))) * 12, 0)
    suffix = chunk(b"tEXt", b"Comment\0Retain me") + chunk(b"IEND", b"")
    return prefix, chunk(b"IDAT", data[:11]) + chunk(b"IDAT", data[11:]), suffix


class EncodeTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.jpeg = ffmpeg("-f", "lavfi", "-i", "testsrc2=size=960x640", "-frames:v", "1",
                          "-q:v", "3", "-huffman", "default", "-f", "mjpeg")

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.source = Path(tmp.name) / "input"
        self.output = Path(tmp.name) / "output"

    def cli(self, source, output, *flags, success=True):
        proc = subprocess.run([sys.executable, str(SCRIPT), *flags, str(source), str(output)],
                              capture_output=True, text=True, timeout=40)
        if success:
            self.assertEqual(proc.returncode, 0, proc.stderr)
            self.assertEqual(len(proc.stdout.splitlines()), 1)
            return json.loads(proc.stdout)
        self.assertNotEqual(proc.returncode, 0)
        self.assertFalse(proc.stdout)
        self.assertIn("encode:", proc.stderr)
        self.assertNotIn("Traceback", proc.stderr)

    def optimize(self, original, fmt, width, height):
        self.source.write_bytes(original)
        result = self.cli(self.source, self.output)
        candidate = self.output.read_bytes()
        self.assertEqual(self.source.read_bytes(), original)
        self.assertEqual((result["format"], result["width"], result["height"]), (fmt, width, height))
        self.assertLess(len(candidate), len(original))
        for key, data in [("original", original), ("candidate", candidate)]:
            self.assertEqual(result[key + "_bytes"], len(data))
            self.assertEqual(result[key + "_sha256"], hashlib.sha256(data).hexdigest())
        pixels = raw_pixels(original)
        self.assertEqual(raw_pixels(candidate), pixels)
        self.assertEqual(result["pixels_sha256"], hashlib.sha256(pixels).hexdigest())
        again = self.output.with_name("second")
        self.assertEqual(self.cli(self.output, again)["method"], "original")
        self.assertEqual(again.read_bytes(), candidate)
        return result["method"], candidate

    def test_jpeg_preserves_orientation_icc_comments_and_absent_jfif(self):
        # Remove ffmpeg's JFIF. jpegtran -copy all alone would create a new one.
        jpeg = self.jpeg
        if jpeg[2:4] == b"\xff\xe0":
            jpeg = jpeg[:2] + jpeg[4 + int.from_bytes(jpeg[4:6], "big"):]
        exif = b"Exif\0\0MM\0*\0\0\0\x08\0\x01\x01\x12\0\x03\0\0\0\x01\0\x06" + bytes(6)
        metadata = (marker(0xe1, exif) + marker(0xe2, b"ICC_PROFILE\0\x01\x01" + bytes(132))
                    + marker(0xef, b"Private\xff\xda") + marker(0xfe, b"Author"))
        original = jpeg[:2] + metadata + jpeg[2:]
        method, candidate = self.optimize(original, "jpeg", 960, 640)
        self.assertEqual(method, "jpegtran-optimize")
        self.assertIn(b"\xff\xc0", candidate)
        self.assertNotIn(b"\xff\xc2", candidate)
        self.assertTrue(candidate.startswith(original[:original.index(b"\xff\xdb")]))
        self.assertNotIn(b"JFIF\0", candidate)

        def canonical(data):
            return subprocess.run(["jpegtran", "-copy", "none", "-optimize"], input=data,
                                  capture_output=True, check=True, timeout=10).stdout

        self.assertEqual(canonical(original), canonical(candidate))

    def test_progressive_is_opt_in(self):
        self.source.write_bytes(self.jpeg)
        result = self.cli(self.source, self.output, "--progressive")
        self.assertEqual(result["method"], "jpegtran-progressive")
        self.assertIn(b"\xff\xc2", self.output.read_bytes())
        self.assertEqual(raw_pixels(self.output.read_bytes()), raw_pixels(self.jpeg))

    def test_jpeg_with_trailing_data_keeps_every_byte(self):
        indexed = self.jpeg[:2] + marker(0xe2, b"MPF\0" + bytes(32)) + self.jpeg[2:]
        for original in (self.jpeg + b"unknown", self.jpeg * 2, indexed):
            with self.subTest(size=len(original)):
                self.source.write_bytes(original)
                self.assertEqual(self.cli(self.source, self.output, "--progressive")["method"], "original")
                self.assertEqual(self.output.read_bytes(), original)
                self.output.unlink()

    def test_png_changes_only_idat(self):
        prefix, data, suffix = png_parts()
        method, candidate = self.optimize(prefix + data + suffix, "png", 32, 12)
        self.assertEqual(method, "png-deflate")
        self.assertTrue(candidate.startswith(prefix))
        self.assertTrue(candidate.endswith(suffix))

    def test_invalid_truncated_oversized_and_crc_errors_leave_no_output(self):
        prefix, data, suffix = png_parts()
        png = prefix + data + suffix
        inflated = prefix + chunk(b"IDAT", zlib.compress(bytes(1_000_000))) + suffix
        sof = self.jpeg.index(b"\xff\xc0")
        oversized = self.jpeg[:sof + 5] + b"\x7f\xff" * 2 + self.jpeg[sof + 9:]
        for data in (b"not a JPEG", self.jpeg[:-2], oversized, png[:-2], inflated,
                     png.replace(b"House", b"Villa")):
            with self.subTest(size=len(data)):
                self.source.write_bytes(data)
                self.cli(self.source, self.output, success=False)
                self.assertFalse(self.output.exists())
                self.assertEqual(self.source.read_bytes(), data)

    def test_file_byte_limit(self):
        with self.source.open("wb") as src:
            src.write(self.jpeg)
            src.truncate(32 * 1024 * 1024 + 1)
        self.cli(self.source, self.output, success=False)
        self.assertFalse(self.output.exists())

    def test_urls_and_existing_outputs_are_rejected(self):
        self.source.write_bytes(self.jpeg)
        self.cli("https://invalid.example/a.jpg", self.output, success=False)
        self.assertFalse(self.output.exists())
        self.cli(self.source, self.source, success=False)
        self.output.symlink_to(self.source)
        self.cli(self.source, self.output, success=False)
        self.assertTrue(self.output.is_symlink())
        self.output.unlink()
        os.link(self.source, self.output)
        self.cli(self.source, self.output, success=False)
        self.assertEqual(self.source.read_bytes(), self.jpeg)
        self.assertTrue(self.source.samefile(self.output))


if __name__ == "__main__":
    unittest.main()
