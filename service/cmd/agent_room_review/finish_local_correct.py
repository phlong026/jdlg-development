"""Apply one bounded local correction using an approved supplemental whitebox."""
from io import BytesIO
import math
from pathlib import Path

from PIL import Image, ImageChops, ImageStat

from harness import parse, require, write
import codex_image
import finish_capture
import finish_control as fc
import finish_followup as ff
from order_review import read_file
import whitebox as wb


FEATHER_PIXELS = 4


def _instruction(redraw):
    text = redraw["instruction"]
    marker = "当前局部结论为"
    at = text.find(marker)
    if at >= 0:
        text = text[:at].rstrip("。 ")
    return text.rstrip("。") + "。"


def _prompt(contract, item, supplemental_review):
    redraw = item["redraw_option"]
    region = redraw["region"]
    component = next(
        row for row in contract["components"] if row["id"] == item["component_id"])
    discriminators = item["capture_request"].get("discriminator_ids", [])
    preserve = "\n".join(f"- {value}" for value in redraw["preserve"])
    return (
        "请只调用一次 Codex 内置 image_gen 图像生成工具，对第二张当前效果图做一次"
        "受控局部修正。没有授权使用任何第三方服务、API或其他渲染方式。不要创建子任务、"
        "不要用命令行或脚本渲染，不改工作区。生图工具产生文件后仅告知默认输出文件绝对路径；"
        "失败只回复原因，不重试。\n"
        "附件约定：\n"
        "- 第一张是原始冻结白模，也是唯一相机、透视、画幅和几何基准。\n"
        "- 第二张是当前效果图，是本次局部修正的底图；允许改动的区域之外必须保持原样。\n"
        "- 第三张是补充白模，只用于理解目标构件的真实形状、厚度与相邻边界。\n"
        "- 第四张是补充白模上的目标与区分构件精确可见边界，只用于识别目标，不是待复制的效果图。\n"
        f"补充白模复核状态：{supplemental_review['status']}。目标为 {component['id']}"
        f"（{component['kind']}），本镜头相邻区分构件为 "
        + ("、".join(discriminators) if discriminators else "无") + "。\n"
        f"唯一允许修改的归一化区域：[{region[0]}, {region[1]}, {region[2]}, {region[3]}]。"
        "区域外所有像素、光影环境、构图及其他构件保持不变。第三、第四张的机位、透视、"
        "遮挡和画外内容不得复制到第二张，不得用补充白模替换第二张的原始视角。\n"
        "局部修正要求：" + _instruction(redraw) + "\n"
        "必须保留：\n" + preserve + "\n"
        "只补足补充白模已经证明存在、且在第二张目标区域内实际可见的最小构造；"
        "不得为了展示补充白模的完整形状而移动镜头、扩大门洞、改变柜体数量、添加门扇、"
        "玻璃、外窗、天空、树影、画外结构或清单外物件。"
    )


def _png_header(raw, label):
    require(isinstance(raw, bytes) and len(raw) >= 33 and
            raw[:8] == b"\x89PNG\r\n\x1a\n" and raw[8:12] == b"\x00\x00\x00\x0d" and
            raw[12:16] == b"IHDR" and raw[26:29] == b"\x00\x00\x00",
            "invalid " + label + " PNG")
    width = int.from_bytes(raw[16:20], "big")
    height = int.from_bytes(raw[20:24], "big")
    bit_depth, color_type = raw[24], raw[25]
    require(width > 0 and height > 0 and bit_depth == 8 and color_type == 2,
            label + " must be an opaque 8-bit RGB PNG")
    return width, height


def _decode_rgb(raw, label):
    _png_header(raw, label)
    try:
        with Image.open(BytesIO(raw)) as image:
            require(image.mode == "RGB" and "transparency" not in image.info,
                    label + " must be an opaque 8-bit RGB PNG")
            image.load()
            return image.copy()
    except Exception as exc:
        raise ValueError("invalid " + label + " PNG") from exc


def _allowed_box(width, height, region):
    x0, y0, x1, y1 = region
    left = max(0, math.ceil(x0 * width / 100.0 - 0.5))
    right = min(width, math.floor(x1 * width / 100.0 - 0.5) + 1)
    top = max(0, math.ceil(y0 * height / 100.0 - 0.5))
    bottom = min(height, math.floor(y1 * height / 100.0 - 0.5) + 1)
    require(right > left and bottom > top, "redraw region contains no pixels")
    return left, top, right, bottom


def _inward_mask(width, height, box):
    """Feather only toward the inside of an approved region, never across it."""
    left, top, right, bottom = box
    mask = Image.new("L", (width, height), 0)
    pixels = mask.load()
    for y in range(top, bottom):
        fy = 1.0
        if top > 0:
            fy = min(fy, (y - top) / FEATHER_PIXELS)
        if bottom < height:
            fy = min(fy, (bottom - 1 - y) / FEATHER_PIXELS)
        for x in range(left, right):
            fx = 1.0
            if left > 0:
                fx = min(fx, (x - left) / FEATHER_PIXELS)
            if right < width:
                fx = min(fx, (right - 1 - x) / FEATHER_PIXELS)
            pixels[x, y] = round(255 * min(fx, fy))
    return mask


def _diff_count(first, second):
    raw = ImageChops.difference(first, second).tobytes()
    return sum(1 for at in range(0, len(raw), 3) if raw[at] or raw[at + 1] or raw[at + 2])


def _outside_regions(width, height, box):
    left, top, right, bottom = box
    return [
        (0, 0, width, top),
        (0, bottom, width, height),
        (0, top, left, bottom),
        (right, top, width, bottom),
    ]


def _composite_local(source_raw, generated_raw, region):
    """Keep the frozen effect image as the base and admit only approved pixels."""
    source = _decode_rgb(source_raw, "source effect image")
    generated = _decode_rgb(generated_raw, "generated local edit")
    require(generated.width * source.height == generated.height * source.width,
            "generated local edit changed aspect ratio")
    width, height = source.size
    box = _allowed_box(width, height, region)
    resampling = getattr(Image, "Resampling", Image)
    resized = generated.resize((width, height), resampling.LANCZOS)
    mask = _inward_mask(width, height, box)
    final = source.copy()
    final.paste(resized, (0, 0), mask)

    outside_changed = sum(
        _diff_count(source.crop(area), final.crop(area))
        for area in _outside_regions(width, height, box) if area[2] > area[0] and area[3] > area[1])
    require(outside_changed == 0, "local edit escaped the approved region")
    inside_changed = _diff_count(source.crop(box), final.crop(box))
    inside_total = (box[2] - box[0]) * (box[3] - box[1])
    require(inside_changed > 0, "local edit made no pixel change")
    delta = ImageStat.Stat(ImageChops.difference(source.crop(box), final.crop(box)))

    stream = BytesIO()
    final.save(stream, format="PNG")
    output = stream.getvalue()
    decoded = _decode_rgb(output, "composited local edit")
    decoded_outside = sum(
        _diff_count(source.crop(area), decoded.crop(area))
        for area in _outside_regions(width, height, box) if area[2] > area[0] and area[3] > area[1])
    require(decoded_outside == 0, "composited PNG changed pixels outside the approved region")

    return output, dict(
        source_width=width, source_height=height,
        generated_width=generated.width, generated_height=generated.height,
        resized_to=[width, height],
        normalized_region=region, pixel_region=[box[0], box[1], box[2], box[3]],
        pixel_region_semantics="half-open [left, top, right, bottom] in source pixels",
        inward_feather_pixels=FEATHER_PIXELS,
        allowed_pixels=inside_total,
        changed_pixels=inside_changed,
        changed_fraction=round(inside_changed / inside_total, 6),
        mean_abs_channel_delta=round(sum(delta.mean) / 3.0, 4),
        outside_changed_pixels=outside_changed,
    )


def _load_plan(folder, digest, shot, component):
    folder = Path(folder)
    frozen = [(row, job) for row, job in fc.jobs(folder, digest) if row["id"] == shot]
    require(len(frozen) == 1, "shot not in controlled batch")
    row, _ = frozen[0]
    contract_path = folder/"contracts"/(shot+".json")
    contract_raw = read_file(contract_path)
    contract = parse(contract_raw)
    require(wb.sha(contract_raw) == row["contract_sha256"],
            "contract changed")
    batch_path = folder/"batch.json"
    batch_raw = read_file(batch_path)
    batch = parse(batch_raw)
    plan_path = folder/(shot+"-followup-plan.json")
    plan_raw = read_file(plan_path)
    plan = parse(plan_raw)
    require(plan.get("version") == "evidence-followup-v1" and plan.get("shot") == shot and
            plan.get("contract_sha256") == row["contract_sha256"],
            "followup plan uses another shot or contract")
    resolved_sha = plan.get("resolved_audit_sha256")
    require(isinstance(resolved_sha, str) and len(resolved_sha) == 64 and
            all(ch in "0123456789abcdef" for ch in resolved_sha),
            "followup plan is not bound to a resolved audit")
    resolved_path = folder/(shot+"-resolved-audit.json")
    resolved_raw = read_file(resolved_path)
    require(wb.sha(resolved_raw) == resolved_sha,
            "followup plan no longer matches the resolved audit")
    resolution = parse(resolved_raw)
    require(resolution.get("shot") == shot and
            resolution.get("contract_sha256") == row["contract_sha256"] and
            resolution.get("whitebox_sha256") == row["whitebox_sha256"] and
            resolution.get("image") == plan.get("image") and
            resolution.get("image_sha256") == plan.get("image_sha256"),
            "resolved audit, followup plan and frozen shot disagree")
    masks, mask_hashes = {}, {}
    for component_row in contract["components"]:
        component_id = component_row["id"]
        mask = folder/"masks"/(shot+"__"+component_id+".png")
        if mask.is_file() and not mask.is_symlink():
            masks[component_id] = mask.relative_to(folder).as_posix()
            mask_hashes[component_id] = wb.sha(read_file(mask))
    expected_plan = ff.build_plan(
        row, contract, resolution, masks=masks, mask_hashes=mask_hashes,
        resolved_audit_sha256=resolved_sha)
    planned_items = plan.get("items")
    expected_items = expected_plan["items"]
    require(isinstance(planned_items, list) and
            [item.get("component_id") for item in planned_items] ==
            [item["component_id"] for item in expected_items],
            "followup plan no longer matches the resolved audit")
    for item, expected in zip(planned_items, expected_items):
        planned_redraw = item.get("redraw_option")
        planned_request = item.get("capture_request") or {}
        expected_request = expected.get("capture_request") or {}
        require(
            all(item.get(key) == expected.get(key) for key in
                ("component_id", "kind", "finish_id", "finish", "box")) and
            planned_request.get("discriminator_ids") == expected_request.get("discriminator_ids") and
            planned_redraw == expected.get("redraw_option"),
            "followup component, redraw region or frozen mask changed")
    matches = [item for item in plan.get("items", []) if item.get("component_id") == component]
    require(len(matches) == 1, "local correction component not found")
    item = matches[0]
    redraw = item.get("redraw_option")
    require(isinstance(redraw, dict) and isinstance(redraw.get("region"), list) and
            len(redraw["region"]) == 4 and
            all(type(value) in (int, float) and 0 <= value <= 100
                for value in redraw["region"]) and
            redraw["region"][2] > redraw["region"][0] and
            redraw["region"][3] > redraw["region"][1],
            "bounded redraw region required")
    return dict(
        folder=folder, shot=shot, component=component, row=row,
        contract=contract, contract_path=contract_path, contract_raw=contract_raw,
        batch=batch, batch_path=batch_path, batch_raw=batch_raw, batch_sha256=wb.sha(batch_raw),
        plan=plan, plan_path=plan_path, plan_raw=plan_raw, plan_sha256=wb.sha(plan_raw),
        resolved_path=resolved_path, resolved_raw=resolved_raw, resolved_sha256=resolved_sha,
        item=item, redraw=redraw)


def _confirmation_id(shot, component, plan_sha256, resolved_sha256):
    material = "\n".join((
        "local-supplemental-correction-v1", shot, component,
        plan_sha256, resolved_sha256)).encode("ascii")
    return "LC-" + wb.sha(material)[:24]


def confirmation(folder, digest, shot, component):
    """Describe the validated local scope and return its explicit confirmation id."""
    context = _load_plan(folder, digest, shot, component)
    token = _confirmation_id(
        shot, component, context["plan_sha256"], context["resolved_sha256"])
    return dict(
        version="local-supplemental-correction-confirmation-v1",
        shot=shot, component_id=component,
        confirmation_id=token,
        plan_sha256=context["plan_sha256"],
        resolved_audit_sha256=context["resolved_sha256"],
        source_image=context["plan"]["image"],
        region=context["redraw"]["region"],
        imagegen_calls=0)


def correct(folder, digest, shot, component, authorization_note, confirmation_id):
    """Create one new local-corrected image without changing the source result."""
    require(isinstance(authorization_note, str) and 1 <= len(authorization_note.strip()) <= 1000
            and authorization_note.isprintable(), "authorization note required")
    context = _load_plan(folder, digest, shot, component)
    expected_confirmation = _confirmation_id(
        shot, component, context["plan_sha256"], context["resolved_sha256"])
    require(confirmation_id == expected_confirmation,
            "explicit confirmation id does not match this frozen local correction")
    folder = context["folder"]
    row = context["row"]
    contract = context["contract"]
    plan = context["plan"]
    plan_path = context["plan_path"]
    plan_sha256 = context["plan_sha256"]
    resolved_path = context["resolved_path"]
    resolved_sha256 = context["resolved_sha256"]
    item = context["item"]
    redraw = context["redraw"]
    supplemental = finish_capture.load_supplemental_review(
        folder, item, contract, context["batch"], shot)
    require(supplemental is not None, "supplemental whitebox review required")
    review, supplemental_meta = supplemental
    require(review.get("status") == "geometry_evidence_ready" and review.get("sufficient") is True and
            (review.get("original_effect_evidence") or {}).get("status") == "unchanged_unknown",
            "supplemental geometry evidence is not ready")
    require(review.get("next_action") == "await_separate_effect_generation_authorization",
            "supplemental evidence does not request a separate edit decision")

    source_name = plan.get("image")
    require(isinstance(source_name, str) and Path(source_name).name == source_name,
            "invalid source effect image")
    source = folder/source_name
    source_data = read_file(source)
    require(wb.sha(source_data) == plan.get("image_sha256"),
            "source effect image changed")
    _decode_rgb(source_data, "source effect image")
    original_whitebox = folder/(shot+".png")
    whitebox_data = read_file(original_whitebox)
    require(wb.sha(whitebox_data) == row["whitebox_sha256"],
            "source whitebox changed")
    capture = supplemental_meta["capture"]
    supplement_dir = supplemental_meta["directory"]
    whitebox_meta = review["supplemental_whitebox"]
    evidence_meta = capture["evidence"]
    supplement_whitebox = supplement_dir/whitebox_meta["file"]
    supplement_evidence = supplement_dir/evidence_meta["file"]
    supplement_whitebox_data = read_file(supplement_whitebox)
    supplement_evidence_data = read_file(supplement_evidence)
    require(wb.sha(supplement_whitebox_data) == whitebox_meta["sha256"],
            "supplemental whitebox changed")
    require(wb.sha(supplement_evidence_data) == evidence_meta["sha256"],
            "supplemental evidence changed")

    output_name = shot+"-local-corrected.png"
    manifest_path = folder/(shot+"-local-correction.json")
    require(not (folder/output_name).exists() and not (folder/output_name).is_symlink() and
            not manifest_path.exists(), "local correction output already exists")
    correction_root = folder/"local-corrections"
    if not correction_root.exists():
        correction_root.mkdir(mode=0o700)
    require(correction_root.is_dir() and not correction_root.is_symlink(),
            "invalid local correction folder")
    attempt = correction_root/shot
    require(not attempt.exists() and not attempt.is_symlink(),
            "local correction attempt already exists")
    attempt.mkdir(mode=0o700)
    for name, raw in (
            (shot+".png", whitebox_data),
            ("current.png", source_data),
            ("supplemental-whitebox.png", supplement_whitebox_data),
            ("supplemental-evidence.png", supplement_evidence_data)):
        with (attempt/name).open("xb") as stream:
            stream.write(raw)
    refs = [
        dict(file="current.png", sha256=wb.sha(source_data)),
        dict(file="supplemental-whitebox.png", sha256=whitebox_meta["sha256"]),
        dict(file="supplemental-evidence.png", sha256=evidence_meta["sha256"]),
    ]
    prompt = _prompt(contract, item, review)
    job = dict(
        id=shot, prompt=prompt, whitebox=shot+".png",
        whitebox_sha256=row["whitebox_sha256"], contract_sha256=row["contract_sha256"],
        references=refs, component_id=component,
        supplemental_review_sha256=supplemental_meta["review_sha256"],
        supplementary_whitebox_sha256=whitebox_meta["sha256"],
        authorization_note=authorization_note.strip(),
        confirmation_id=confirmation_id)
    write(attempt/(shot+".json"), job)
    job_sha = wb.sha(read_file(attempt/(shot+".json")))
    image_row = dict(
        id=shot, job_sha256=job_sha, whitebox_sha256=row["whitebox_sha256"])
    receipt = codex_image.generate(attempt, image_row, job, references=refs)
    generated_raw = read_file(attempt/(shot+"-result.png"))
    require(wb.sha(generated_raw) == receipt["output_sha256"],
            "generated local edit changed after receipt")
    require(wb.sha(read_file(plan_path)) == plan_sha256,
            "followup plan changed during local correction")
    require(wb.sha(read_file(resolved_path)) == resolved_sha256,
            "resolved audit changed during local correction")
    require(wb.sha(read_file(context["contract_path"])) == row["contract_sha256"],
            "contract changed during local correction")
    require(wb.sha(read_file(context["batch_path"])) == context["batch_sha256"],
            "frozen batch changed during local correction")
    require(wb.sha(read_file(attempt/(shot+".json"))) == job_sha,
            "local correction job changed during generation")
    disk_receipt = parse(read_file(attempt/(shot+"-receipt.json")))
    require(disk_receipt == receipt, "local correction receipt changed during generation")
    require(wb.sha(read_file(source)) == plan["image_sha256"],
            "source effect image changed during local correction")
    require(wb.sha(read_file(original_whitebox)) == row["whitebox_sha256"],
            "source whitebox changed during local correction")
    require(wb.sha(read_file(supplement_whitebox)) == whitebox_meta["sha256"],
            "supplemental whitebox changed during local correction")
    require(wb.sha(read_file(supplement_evidence)) == evidence_meta["sha256"],
            "supplemental evidence changed during local correction")
    require(wb.sha(read_file(supplement_dir/"capture-review.json")) ==
            supplemental_meta["review_sha256"],
            "supplemental review changed during local correction")
    composite, composite_meta = _composite_local(
        source_data, generated_raw, redraw["region"])
    with (folder/output_name).open("xb") as stream:
        stream.write(composite)
    manifest = dict(
        version="local-supplemental-correction-v1",
        shot=shot, component_id=component,
        source_image=source_name, source_sha256=wb.sha(source_data),
        source_whitebox=shot+".png", source_whitebox_sha256=row["whitebox_sha256"],
        supplemental_whitebox_sha256=whitebox_meta["sha256"],
        supplemental_evidence_sha256=evidence_meta["sha256"],
        supplemental_review_sha256=supplemental_meta["review_sha256"],
        followup_plan_sha256=plan_sha256,
        resolved_audit_sha256=resolved_sha256,
        contract_sha256=row["contract_sha256"],
        redraw_option=redraw, authorization_note=authorization_note.strip(),
        confirmation_id=confirmation_id,
        job_sha256=job_sha,
        receipt_sha256=wb.sha(read_file(attempt/(shot+"-receipt.json"))),
        raw_generated_file=(attempt/(shot+"-result.png")).relative_to(folder).as_posix(),
        raw_generated_sha256=wb.sha(generated_raw),
        output_file=output_name, output_sha256=wb.sha(composite),
        composite=composite_meta,
        imagegen_calls=1,
        original_image_modified=False,
        other_shots_modified=False)
    write(manifest_path, manifest)
    return manifest
