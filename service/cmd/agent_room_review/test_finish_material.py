from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from PIL import Image, ImageChops, ImageDraw

from harness import digest, write


class MaterialTests(unittest.TestCase):
    def test_material_view_uses_only_bound_3d_inputs_even_if_previous_view_is_pending(self):
        import finish_control as fc
        import finish_material as m
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            key = "R-V1-J2"
            passes = {}
            for name in m.PASSES:
                f = root/(key+"__"+name+".png")
                Image.new("L",m.SIZE,255 if name == "detail" else 128).save(f)
                passes[name] = dict(file=f.name,sha256=digest(f))
            refs = [passes["base"], passes["detail"]]
            job = dict(id=key, material_passes=passes, material_summary=dict(eligible_pixels=100),
                       whitebox_sha256="a"*64, references=refs)
            write(root/(key+".json"),job)
            row = dict(id=key, sequence=2, room="R", job_sha256=digest(root/(key+".json")),
                       whitebox_sha256=job["whitebox_sha256"])
            write(root/"batch.json",dict(rows=[dict(id="R-V1-J1",sequence=1,room="R"),row]))
            candidate = root/(key+"-result.png")
            test = Image.new("L",m.SIZE)
            test.paste(255,(0,0,190,190))
            test.save(candidate)
            receipt = dict(row,file=candidate.name,output_sha256=digest(candidate),references=refs)
            f = root/(key+"-receipt.json")
            write(f,receipt)
            with patch.object(fc,"jobs",return_value=[(row,job)]), \
                    patch.object(fc.codex_image,"generate",return_value=receipt) as run, \
                    patch.object(fc.codex_image,"verify"):
                result = fc.native(root,"digest",key)
                run.assert_called_once_with(root,row,job,references=refs)
                output = m.validate_enhancement(root,job)
                self.assertEqual(digest(output),result["enhanced_sha256"])
                for field, wrong in (("job_sha256","x"*64),("references",[])):
                    f.unlink()
                    write(f,dict(receipt,**{field:wrong}))
                    with self.assertRaises(ValueError):
                        m.validate_enhancement(root,job)
                f.unlink()
                write(f,receipt)
                output.write_bytes(candidate.read_bytes())
                with self.assertRaises(ValueError):
                    m.validate_enhancement(root,job)

    def test_remote_depth_and_external_content_cannot_leak_through_detail_signal(self):
        import finish_material as m
        src = Image.new("RGB",(48,32),(150,150,150))
        allowed = Image.new("L",src.size)
        allowed.paste(255,(10,5,30,25))
        for scale in (1,2):
            a = Image.new("RGB",(48*scale,32*scale),"black")
            b = a.copy()
            b.paste("white",(30*scale,0,48*scale,32*scale))
            self.assertEqual(m.enhance(src,a,allowed).tobytes(),m.enhance(src,b,allowed).tobytes())
        ids = Image.new("I",src.size,1)
        depth = Image.new("I",src.size,16320)
        depth.paste(45000,(24,0,48,32))
        self.assertEqual(m.detail_mask(ids,ids,src,depth,{1}).getpixel((23,16)),0)

    def test_frozen_mask_membership_is_verified_before_dispatch(self):
        import finish_control as fc
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            (folder/"masks").mkdir()
            f = folder/"masks"/"S__A.png"
            f.write_bytes(b"good")
            row = dict(id="S",mask_sha256={"A":digest(f)})
            fc.verify_masks(folder,row)
            f.write_bytes(b"x")
            with self.assertRaises(ValueError):
                fc.verify_masks(folder,row)
            f.unlink()
            with self.assertRaises(ValueError):
                fc.verify_masks(folder,row)

    def test_only_interior_same_surface_pixels_can_be_enhanced(self):
        import finish_material as m
        ids = Image.new("I", (48, 32), 1)
        mat = Image.new("I", ids.size, 4)
        normal = Image.new("RGB", ids.size, (128, 128, 255))
        depth = Image.new("I", ids.size, 1000)
        for image, region, value in [
                (ids,(24, 0, 48, 32),2), (mat,(0, 0, 24, 10),7),
                (normal,(0, 20, 24, 32),(0, 128, 128)),(depth,(12,0,23,32),1600)]:
            image.paste(value, region)
        mask = m.detail_mask(ids, mat, normal, depth, {1})
        for p in [(24,15),(22,15),(11,15),(7,9),(7,20),(30,15),(0,4)]:
            self.assertEqual(mask.getpixel(p),0,p)
        self.assertEqual(mask.getpixel((6,15)),255)
        self.assertFalse(m.detail_mask(ids,mat,normal,depth,set()).getbbox())

    def test_reject_aspect_changes_and_never_copy_new_structure_outside_mask(self):
        import finish_material as m
        src = Image.new("RGB",(48,32),(75,130,142))
        gen = Image.new("RGB",(96,64),"white")
        ImageDraw.Draw(gen).rectangle([0,20,95,30],fill="black")
        mask = Image.new("L",src.size)
        mask.paste(255,(7,7,41,25))
        rendered = m.enhance(src, gen, mask)
        diff = ImageChops.difference(src,rendered)
        self.assertTrue(diff.getbbox())
        self.assertLessEqual(max(b for _,b in diff.getextrema()),12)
        self.assertFalse(Image.composite(diff,Image.new("RGB",src.size),ImageChops.invert(mask)).getbbox())
        with self.assertRaises(ValueError):
            m.enhance(src, gen.crop((1, 0, 96,64)), mask)
        self.assertFalse(ImageChops.difference(src,m.enhance(src,gen,Image.new("L",mask.size))).getbbox())

    def test_job_refuses_modified_material_inputs(self):
        import finish_material as m
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            key = "R-V1-J1"
            passes = {}
            for name in m.PASSES:
                f = root/(key+"__"+name+".png")
                Image.new("L",(4,4)).save(f)
                passes[name] = dict(file=f.name,sha256=digest(f))
            job = dict(id=key,material_passes=passes)
            m.verify(root,job)
            (root/passes["depth"]["file"]).write_bytes(b"x")
            with self.assertRaises(ValueError):
                m.verify(root,job)

    def test_shots_share_owner_finish_and_anchor_by_world_region(self):
        import finish_control as fc
        components = [dict(id="X", kind="partition", rooms=["bath"]),
                      dict(id="W", kind="basin", rooms=["bath"])]
        table = fc.physical_finishes(components)
        self.assertEqual(table["X"]["finish_id"], "partition_oak")
        self.assertEqual(table["W"]["finish_id"], "basin_vessel_oak")
