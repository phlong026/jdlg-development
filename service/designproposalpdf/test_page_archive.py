"""Real render, immutable evidence and an external historical reference."""
import json
import shutil
import subprocess
import sys
import unittest
from pathlib import Path

import page_archive
import page_book
import test_page_book


class ArchiveTests(unittest.TestCase):
    def setUp(self):
        example = test_page_book.PageBookTests()
        example.setUp()
        self.addCleanup(example.doCleanups)
        self.source = example.output
        self.archive = example.root / "frozen"
        self.raster = shutil.which("pdftoppm")
        assets = self.source / "assets"
        assets.mkdir()
        for name, item in example.data["assets"].items():
            target = assets / (name + ".png")
            shutil.copyfile(item["path"], target)
            item["path"] = str(target)
        example._save()
        shutil.copyfile(example.input, self.source / "input.json")
        for number in range(1, 6):
            result = example.invoke("page", number)
            self.assertEqual(result.returncode, 0, result.stderr)
        result = example.invoke("finish")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.expected = json.loads(result.stdout)

    def test_archive_survives_move_and_original_cleanup_but_rejects_a_different_reference(self):
        original = (self.source / "booklet.pdf").read_bytes()
        pin = page_archive.freeze(self.source, self.archive, self.expected, self.raster)
        self.assertEqual((self.source / "booklet.pdf").read_bytes(), original)
        self.assertNotIn(str(self.source), (self.archive / "input.json").read_text())
        self.assertEqual(self.archive.stat().st_mode & 0o077, 0)
        self.assertTrue(all(not (p.stat().st_mode & 0o077) for p in self.archive.rglob("*")))
        with self.assertRaises(FileExistsError):
            page_archive.freeze(self.source, self.archive, self.expected, self.raster)
        shutil.rmtree(self.source)
        moved = self.archive.rename(self.archive.with_name("relocated"))
        self.assertEqual(page_archive.verify(moved, self.expected, pin, self.raster), self.expected)
        for bad in [dict(self.expected, sha256="0"*64), dict(self.expected, checked_pages=4),
                    dict(self.expected, checks=[]), dict(self.expected, links=0)]:
            with self.subTest(reference=bad), self.assertRaises(ValueError):
                page_archive.verify(moved, bad, pin, self.raster)
        with self.assertRaises(ValueError):
            page_archive.verify(moved, self.expected, "0"*64, self.raster)
        for name in ("booklet.pdf", "page-3.pdf", "page-3.json", "page-3.png", "input.json", "assets/0"):
            with self.subTest(name=name):
                file = moved / name
                old = file.read_bytes()
                file.write_bytes(old + b"\n")
                with self.assertRaises(ValueError):
                    page_archive.verify(moved, self.expected, pin, self.raster)
                file.write_bytes(old)
        self.assertEqual((moved / "booklet.pdf").read_bytes(), original)

    def test_freeze_requires_original_book_and_every_receipt_without_following_links(self):
        def reject(reference):
            with self.assertRaises(ValueError):
                page_archive.freeze(self.source, self.archive, reference, self.raster)
            self.assertFalse(self.archive.exists())

        reject(dict(self.expected, sha256="f"*64))
        pdf = self.source / "booklet.pdf"
        pdf.rename(self.source / "saved.pdf")
        reject(self.expected)
        (self.source / "saved.pdf").rename(pdf)
        page = self.source / "page-3.pdf"
        page.rename(self.source / "saved.pdf")
        page.symlink_to("saved.pdf")
        reject(self.expected)
        page.unlink()
        (self.source / "saved.pdf").rename(page)
        receipt = self.source / "page-3.json"
        original = receipt.read_bytes()
        receipt.write_text(json.dumps(dict(json.loads(original), total=4)))
        reject(self.expected)
        receipt.write_bytes(original)
        page.write_bytes(page.read_bytes() + b"\n")
        reject(self.expected)
        self.assertEqual(page_book.digest_file(pdf), self.expected["sha256"])

    def test_replay_captures_both_modes_before_cleanup_and_keeps_external_receipts(self):
        root = self.archive.parent / "private"
        root.mkdir(mode=0o700)
        outputs = self.archive.parent / "output"
        original = (self.source / "booklet.json").read_bytes()

        def capture(mode, dest):
            ref = outputs / mode / "pages-checked" / "booklet.json"
            ref.parent.mkdir(parents=True, exist_ok=True)
            ref.write_bytes(original)
            return subprocess.run([
                sys.executable, "-B", str(Path(page_archive.__file__).resolve()),
                "--freeze-replay", str(self.source), "--archive", str(dest),
                "--reference", str(ref), "--pdftoppm", self.raster,
            ], capture_output=True, timeout=60)

        for mode in ("continuous", "resume"):
            target = root / mode
            result = capture(mode, target)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual((target / "archive.json").read_bytes(), result.stdout)
            self.assertEqual((target / "booklet.json").read_bytes(), original)
            self.assertIn(b'"finish": ' + original, result.stdout)
            self.assertEqual(target.stat().st_mode & 0o077, 0)
            self.assertTrue(all(not (p.stat().st_mode & 0o077) for p in target.rglob("*")))
            self.assertNotEqual(capture(mode, target).returncode, 0)
            self.assertEqual((target / "archive.json").read_bytes(), result.stdout)
        shutil.rmtree(outputs)
        shutil.rmtree(self.source)
        for mode in ("continuous", "resume"):
            target = root / mode
            pin = page_archive.read(target / "archive.json")
            self.assertEqual(pin["finish"], self.expected)
            self.assertEqual(page_archive.verify(target / "archive", page_archive.read(target / "booklet.json"),
                                                pin["manifest_sha256"], self.raster), self.expected)

    def test_replay_rejects_non_private_or_overlapping_destinations_and_incomplete_sources(self):
        root = self.archive.parent / "private"
        root.mkdir(mode=0o700)
        outputs = self.archive.parent / "output"
        ref = outputs / "resume" / "pages-checked" / "booklet.json"
        ref.parent.mkdir(parents=True)
        shutil.copyfile(self.source / "booklet.json", ref)
        unsafe = root.parent / "readable"
        unsafe.mkdir()
        unsafe.chmod(0o755)
        alias = root.parent / "alias"
        alias.symlink_to(root, target_is_directory=True)
        inside = outputs / "private"
        inside.mkdir(mode=0o700)
        for target in (unsafe / "resume", alias / "resume", inside / "resume", root / "continuous"):
            with self.subTest(path=target), self.assertRaises(ValueError):
                page_archive.freeze_replay(self.source, target, ref, self.raster)
            self.assertFalse(target.exists())
        dest = root / "resume"
        original = ref.read_bytes()
        ref.write_bytes(original + b"\n")
        with self.assertRaises(ValueError):
            page_archive.freeze_replay(self.source, dest, ref, self.raster)
        self.assertFalse(dest.exists())
        ref.write_bytes(original)
        (self.source / "page-5.json").unlink()
        with self.assertRaises(ValueError):
            page_archive.freeze_replay(self.source, dest, ref, self.raster)
        self.assertFalse(dest.exists())
