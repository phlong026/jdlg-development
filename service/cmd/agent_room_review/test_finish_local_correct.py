from io import BytesIO
import binascii
import json
import struct
import tempfile
import unittest
import zlib
from pathlib import Path
from unittest.mock import patch

from PIL import Image, ImageChops

from harness import digest, write
import finish_local_correct as local
import whitebox as wb


def plan_item():
    return dict(
        component_id="D-1", kind="door",
        capture_request=dict(discriminator_ids=["P-1"]),
        redraw_option=dict(
            region=[0, 70, 18, 100],
            instruction=("只补画独立门套或门框片段并与 P-1 分界。"
                         "当前局部结论为 unknown，重绘必须等待补充拍摄或源几何证据确认。"),
            preserve=["原始相机、透视和画幅边界", "区域外全部像素与构图"]))


def prompt_contract():
    return dict(components=[dict(id="D-1", kind="door")])


def full_contract(shot):
    return dict(
        room="R", label="空间", shot=shot, style="浅橡木", camera={}, required_ids=[],
        components=[dict(
            id="D-1", kind="door", category="doorway", finish_id="door_oak",
            finish="浅橡木门框", fraction=.0057, box=[0, 82, 6.5, 100],
            partial=True, touches_frame=True, occluded_fraction=0)],
        boundaries=[], counts=dict(window=0, door=1), finish_ledger={},
        floor_finish="floor_common_oak", floor_description="木地板",
        consistency=dict(shared_component_ids=[], shared_kinds=[]))


def supplement():
    review = dict(
        status="geometry_evidence_ready", sufficient=True,
        original_effect_evidence=dict(status="unchanged_unknown"),
        next_action="await_separate_effect_generation_authorization",
        supplemental_whitebox=dict(file="whitebox.png", sha256=wb.sha(b"white")),
        masks=[])
    meta = dict(
        directory=Path("supplement"),
        capture=dict(evidence=dict(file="evidence.png", sha256=wb.sha(b"evidence"))),
        review_sha256=wb.sha(b"review"))
    return review, meta


def png_bytes(size, color):
    stream = BytesIO()
    Image.new("RGB", size, color).save(stream, format="PNG")
    return stream.getvalue()


def png_bytes_16bit_rgb(size):
    width, height = size
    def chunk(kind, data):
        return (struct.pack(">I", len(data)) + kind + data +
                struct.pack(">I", binascii.crc32(kind + data) & 0xffffffff))
    rows = b"".join(b"\x00" + b"\x00\x01\x00\x02\x00\x03" * width for _ in range(height))
    return (b"\x89PNG\r\n\x1a\n" +
            chunk(b"IHDR", struct.pack(">IIBBBBB", width, height, 16, 2, 0, 0, 0)) +
            chunk(b"IDAT", zlib.compress(rows)) + chunk(b"IEND", b""))


def fixture(folder, source_bytes=None):
    shot, component = "S-V1-J1", "D-1"
    (folder/"contracts").mkdir()
    (folder/"masks").mkdir()
    whitebox = png_bytes((100, 80), (255, 255, 255))
    current = source_bytes or png_bytes((100, 80), (20, 40, 60))
    (folder/(shot+".png")).write_bytes(whitebox)
    (folder/(shot+"-result.png")).write_bytes(current)
    (folder/"masks"/(shot+"__"+component+".png")).write_bytes(b"mask")
    contract = full_contract(shot)
    write(folder/"contracts"/(shot+".json"), contract)
    contract_sha = digest(folder/"contracts"/(shot+".json"))
    row = dict(
        id=shot, room="R", whitebox_sha256=digest(folder/(shot+".png")),
        contract_sha256=contract_sha, job_sha256="b" * 64)
    resolution = dict(
        version="partial-evidence-v1", shot=shot, label="resolved",
        contract_sha256=contract_sha, whitebox_sha256=row["whitebox_sha256"],
        image=shot+"-result.png", image_sha256=digest(folder/(shot+"-result.png")),
        projection=dict(samples=1, after=.9, after_lift=.6, aspect_changed=False),
        result=dict(
            components=[dict(component_id=component, kind="door", visible="unknown",
                             status="unknown", evidence="局部待核")],
            opening_counts=[], violations=[]),
        focused=[dict(component_id=component, reply=dict(
            present="unknown", extent="cropped", evidence="局部待核"))],
        violations=[], gate={}, decision="review")
    write(folder/(shot+"-resolved-audit.json"), resolution)
    mask_rel = "masks/"+shot+"__"+component+".png"
    plan = local.ff.build_plan(
        row, contract, resolution,
        masks={component: mask_rel},
        mask_hashes={component: digest(folder/mask_rel)},
        resolved_audit_sha256=digest(folder/(shot+"-resolved-audit.json")))
    write(folder/(shot+"-followup-plan.json"), plan)
    write(folder/"batch.json", dict(version="finish-control-v1", count=1, rows=[]))
    supplement_dir = folder/"supplement"
    supplement_dir.mkdir()
    (supplement_dir/"whitebox.png").write_bytes(b"white")
    (supplement_dir/"evidence.png").write_bytes(b"evidence")
    (supplement_dir/"capture-review.json").write_bytes(b"review")
    review, meta = supplement()
    meta["directory"] = supplement_dir
    return dict(
        shot=shot, component=component, whitebox=whitebox, current=current,
        row=row, plan=plan, review=review, meta=meta,
        confirmation_id=local._confirmation_id(
            shot, component, digest(folder/(shot+"-followup-plan.json")),
            digest(folder/(shot+"-resolved-audit.json"))))


class FinishLocalCorrect(unittest.TestCase):
    def test_prompt_keeps_original_camera_and_removes_stale_block(self):
        text = local._prompt(
            prompt_contract(), plan_item(), supplement()[0])
        self.assertIn("第一张是原始冻结白模", text)
        self.assertIn("第三、第四张的机位", text)
        self.assertIn("不得复制", text)
        self.assertNotIn("重绘必须等待", text)
        self.assertIn("唯一允许修改的归一化区域", text)

    def test_one_local_edit_records_three_references_without_touching_source(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            data = fixture(folder)
            shot, component = data["shot"], data["component"]
            whitebox, current = data["whitebox"], data["current"]

            def generate(attempt, image_row, job, references=None):
                self.assertEqual(len(references), 3)
                self.assertNotIn("用户已明确授权一次受控局部修正", job["prompt"])
                self.assertEqual(job["authorization_note"], "用户已明确授权一次受控局部修正")
                self.assertEqual(Path(attempt/(shot+".png")).read_bytes(), whitebox)
                self.assertEqual(Path(attempt/"current.png").read_bytes(), current)
                self.assertEqual(Path(attempt/"supplemental-whitebox.png").read_bytes(), b"white")
                self.assertEqual(Path(attempt/"supplemental-evidence.png").read_bytes(), b"evidence")
                generated = png_bytes((200, 160), (220, 180, 120))
                (attempt/(shot+"-result.png")).write_bytes(generated)
                receipt = dict(output_sha256=digest_bytes(generated))
                write(attempt/(shot+"-receipt.json"), receipt)
                return receipt

            with patch.object(local.fc, "jobs", return_value=[(data["row"], {})]), \
                    patch.object(local.finish_capture, "load_supplemental_review",
                                 return_value=(data["review"], data["meta"])), \
                    patch.object(local.codex_image, "generate", side_effect=generate) as called:
                result = local.correct(
                    folder, "digest", shot, component,
                    "用户已明确授权一次受控局部修正", data["confirmation_id"])
            self.assertEqual(called.call_count, 1)
            self.assertEqual((folder/(shot+"-result.png")).read_bytes(), current)
            output = (folder/(shot+"-local-corrected.png")).read_bytes()
            self.assertEqual(result["output_sha256"], digest_bytes(output))
            with Image.open(BytesIO(output)) as final, Image.open(BytesIO(current)) as source:
                self.assertEqual(final.size, source.size)
                region = data["plan"]["items"][0]["redraw_option"]["region"]
                box = local._allowed_box(source.width, source.height, region)
                outside = sum(
                    ImageChops.difference(source.crop(area), final.crop(area)).getbbox() is not None
                    for area in local._outside_regions(source.width, source.height, box)
                    if area[2] > area[0] and area[3] > area[1])
                self.assertEqual(outside, 0)
            self.assertEqual(result["imagegen_calls"], 1)
            self.assertFalse(result["original_image_modified"])
            self.assertFalse(result["other_shots_modified"])
            self.assertEqual(result["composite"]["outside_changed_pixels"], 0)
            self.assertGreater(result["composite"]["changed_pixels"], 0)
            self.assertEqual(result["raw_generated_sha256"],
                             digest(folder/"local-corrections"/shot/(shot+"-result.png")))

    def test_tampered_plan_region_or_mask_is_rejected_before_generation(self):
        for target in ("plan", "mask"):
            with self.subTest(target=target), tempfile.TemporaryDirectory() as tmp:
                folder = Path(tmp)
                data = fixture(folder)
                if target == "plan":
                    path = folder/(data["shot"]+"-followup-plan.json")
                    plan = json.loads(path.read_text(encoding="utf-8"))
                    plan["items"][0]["redraw_option"]["region"][0] -= 1
                    path.write_text(json.dumps(plan, ensure_ascii=False), encoding="utf-8")
                else:
                    (folder/"masks"/(data["shot"]+"__D-1.png")).write_bytes(b"changed mask")
                with patch.object(local.fc, "jobs", return_value=[(data["row"], {})]), \
                        patch.object(local.finish_capture, "load_supplemental_review",
                                     return_value=(data["review"], data["meta"])), \
                        patch.object(local.codex_image, "generate") as called:
                    with self.assertRaises(ValueError):
                        local.correct(
                            folder, "digest", data["shot"], data["component"],
                            "用户已明确授权一次受控局部修正", data["confirmation_id"])
                called.assert_not_called()

    def test_note_alone_or_wrong_confirmation_cannot_generate(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            data = fixture(folder)
            with patch.object(local.fc, "jobs", return_value=[(data["row"], {})]):
                prepared = local.confirmation(
                    folder, "digest", data["shot"], data["component"])
            self.assertEqual(prepared["imagegen_calls"], 0)
            self.assertEqual(prepared["confirmation_id"], data["confirmation_id"])
            with patch.object(local.fc, "jobs", return_value=[(data["row"], {})]), \
                    patch.object(local.finish_capture, "load_supplemental_review",
                                 return_value=(data["review"], data["meta"])), \
                    patch.object(local.codex_image, "generate") as called:
                with self.assertRaises(ValueError):
                    local.correct(
                        folder, "digest", data["shot"], data["component"],
                        "用户明确授权本次局部修正", "LC-wrong")
            called.assert_not_called()

    def test_pixel_composite_is_bounded_and_records_change(self):
        source = png_bytes((100, 80), (10, 20, 30))
        generated = png_bytes((200, 160), (200, 150, 100))
        output, meta = local._composite_local(source, generated, [20, 20, 80, 80])
        self.assertEqual(meta["outside_changed_pixels"], 0)
        self.assertGreater(meta["changed_pixels"], 0)
        self.assertEqual(meta["resized_to"], [100, 80])
        with Image.open(BytesIO(output)) as final, Image.open(BytesIO(source)) as original:
            self.assertEqual(final.size, (100, 80))
            changed = 0
            for y in range(80):
                for x in range(100):
                    inside = (
                        20 <= (x + .5) * 100 / 100 <= 80 and
                        20 <= (y + .5) * 100 / 80 <= 80)
                    different = final.getpixel((x, y)) != original.getpixel((x, y))
                    if different:
                        self.assertTrue(inside)
                        changed += 1
                    if not inside:
                        self.assertEqual(final.getpixel((x, y)), original.getpixel((x, y)))
            self.assertGreater(changed, 0)

    def test_pixel_composite_rejects_aspect_change_or_noop(self):
        source = png_bytes((100, 80), (10, 20, 30))
        with self.assertRaises(ValueError):
            local._composite_local(source, png_bytes((100, 100), (90, 90, 90)), [20, 20, 80, 80])
        with self.assertRaises(ValueError):
            local._composite_local(source, source, [20, 20, 80, 80])

    def test_transparent_or_16bit_source_is_rejected_before_generation(self):
        rgba_stream = BytesIO()
        Image.new("RGBA", (100, 80), (20, 40, 60, 128)).save(rgba_stream, format="PNG")
        bad_sources = (("rgba", rgba_stream.getvalue()),
                       ("rgb16", png_bytes_16bit_rgb((100, 80))))
        for name, source in bad_sources:
            with self.subTest(kind=name), tempfile.TemporaryDirectory() as tmp:
                folder = Path(tmp)
                data = fixture(folder, source_bytes=source)
                with patch.object(local.fc, "jobs", return_value=[(data["row"], {})]), \
                        patch.object(local.finish_capture, "load_supplemental_review",
                                     return_value=(data["review"], data["meta"])), \
                        patch.object(local.codex_image, "generate") as called:
                    with self.assertRaises(ValueError):
                        local.correct(
                            folder, "digest", data["shot"], data["component"],
                            "用户明确授权本次受控局部修正", data["confirmation_id"])
                called.assert_not_called()

    def test_not_ready_supplement_cannot_generate(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            data = fixture(folder)
            shot, review = data["shot"], data["review"]
            review["status"] = "needs_replan"
            with patch.object(local.fc, "jobs", return_value=[(data["row"], {})]), \
                    patch.object(local.finish_capture, "load_supplemental_review",
                                 return_value=(review, data["meta"])), \
                    patch.object(local.codex_image, "generate") as called:
                with self.assertRaises(ValueError):
                    local.correct(
                        folder, "digest", shot, "D-1",
                        "用户已明确授权一次受控局部修正", data["confirmation_id"])
            called.assert_not_called()


def digest_bytes(raw):
    import hashlib
    return hashlib.sha256(raw).hexdigest()


if __name__ == "__main__":
    unittest.main()
