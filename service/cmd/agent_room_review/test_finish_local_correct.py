from io import BytesIO
import binascii
import json
import struct
import tempfile
import unittest
import zlib
from pathlib import Path
from unittest.mock import patch

from PIL import Image, ImageChops, ImageDraw

from harness import digest, write
import finish_local_correct as local
import finish_local_geometry as geometry
import finish_local_offline as offline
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
    target_box = (1, 57, 15, 78)
    mask = Image.new("L", (100, 80), 0)
    mask.paste(255, target_box)
    pixels = geometry.mask_metrics(mask)["pixels"]
    review = dict(
        status="geometry_evidence_ready", sufficient=True,
        original_effect_evidence=dict(status="unchanged_unknown"),
        next_action="await_separate_effect_generation_authorization",
        supplemental_whitebox=dict(file="whitebox.png", sha256=wb.sha(b"white")),
        masks=[])
    meta = dict(
        directory=Path("supplement"),
        capture=dict(
            evidence=dict(file="evidence.png", sha256=wb.sha(b"evidence")),
            selected=dict(
                target=dict(index=42),
                planner=dict(original=dict(targets=[dict(
                    index=42, pixels=pixels, fraction=pixels/(100*80),
                    in_frame=.96, unoccluded=.92)])))),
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
    component_mask = Image.new("L", (100, 80), 0)
    component_mask.paste(255, (1, 57, 15, 78))
    (folder/"masks"/(shot+"__"+component+".png")).write_bytes(
        geometry.encode_mask(component_mask))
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
        row=row, plan=plan, review=review, meta=meta)


def prepared(folder, data):
    with patch.object(local.fc, "jobs", return_value=[(data["row"], {})]), \
            patch.object(local.finish_capture, "load_supplemental_review",
                         return_value=(data["review"], data["meta"])):
        return local.confirmation(
            folder, "digest", data["shot"], data["component"])


class FinishLocalCorrect(unittest.TestCase):
    def test_prompt_keeps_original_camera_and_removes_stale_block(self):
        text = local._prompt(
            prompt_contract(), plan_item(), supplement()[0])
        self.assertIn("第一张是原始冻结白模", text)
        self.assertIn("第三张是原镜头控制图", text)
        self.assertIn("洋红色是唯一目标掩膜", text)
        self.assertIn("第三、第四张的机位", text)
        self.assertIn("不得复制", text)
        self.assertNotIn("重绘必须等待", text)
        self.assertIn("只是粗略上下文，不是修改权限", text)
        self.assertIn("目标掩膜和与其相接的绿色窄边界带", text)

    def test_one_local_edit_uses_masks_control_map_and_structural_gate(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            data = fixture(folder)
            shot, component = data["shot"], data["component"]
            whitebox, current = data["whitebox"], data["current"]
            prepared_confirmation = prepared(folder, data)
            self.assertEqual(
                prepared_confirmation["status"], "ready_for_bounded_local_edit")

            def generate(attempt, image_row, job, references=None):
                self.assertEqual(len(references), 3)
                self.assertEqual(
                    [ref["file"] for ref in references],
                    ["current.png", "original-control.png",
                     "supplemental-whitebox.png"])
                self.assertNotIn("用户已明确授权一次受控局部修正", job["prompt"])
                self.assertEqual(job["authorization_note"], "用户已明确授权一次受控局部修正")
                self.assertEqual(Path(attempt/(shot+".png")).read_bytes(), whitebox)
                self.assertEqual(Path(attempt/"current.png").read_bytes(), current)
                self.assertTrue((attempt/"original-control.png").is_file())
                self.assertTrue((attempt/"permission-allowed.png").is_file())
                self.assertEqual(Path(attempt/"supplemental-whitebox.png").read_bytes(), b"white")
                self.assertEqual(Path(attempt/"supplemental-evidence.png").read_bytes(), b"evidence")
                generated = png_bytes((200, 160), (220, 180, 120))
                with Image.open(BytesIO(generated)) as canvas:
                    edited = canvas.copy()
                ImageDraw.Draw(edited).rectangle(
                    (10, 128, 23, 147), fill=(20, 20, 20))
                stream = BytesIO()
                edited.save(stream, format="PNG")
                generated = stream.getvalue()
                (attempt/(shot+"-result.png")).write_bytes(generated)
                receipt = dict(
                    id=shot, job_sha256=image_row["job_sha256"],
                    whitebox_sha256=image_row["whitebox_sha256"],
                    output_sha256=digest_bytes(generated),
                    file=shot+"-result.png", references=references)
                write(attempt/(shot+"-receipt.json"), receipt)
                return receipt

            with patch.object(local.fc, "jobs", return_value=[(data["row"], {})]), \
                    patch.object(local.finish_capture, "load_supplemental_review",
                                 return_value=(data["review"], data["meta"])), \
                    patch.object(local.codex_image, "generate", side_effect=generate) as called:
                result = local.correct(
                    folder, "digest", shot, component,
                    "用户已明确授权一次受控局部修正",
                    prepared_confirmation["confirmation_id"])
            self.assertEqual(called.call_count, 1)
            self.assertEqual((folder/(shot+"-result.png")).read_bytes(), current)
            output = (folder/(shot+"-local-corrected.png")).read_bytes()
            self.assertEqual(result["output_sha256"], digest_bytes(output))
            with Image.open(BytesIO(output)) as final, Image.open(BytesIO(current)) as source:
                self.assertEqual(final.size, source.size)
                allowed = geometry.decode_mask(
                    (folder/"local-corrections"/shot/"permission-allowed.png").read_bytes())
                outside_mask = ImageChops.multiply(
                    geometry.changed_mask(source, final),
                    ImageChops.invert(allowed))
                outside = outside_mask.getbbox() is not None
                self.assertEqual(outside, 0)
            self.assertEqual(result["imagegen_calls"], 1)
            self.assertFalse(result["original_image_modified"])
            self.assertFalse(result["other_shots_modified"])
            self.assertEqual(result["composite"]["outside_changed_pixels"], 0)
            self.assertGreater(result["composite"]["changed_pixels"], 0)
            self.assertEqual(result["raw_generated_sha256"],
                             digest(folder/"local-corrections"/shot/(shot+"-result.png")))
            self.assertEqual(result["version"], "local-supplemental-correction-v2")
            self.assertTrue(
                result["structural_check"]["pass"], result["structural_check"])
            self.assertEqual(
                result["permission"]["artifacts"]["allowed_mask"]["pixels"],
                result["composite"]["allowed_pixels"])

            with patch.object(local.fc, "jobs", return_value=[(data["row"], {})]), \
                    patch.object(local.finish_capture, "load_supplemental_review",
                                 return_value=(data["review"], data["meta"])), \
                    patch.object(local.codex_image, "verify") as verify:
                gate = local.evaluate_structural_gate(
                    folder, "digest", shot, result)
            self.assertTrue(gate["pass"])
            verify.assert_called_once()
            for summary in (
                    "followup_plan_sha256", "resolved_audit_sha256",
                    "contract_sha256", "source_whitebox_sha256",
                    "supplemental_whitebox_sha256",
                    "supplemental_evidence_sha256",
                    "supplemental_review_sha256",
                    "job_sha256", "receipt_sha256"):
                with self.subTest(summary=summary):
                    tampered = json.loads(json.dumps(result))
                    tampered[summary] = "0" * 64
                    with patch.object(
                            local.fc, "jobs",
                            return_value=[(data["row"], {})]), \
                            patch.object(
                                local.finish_capture,
                                "load_supplemental_review",
                                return_value=(data["review"], data["meta"])), \
                            patch.object(local.codex_image, "verify"):
                        with self.assertRaises(ValueError):
                            local.evaluate_structural_gate(
                                folder, "digest", shot, tampered)

    def test_tampered_plan_region_or_mask_is_rejected_before_generation(self):
        for target in ("plan", "mask"):
            with self.subTest(target=target), tempfile.TemporaryDirectory() as tmp:
                folder = Path(tmp)
                data = fixture(folder)
                prepared_confirmation = prepared(folder, data)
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
                            "用户已明确授权一次受控局部修正",
                            prepared_confirmation["confirmation_id"])
                called.assert_not_called()

    def test_protects_unlisted_same_camera_surfaces_and_checks_the_full_inventory(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            data = fixture(folder)
            prefix = data["shot"] + "__"
            target = folder/"masks"/(prefix+"D-1.png")
            wall = folder/"masks"/(prefix+"W-4.png")
            unknown = Image.new("L", (100, 80))
            unknown.paste(255, (15, 0, 100, 80))
            wall.write_bytes(geometry.encode_mask(unknown))
            (folder/"masks"/"other__wall.png").write_bytes(b"unrelated")
            result = prepared(folder, data)
            self.assertEqual(result["permission"]["protected_pixels"], 85 * 80)
            self.assertEqual(result["permission"]["boundary_pixels"], 0)
            data["row"]["mask_sha256"] = {
                "D-1": digest(target), "W-4": digest(wall)}
            bound = prepared(folder, data)
            self.assertEqual(bound["permission"]["protected_pixels"], 85 * 80)
            self.assertGreater(bound["permission"]["boundary_pixels"], 0)
            self.assertNotEqual(result["confirmation_id"], bound["confirmation_id"])
            wall.write_bytes(geometry.encode_mask(Image.new("L", (100, 80))))
            with self.assertRaisesRegex(ValueError, "mask"):
                prepared(folder, data)
            wall.unlink()
            with self.assertRaisesRegex(ValueError, "mask"):
                prepared(folder, data)

    def test_legacy_permission_is_retained_without_issuing_new_acceptance(self):
        manifest = dict(shot="S", version="local-supplemental-correction-v2",
                        permission=dict(version="local-edit-permission-v1"))
        result = local.evaluate_structural_gate(None, "digest", "S", manifest)
        self.assertFalse(result["pass"])
        self.assertEqual(result["status"], "legacy_permission_requires_projection_replay")

    def test_near_clipped_surface_is_not_editable_even_with_optimistic_metrics(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            data = fixture(folder)
            target = folder/"masks"/(data["shot"]+"__D-1.png")
            data["row"]["mask_sha256"] = {"D-1": digest(target)}
            with patch.object(local.fc, "jobs", return_value=[(data["row"], {})]), \
                    patch.object(local.finish_capture, "load_supplemental_review",
                                 return_value=(data["review"], data["meta"])):
                context = local._load_plan(folder, "digest", data["shot"], data["component"])
                context["contract"]["components"][0]["surface"] = {"near_clipped": True}
                result = local._geometry_context(context)
            self.assertFalse(result["feasibility"]["feasible"])
            self.assertIn("target_clear_of_near_plane", result["feasibility"]["reasons"])

    def test_below_projection_size_source_never_calls_imagegen(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            data = fixture(folder, png_bytes((50, 40), (120, 65, 30)))
            confirmation = prepared(folder, data)
            with patch.object(local.fc, "jobs", return_value=[(data["row"], {})]), \
                    patch.object(local.finish_capture, "load_supplemental_review",
                                 return_value=(data["review"], data["meta"])), \
                    patch.object(local.codex_image, "generate") as generate:
                with self.assertRaisesRegex(ValueError, "camera projection"):
                    local.correct(folder, "digest", data["shot"], data["component"],
                                  "approve once", confirmation["confirmation_id"])
                generate.assert_not_called()

    def test_downsampling_cannot_blend_neighbor_colors_into_the_approved_mask(self):
        size = (100, 80)
        source = png_bytes(size, (70, 70, 70))
        allowed = Image.new("L", size)
        allowed.paste(255, (20, 20, 80, 65))
        outputs = []
        for outside in ((255, 255, 255), (0, 0, 0)):
            raw = Image.new("RGB", (200, 160), outside)
            raw.paste((112, 88, 68), mask=geometry.fit_mask(allowed, raw.size))
            encoded = BytesIO()
            raw.save(encoded, format="PNG")
            output, _ = local._composite_local(source, encoded.getvalue(), allowed)
            outputs.append(output)
        self.assertEqual(digest_bytes(outputs[0]), digest_bytes(outputs[1]))

    def test_note_alone_or_wrong_confirmation_cannot_generate(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            data = fixture(folder)
            with patch.object(local.fc, "jobs", return_value=[(data["row"], {})]), \
                    patch.object(local.finish_capture, "load_supplemental_review",
                                 return_value=(data["review"], data["meta"])):
                prepared = local.confirmation(
                    folder, "digest", data["shot"], data["component"])
            self.assertEqual(prepared["imagegen_calls"], 0)
            self.assertTrue(prepared["confirmation_id"].startswith("LC-"))
            self.assertEqual(prepared["status"], "ready_for_bounded_local_edit")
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
        allowed = Image.new("L", (100, 80), 0)
        allowed.paste(255, (20, 20, 80, 80))
        output, meta = local._composite_local(
            source, generated, allowed, [20, 25, 80, 100])
        self.assertEqual(meta["outside_changed_pixels"], 0)
        self.assertGreater(meta["changed_pixels"], 0)
        self.assertEqual(meta["resized_to"], [100, 80])
        with Image.open(BytesIO(output)) as final, Image.open(BytesIO(source)) as original:
            self.assertEqual(final.size, (100, 80))
            changed = 0
            for y in range(80):
                for x in range(100):
                    inside = allowed.getpixel((x, y)) == 255
                    different = final.getpixel((x, y)) != original.getpixel((x, y))
                    if different:
                        self.assertTrue(inside)
                        changed += 1
                    if not inside:
                        self.assertEqual(final.getpixel((x, y)), original.getpixel((x, y)))
            self.assertGreater(changed, 0)

    def test_pixel_composite_rejects_aspect_change_or_noop(self):
        source = png_bytes((100, 80), (10, 20, 30))
        allowed = Image.new("L", (100, 80), 0)
        allowed.paste(255, (20, 20, 80, 80))
        with self.assertRaises(ValueError):
            local._composite_local(
                source, png_bytes((100, 100), (90, 90, 90)), allowed)
        with self.assertRaises(ValueError):
            local._composite_local(source, source, allowed)

    def test_blocked_original_view_never_issues_confirmation_or_calls_imagegen(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            data = fixture(folder)
            data["meta"]["capture"]["selected"]["planner"]["original"][
                "targets"][0]["in_frame"] = .50
            with patch.object(local.fc, "jobs", return_value=[(data["row"], {})]), \
                    patch.object(local.finish_capture, "load_supplemental_review",
                                 return_value=(data["review"], data["meta"])), \
                    patch.object(local.codex_image, "generate") as called:
                prepared_confirmation = local.confirmation(
                    folder, "digest", data["shot"], data["component"])
                self.assertEqual(
                    prepared_confirmation["status"],
                    "blocked_original_view_insufficient")
                self.assertIsNone(prepared_confirmation["confirmation_id"])
                self.assertIn(
                    "target_in_frame", prepared_confirmation["reasons"])
                with self.assertRaisesRegex(
                        ValueError, "original view is not editable"):
                    local.correct(
                        folder, "digest", data["shot"], data["component"],
                        "用户已明确授权一次受控局部修正", "LC-any")
            called.assert_not_called()

    def test_structural_failure_is_preserved_as_evidence_but_never_passes(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            data = fixture(folder)
            prepared_confirmation = prepared(folder, data)

            def generate(attempt, image_row, job, references=None):
                generated = png_bytes((200, 160), (230, 190, 130))
                (attempt/(data["shot"]+"-result.png")).write_bytes(generated)
                receipt = dict(
                    id=data["shot"], job_sha256=image_row["job_sha256"],
                    whitebox_sha256=image_row["whitebox_sha256"],
                    output_sha256=digest_bytes(generated),
                    file=data["shot"]+"-result.png",
                    references=references)
                write(attempt/(data["shot"]+"-receipt.json"), receipt)
                return receipt

            with patch.object(local.fc, "jobs", return_value=[(data["row"], {})]), \
                    patch.object(local.finish_capture, "load_supplemental_review",
                                 return_value=(data["review"], data["meta"])), \
                    patch.object(local.codex_image, "generate", side_effect=generate):
                result = local.correct(
                    folder, "digest", data["shot"], data["component"],
                    "用户已明确授权一次受控局部修正",
                    prepared_confirmation["confirmation_id"])
            self.assertTrue((folder/(data["shot"]+"-local-corrected.png")).is_file())
            self.assertFalse(result["structural_check"]["pass"])
            self.assertIn(
                "new_structural_edge_support",
                result["structural_check"]["reasons"])
            with patch.object(local.fc, "jobs", return_value=[(data["row"], {})]), \
                    patch.object(local.finish_capture, "load_supplemental_review",
                                 return_value=(data["review"], data["meta"])), \
                    patch.object(local.codex_image, "verify"):
                gate = local.evaluate_structural_gate(
                    folder, "digest", data["shot"], result)
            self.assertFalse(gate["pass"])

    def test_offline_replay_is_read_only_and_reports_all_requested_shots(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            folder = root/"run"
            folder.mkdir()
            data = fixture(folder)
            prepared_confirmation = prepared(folder, data)

            def generate(attempt, image_row, job, references=None):
                generated = png_bytes((200, 160), (220, 180, 120))
                with Image.open(BytesIO(generated)) as canvas:
                    edited = canvas.copy()
                ImageDraw.Draw(edited).rectangle(
                    (10, 128, 23, 147), fill=(20, 20, 20))
                stream = BytesIO()
                edited.save(stream, format="PNG")
                generated = stream.getvalue()
                (attempt/(data["shot"]+"-result.png")).write_bytes(generated)
                receipt = dict(
                    id=data["shot"], job_sha256=image_row["job_sha256"],
                    whitebox_sha256=image_row["whitebox_sha256"],
                    output_sha256=digest_bytes(generated),
                    file=data["shot"]+"-result.png",
                    references=references)
                write(attempt/(data["shot"]+"-receipt.json"), receipt)
                return receipt

            with patch.object(local.fc, "jobs", return_value=[(data["row"], {})]), \
                    patch.object(local.finish_capture, "load_supplemental_review",
                                 return_value=(data["review"], data["meta"])), \
                    patch.object(local.codex_image, "generate", side_effect=generate):
                local.correct(
                    folder, "digest", data["shot"], data["component"],
                    "用户已明确授权一次受控局部修正",
                    prepared_confirmation["confirmation_id"])

            with patch.object(local.fc, "jobs",
                              return_value=[(data["row"], {})]), \
                    patch.object(local.finish_capture,
                                 "load_supplemental_review",
                                 return_value=(data["review"], data["meta"])):
                report = offline.run_report(
                    folder, root/"report",
                    [data["shot"], "S-V1-J2"],
                    [(data["shot"], data["component"])], protected=[folder])

            self.assertTrue(report["original_trees_unchanged"])
            self.assertEqual(report["policy"]["imagegen_calls"], 0)
            self.assertEqual(report["policy"]["effect_images_written"], 0)
            self.assertEqual(
                report["shots"][1]["status"],
                "not_applicable_no_local_edit_case")
            case = report["shots"][0]
            probe = case["whitebox_scale_probe"]
            self.assertEqual([row["size"] for row in probe], [[100, 80], [200, 160]])
            self.assertFalse(any(row["unchanged_edit_pass"] for row in probe))
            self.assertTrue(
                case["existing_raw_output"]["structural_check"]["pass"])
            self.assertEqual(
                case["legacy_corrected_final"]["permission"][
                    "changed_outside_allowed_pixels"], 0)
            self.assertTrue((root/"report"/"report.json").is_file())
            self.assertTrue(
                (root/"report"/"cases"/(data["shot"]+"__"+
                                      data["component"])/
                 "original-control.png").is_file())
            manifest = json.loads(
                (folder/(data["shot"]+"-local-correction.json")).read_text(
                    encoding="utf-8"))
            (folder/"local-corrections"/data["shot"]/
             "permission-allowed.png").write_bytes(geometry.encode_mask(
                 Image.new("L", (100, 80), 0)))
            with patch.object(local.fc, "jobs",
                              return_value=[(data["row"], {})]), \
                    patch.object(local.finish_capture,
                                 "load_supplemental_review",
                                 return_value=(data["review"], data["meta"])):
                with self.assertRaisesRegex(
                        ValueError, "permission artifact changed"):
                    local.evaluate_structural_gate(
                        folder, "digest", data["shot"], manifest)

    def test_offline_output_rejects_case_insensitive_path_alias(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)/"protectedCase"
            folder.mkdir()
            alias = Path(str(folder).upper())/"report"
            if not alias.parent.exists():
                self.skipTest("filesystem is case-sensitive")
            with self.assertRaisesRegex(ValueError, "outside protected"):
                offline.run_report(
                    folder, alias, ["S-V1-J1"], [], protected=[folder])
            self.assertFalse((folder/"report").exists())

    def test_offline_output_rejects_symlinked_parent_of_protected_tree(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            folder = root/"protectedCase"
            folder.mkdir()
            alias = root/"alias"
            alias.symlink_to(folder, target_is_directory=True)
            with self.assertRaisesRegex(ValueError, "outside protected"):
                offline.run_report(
                    folder, alias/"report", ["S-V1-J1"], [],
                    protected=[folder])
            self.assertFalse((folder/"report").exists())

    def test_transparent_or_16bit_source_is_rejected_before_generation(self):
        rgba_stream = BytesIO()
        Image.new("RGBA", (100, 80), (20, 40, 60, 128)).save(rgba_stream, format="PNG")
        bad_sources = (("rgba", rgba_stream.getvalue()),
                       ("rgb16", png_bytes_16bit_rgb((100, 80))))
        for name, source in bad_sources:
            with self.subTest(kind=name), tempfile.TemporaryDirectory() as tmp:
                folder = Path(tmp)
                data = fixture(folder, source_bytes=source)
                prepared_confirmation = prepared(folder, data)
                with patch.object(local.fc, "jobs", return_value=[(data["row"], {})]), \
                        patch.object(local.finish_capture, "load_supplemental_review",
                                     return_value=(data["review"], data["meta"])), \
                        patch.object(local.codex_image, "generate") as called:
                    with self.assertRaises(ValueError):
                        local.correct(
                            folder, "digest", data["shot"], data["component"],
                            "用户明确授权本次受控局部修正",
                            prepared_confirmation["confirmation_id"])
                called.assert_not_called()

    def test_not_ready_supplement_cannot_generate(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            data = fixture(folder)
            shot, review = data["shot"], data["review"]
            prepared_confirmation = prepared(folder, data)
            review["status"] = "needs_replan"
            with patch.object(local.fc, "jobs", return_value=[(data["row"], {})]), \
                    patch.object(local.finish_capture, "load_supplemental_review",
                                 return_value=(review, data["meta"])), \
                    patch.object(local.codex_image, "generate") as called:
                with self.assertRaises(ValueError):
                    local.correct(
                        folder, "digest", shot, "D-1",
                        "用户已明确授权一次受控局部修正",
                        prepared_confirmation["confirmation_id"])
            called.assert_not_called()


def digest_bytes(raw):
    import hashlib
    return hashlib.sha256(raw).hexdigest()


if __name__ == "__main__":
    unittest.main()
