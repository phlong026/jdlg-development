"""Image identity and exact pixel checks for the frozen-page assembler."""
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest import mock

from PIL import Image
from pypdf.generic import EncodedStreamObject, NameObject, NumberObject

import page_book


class BookImageTests(unittest.TestCase):
    def test_repeated_streams_are_decoded_once_without_conflating_distinct_images(self):
        def image(stream, decoded, color="/DeviceRGB", filter_name="/FlateDecode"):
            obj = EncodedStreamObject()
            obj[NameObject("/Subtype")] = NameObject("/Image")
            obj[NameObject("/ColorSpace")] = NameObject(color)
            obj[NameObject("/Filter")] = NameObject(filter_name)
            obj[NameObject("/Width")] = NumberObject(10)
            obj[NameObject("/Height")] = NumberObject(12)
            obj._data = stream
            obj.get_data = mock.Mock(return_value=decoded)
            return obj

        original = image(b"abc", b"pixels")
        duplicate = image(b"abc", b"pixels")
        changed = image(b"abd", b"new")
        different_filter = image(b"abc", b"other", filter_name="/DCTDecode")
        different_color = image(b"abc", b"pixels", color="/DeviceGray")
        alternate_encoding = image(b"xxx", b"pixels")
        resources = [original, duplicate, changed, different_filter,
                     different_color, alternate_encoding]
        pages = [{"/Resources": {"/XObject": SimpleNamespace(
            get_object=lambda obj=obj: obj)}} for obj in [{"/Photo": value} for value in resources]]
        page_book.deduplicate_images(SimpleNamespace(pages=pages))
        actual = [page["/Resources"]["/XObject"].get_object()["/Photo"] for page in pages]
        for index, item in enumerate(actual):
            self.assertIs(item, original if index in (1, 5) else resources[index])
        self.assertEqual(original.get_data.call_count + duplicate.get_data.call_count, 1)

    def test_one_channel_one_pixel_difference_on_last_page_still_fails(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            original = Image.new("RGB", (1100, 710), "#584c70")
            for n in (1, 2):
                original.save(root / f"page-{n}.png")
                original.save(root / f"booklet-page-{n}.ppm")
            original.putpixel((1099, 709), (88, 76, 113))
            original.save(root / "booklet-page-2.ppm")
            with mock.patch.object(page_book.subprocess, "run"):
                with self.assertRaisesRegex(ValueError, "changed checked page pixels: 2"):
                    page_book.verify_assembled_pixels(root / "book.pdf", root, 2, "/bin/true", root)
