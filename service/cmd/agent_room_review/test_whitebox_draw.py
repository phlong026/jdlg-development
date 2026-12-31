import unittest

import whitebox_draw as draw


class ShotTests(unittest.TestCase):
    def test_request_keeps_geometry_and_distinct_instances(self):
        r = dict(label="开放工坊",points=[dict(kind="desk",part=4,component="F8"),
                                      dict(kind="desk",part=7,component="F9")])
        s = dict(camera=dict(FOV=76,Eye=[1,1,1.32]),quality=dict(targets=[dict(index=7),dict(index=4)]))
        prompt,subjects,parts = draw.guidance(r,s,"明亮原木")
        self.assertIn("1.32",prompt)
        self.assertIn("76",prompt)
        self.assertIn("明亮原木",prompt)
        self.assertEqual(subjects,["desk","desk"])
        self.assertEqual(parts,["F9","F8"])
        s["quality"]["targets"][0]["index"]=2
        with self.assertRaises(ValueError):
            draw.guidance(r,s,"明亮原木")

    def test_no_partial_unresolved_or_failed_generation(self):
        r=dict(mode="single",context_ok=True,joint_ok=True,unresolved_edges=[])
        draw.eligible(r)
        for k,v in [("mode","detail"),("joint_ok",False),("context_ok",False),("unresolved_edges",["A"])]:
            with self.assertRaises(ValueError):
                draw.eligible(dict(r,**{k:v}))

    def test_duplicate_room_and_count_mismatch_are_rejected(self):
        for rooms,n in ((["a","a"],2),(["a","b"],1),(["../b"],1),([],1)):
            with self.assertRaises(ValueError):
                draw.scope(rooms,n)

    def test_job_digest_and_non_replayable_one_image_binding(self):
        from harness import write, digest
        from tempfile import TemporaryDirectory
        from pathlib import Path
        with TemporaryDirectory() as d:
            root = Path(d)
            key="A-V2-J1"
            ref=root/(key+".png")
            ref.write_bytes(b"fixture")
            job=root/(key+".json")
            write(job,dict(id=key,prompt="test",whitebox=ref.name,whitebox_sha256=digest(ref)))
            row=dict(id=key,room="A",job_sha256=digest(job),whitebox_sha256=digest(ref))
            stamp=root/"batch.json"
            write(stamp,dict(version="whitebox-draw-v1",count=1,rows=[row]))
            receipt=digest(stamp)
            self.assertEqual(draw.jobs(root,receipt)[0][0],row)
            with self.assertRaises(ValueError):
                draw.jobs(root,"0"*64)
            ref.write_bytes(b"swapped")
            with self.assertRaises(ValueError):
                draw.jobs(root,receipt)
            ref.write_bytes(b"fixture")
            job.write_bytes(job.read_bytes()+b" ")
            with self.assertRaises(ValueError):
                draw.jobs(root,receipt)

    def test_partial_or_swapped_receipt_is_not_an_image(self):
        from harness import write,digest
        from tempfile import TemporaryDirectory
        from pathlib import Path
        with TemporaryDirectory() as d:
            root=Path(d)
            row=dict(id="P3",job_sha256="A",whitebox_sha256="B")
            dest=root/"P3-result.png"
            dest.write_bytes(b"test")
            receipt=dict(row,state="generated",file=dest.name,output_sha256=digest(dest))
            self.assertEqual(draw.confirmed(root,row,receipt),dest)
            for k,v in (("state","unresolved"),("file","../out.png"),("job_sha256","bad"),
                        ("whitebox_sha256","bad"),("id","P4"),("output_sha256","0")):
                with self.assertRaises(ValueError):
                    draw.confirmed(root,row,dict(receipt,**{k:v}))

    def test_cross_project_pdf_and_plan_mismatch(self):
        from harness import write, digest
        from tempfile import TemporaryDirectory
        from pathlib import Path
        from unittest.mock import patch
        with TemporaryDirectory() as tmp:
            p=Path(tmp)
            (p/"input.pdf").write_bytes(b"source")
            receipt=dict(input_sha256=digest(p/"input.pdf"),pages=[8])
            r=dict(floors=[dict(id="D5P8",size=[500,700],page="D5P8.png",rooms=["D5P8R6"])])
            write(p/"report.json",r)
            batch=dict(review_sha256=digest(p/"report.json"),rows=[dict(room="D5P8R6")])
            (p/"D5P8.png").write_bytes(b"image")
            with patch("whitebox_draw.subprocess.run") as render:
                render.side_effect=lambda args,**kw:Path(args[-1]+".png").write_bytes(b"wrong image")
                with self.assertRaises(ValueError):
                    draw.verify_project(p,batch,receipt,p/"input.pdf")
                render.side_effect=lambda args,**kw:Path(args[-1]+".png").write_bytes(b"image")
                draw.verify_project(p,batch,receipt,p/"input.pdf")
                with self.assertRaises(ValueError):
                    draw.verify_project(p,batch,dict(receipt,input_sha256="other"),p/"input.pdf")
