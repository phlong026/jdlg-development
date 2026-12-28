"""Exercise every Poppler entry without relaxing visual checks or timeouts."""
import os
import subprocess
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import page_book
import preflight
import render
from test_render import valid_snapshot


class RasterRuntimeTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name).resolve()
        self.binary = self.root / "bin/override/pdftoppm"
        self.config = self.root / "native/poppler/poppler/etc/fonts/fonts.conf"
        for f in (self.binary, self.config, self.config.parents[2] / "bin/pdftoppm"):
            f.parent.mkdir(parents=True, exist_ok=True)
            f.touch()
        self.pdf = self.root / "input.pdf"
        self.binary = str(self.binary)

    def test_bundled_fonts_apply_to_every_check_without_changing_deadlines(self):
        calls = [
            (lambda: preflight.verify_pixels(self.pdf, SimpleNamespace(sheets=[]), self.binary),
             ["-scale-to", "720", "-gray"], 50),
            (lambda: page_book.preview(self.pdf, self.root / "preview.png", self.binary),
             ["-f", "1", "-l", "1", "-singlefile", "-scale-to-x", "1100", "-scale-to-y", "-1"], 50),
            (lambda: page_book.verify_assembled_pixels(self.pdf, self.root, 2, self.binary, self.root),
             ["-scale-to-x", "1100", "-scale-to-y", "-1"], 120),
        ]
        with patch.dict(os.environ, {"PATH": "/bin"}, clear=True):
            for fn, flags, limit in calls:
                with self.subTest(flags=flags), patch("subprocess.run", side_effect=subprocess.TimeoutExpired(self.binary, limit)) as run:
                    with self.assertRaises(subprocess.TimeoutExpired):
                        fn()
                    args, kw = run.call_args
                    self.assertEqual(args[0][:-2], [self.binary, *flags])
                    self.assertEqual(kw["timeout"], limit)
                    self.assertTrue(kw["check"])
                    self.assertEqual(kw.get("env"), {"PATH": "/bin", "FONTCONFIG_FILE": str(self.config),
                                                   "FONTCONFIG_PATH": str(self.config.parent)})
                    self.assertEqual(dict(os.environ), {"PATH": "/bin"})

    def test_explicit_font_settings_and_regular_installations_are_preserved(self):
        for key in ("FONTCONFIG_FILE", "FONTCONFIG_PATH", "FONTCONFIG_SYSROOT"):
            with self.subTest(key=key), patch.dict(os.environ, {key: "/configured"}, clear=True):
                self.assertIsNone(preflight.raster_environment(self.binary))
        with patch.dict(os.environ, {}, clear=True):
            self.assertIsNone(preflight.raster_environment("/usr/bin/pdftoppm"))
            self.config.unlink()
            self.assertIsNone(preflight.raster_environment(self.binary))

    def test_native_launchers_resolve_only_complete_bundles(self):
        root = self.config.parents[2]
        native = root / "bin/pdftoppm"
        wrapper = root.parent / "bin/pdftoppm"
        wrapper.parent.mkdir()
        wrapper.touch()
        with patch.dict(os.environ, {}, clear=True):
            for executable in (wrapper, native):
                with self.subTest(executable=executable):
                    self.assertEqual(preflight.raster_environment(executable), {
                        "FONTCONFIG_FILE": str(self.config),
                        "FONTCONFIG_PATH": str(self.config.parent),
                    })
            native.unlink()
            self.assertIsNone(preflight.raster_environment(wrapper))
            self.assertIsNone(preflight.raster_environment(self.binary))

    def test_bitmap_timeout_cannot_publish_or_destroy_previous_output(self):
        self.pdf.write_bytes(b"previous")
        with patch("subprocess.run", side_effect=subprocess.TimeoutExpired(self.binary, 50)) as run:
            with self.assertRaises(subprocess.TimeoutExpired):
                render.render(valid_snapshot(), self.pdf, "", self.root, self.binary)
        self.assertEqual(run.call_count, 1)
        self.assertEqual(self.pdf.read_bytes(), b"previous")
