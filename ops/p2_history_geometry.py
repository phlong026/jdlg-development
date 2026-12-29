"""Read-only regressions for 834afcf8 using the existing private four-floor fixtures.

Run with the same three positional arguments as audit_agent_geometry_replay.py.
The damaged ink and the obsolete PDF object exist only in memory.
"""
import sys
import unittest
from pathlib import Path
from unittest.mock import patch

import audit_agent_geometry_replay as audit


class GeometryReplay(unittest.TestCase):
    def test_expanded_room_list_requires_both_known_manifests(self):
        original, current = b'original', b'current'
        with patch.object(audit, 'ROOM_INPUTS', (audit.sha(original), audit.sha(current))):
            rooms = audit.approved_rooms(original, current)
            self.assertEqual(len(rooms), 19)
            self.assertEqual(rooms[7], 'D1P1R1')
            self.assertEqual(rooms[29], 'D1P5R3')
            for before, after in [(b'other', current), (original, b'other'), (current, original)]:
                self.assertEqual(audit.approved_rooms(before, after),
                                 {12: 'D1P1R6', 18: 'D1P2R6', 21: 'D1P4R2', 25: 'D1P4R6', 27: 'D1P5R1'})

    def test_review_label_cannot_cross_fixture_versions(self):
        for rooms, expected, wrong in [(audit.ROOM_REVISIONS, '空间布局及尺寸待核', '效果图尺寸待核'),
                                       (audit.REVISIONS, '效果图尺寸待核', '空间布局及尺寸待核')]:
            audit.check_cover(rooms, expected)
            for invalid in (wrong, '', '设计参考'):
                with self.assertRaisesRegex(ValueError, 'missing review label'):
                    audit.check_cover(rooms, invalid)

    def test_continuous_and_resumed_exports_match(self):
        result = audit.inspect(*self.fixture)
        self.assertEqual(result["identical_pages"], 30)
        self.assertEqual(result["registered_numbers_per_workflow"], [25, 29, 30, 27])
        for mode in ("continuous", "resume"):
            self.assertEqual(result[mode]["matched_images"], 27)
            self.assertEqual(result[mode]["old_images"], 0)

    def test_one_changed_ink_sample_is_rejected(self):
        # Use real PDF pixels and coordinates. Simulate one faulty decoder read
        # without modifying any page, original drawing or export on disk.
        original, _, comparison = self.fixture
        page = audit.PdfReader(comparison, strict=True).pages[1]
        (width, height, digest), *_ = audit.embedded(page)[0]
        streams = page["/Resources"]["/XObject"].values()
        data = next(obj.get_object().get_data() for obj in streams
                    if audit.sha(obj.get_object().get_data()) == digest)
        reference = audit.Image.frombytes("RGB", (width, height), data)
        plan = reference.copy()

        def faulty_samples():
            changed = False
            for pixel in reference.getdata():
                if not changed and min(pixel) < 255:
                    pixel, changed = (255, 255, 255), True
                yield pixel

        with audit.fitz.open(original / "input.pdf") as raw:
            self.assertEqual(audit.check_strokes(reference, plan, raw[0]), 25)
            with patch.object(plan, "getdata", faulty_samples):
                with self.assertRaisesRegex(ValueError, "changed original stroke"):
                    audit.check_strokes(reference, plan, raw[0])

    def test_undrawn_old_image_in_pdf_index_is_rejected(self):
        original, _, _ = self.fixture
        real_reader = audit.PdfReader

        # The old image is still stored in the PDF but no page draws it.
        # Current page pixels, links and receipts therefore remain identical.
        class OldImage(dict):
            def get_data(self):
                return pixels

        with audit.Image.open(original / "D1P1.png") as old:
            pixels = old.convert("RGB").tobytes()
            hidden = OldImage({"/Subtype": "/Image", "/Width": old.width, "/Height": old.height})

        def with_stale_object(path, **kwargs):
            doc = real_reader(path, **kwargs)
            if path.name == "booklet.pdf":
                extra = max(index for entries in doc.xref.values() for index in entries) + 1
                doc.xref[0][extra] = 0
                get = doc.get_object
                doc.get_object = lambda obj: hidden if getattr(obj, "idnum", None) == extra else get(obj)
            return doc

        with patch.object(audit, "PdfReader", with_stale_object):
            with self.assertRaisesRegex(ValueError, "hidden old images"):
                audit.inspect(*self.fixture)


if __name__ == "__main__":
    if len(sys.argv) != 4:
        raise SystemExit(__doc__)
    GeometryReplay.fixture = tuple(map(Path, sys.argv[1:]))
    original, replay, _ = GeometryReplay.fixture
    print("fixture-sha256", audit.sha((original / "manifest.json").read_bytes()),
          audit.sha((replay / "fixture" / "manifest.json").read_bytes()), flush=True)
    unittest.main(argv=sys.argv[:1], verbosity=2)
