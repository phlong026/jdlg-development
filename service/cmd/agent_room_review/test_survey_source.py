import copy
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest

from pypdf import PdfWriter

import survey_source as src
from whitebox import sha


class SourceTest(unittest.TestCase):
    def setUp(self):
        tmp = TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.doc = self.root / "input.pdf"
        self.writer = PdfWriter()
        self.writer.add_blank_page(width=322, height=480)
        self.writer.add_blank_page(width=480, height=322)
        self.make_document()
        self.measured = self.root / "measured"
        self.current = self.root / "current"
        self.current.mkdir()
        self.worker = self.current / "D3P2.png"
        self.worker.write_bytes(src.poppler(self.doc, 2, 960))
        self.pages = {"D3P2": dict(sha256=sha(src.poppler(self.doc, 2, 480)), size=[480,322])}

    def make_document(self):
        self.writer.write(str(self.doc))
        self.docs = {"D3": (self.doc, sha(self.doc.read_bytes()))}

    def register(self):
        return src.register(self.docs, self.pages, self.current, self.measured)

    def test_original_page_is_reproduced_twice_with_its_own_binding(self):
        page = self.register()["D3P2"]
        self.assertEqual(page["number"], 2)
        self.assertEqual(page["document_sha256"], self.docs["D3"][1])
        self.assertEqual(page["survey"], self.pages["D3P2"])
        self.assertEqual(page["worker"], dict(sha256=sha(self.worker.read_bytes()), size=[960,644]))
        self.assertNotEqual(page["survey"]["sha256"],page["worker"]["sha256"])
        self.assertEqual(sha((self.measured / self.worker.name).read_bytes()), page["survey"]["sha256"])

    def test_wrong_page_and_reencoded_png_are_never_evidence(self):
        def reject():
            with self.assertRaises(ValueError):
                self.register()
        original = self.worker.read_bytes()
        self.worker.write_bytes(src.poppler(self.doc,1,960))
        reject()
        self.worker.write_bytes(original+b"append")
        reject()
        self.worker.write_bytes(original)
        self.pages["D3P2"]["sha256"] = sha(original)
        reject()
        self.doc.write_bytes(self.doc.read_bytes()+b"\n")
        reject()

    def test_crop_difference_and_alias_are_rejected(self):
        self.writer.pages[1].cropbox.lower_left = (12, 6)
        self.make_document()
        self.pages["D3P2"]["sha256"] = sha(src.poppler(self.doc, 2, 480))
        self.worker.write_bytes(src.poppler(self.doc,2,960))
        with self.assertRaises(ValueError):
            self.register()
        self.pages["D03P2"] = self.pages.pop("D3P2")
        with self.assertRaises(ValueError):
            self.register()

    def test_reproject_all_coordinate_families_and_preserve_immutable_measurement(self):
        binding = self.register()
        p, q = [100,80], [150,96]
        detail = dict(clear_zones=[p+q], partitions=[[p,q]], band=p+q, split_x=125)
        row = dict(plan_id="D3P2", page_sha256=self.pages["D3P2"]["sha256"], box={"x":.25},
                   structure=dict(width=480,height=322,detail=detail,survey2=detail),
                   camera=dict(polygon=[p,q],origins=[q],targets=[dict(point=p)],blockers=[[p,q]]),
                   shared=[dict(width=480,height=322,start=p,end=q)],replan={"locate":{"wet_door":p}})
        old = copy.deepcopy(row)
        v = src.project_room(row, binding["D3P2"])
        self.assertEqual(row,old)
        self.assertEqual(v["page_sha256"],sha(self.worker.read_bytes()))
        self.assertEqual(v["box"],row["box"])
        self.assertEqual(v["structure"]["survey2"]["clear_zones"],[[200,160,300,192]])
        self.assertEqual(v["structure"]["detail"]["split_x"],250)
        self.assertEqual(v["camera"]["targets"][0]["point"],[200,160])
        self.assertEqual(v["camera"]["blockers"][0],[[200,160],[300,192]])
        self.assertEqual(v["shared"][0],dict(width=960,height=644,start=[200,160],end=[300,192]))
        self.assertEqual(v["replan"]["locate"]["wet_door"],[200,160])
        row["page_sha256"]=sha(b"other")
        with self.assertRaises(ValueError):
            src.project_room(row,binding["D3P2"])
