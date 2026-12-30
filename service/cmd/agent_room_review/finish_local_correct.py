"""Apply one bounded local correction using an approved supplemental whitebox."""
from copy import deepcopy
from io import BytesIO
from pathlib import Path

from PIL import Image, ImageChops, ImageStat

from harness import parse, require, write
import codex_image
import finish_capture
import finish_control as fc
import finish_local_geometry as geometry
import finish_followup as ff
from order_review import read_file
import whitebox as wb


PERMISSION_FILES = {
    "target_mask": "permission-target.png",
    "boundary_band": "permission-boundary-band.png",
    "allowed_mask": "permission-allowed.png",
    "protected_mask": "permission-protected.png",
}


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
        "- 第三张是原镜头控制图：洋红色是唯一目标掩膜，其他颜色是相邻区分构件，"
        "绿色是目标边界带。控制图只说明权限，不得把颜色或轮廓描边画进装修效果图。\n"
        "- 第四张是补充白模，只用于理解目标构件的真实形状、厚度与相邻边界。\n"
        f"补充白模复核状态：{supplemental_review['status']}。目标为 {component['id']}"
        f"（{component['kind']}），本镜头相邻区分构件为 "
        + ("、".join(discriminators) if discriminators else "无") + "。\n"
        f"归一化区域 [{region[0]}, {region[1]}, {region[2]}, {region[3]}] 只是粗略上下文，"
        "不是修改权限。真正可改的只有目标掩膜和与其相接的绿色窄边界带；"
        "控制图中的其他颜色、保护掩膜以及权限外所有像素都必须保持原样。\n"
        "第三张与第一张同机位，只校准原镜头权限。第三、第四张的机位、透视、遮挡和画外内容"
        "不得复制到第二张，不得用补充白模替换第二张的原始视角。\n"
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


def _composite_local(source_raw, generated_raw, allowed_mask, region=None):
    """Keep the frozen effect image as the base and admit only approved pixels."""
    source = _decode_rgb(source_raw, "source effect image")
    generated = _decode_rgb(generated_raw, "generated local edit")
    require(generated.width * source.height == generated.height * source.width,
            "generated local edit changed aspect ratio")
    width, height = source.size
    mask = geometry.fit_mask(allowed_mask, (width, height))
    final = geometry.approved_composite(source, generated, allowed_mask)

    changed = geometry.changed_mask(source, final)
    outside = ImageChops.multiply(changed, ImageChops.invert(mask))
    inside = ImageChops.multiply(changed, mask)
    outside_changed = geometry.mask_pixels(outside)
    require(outside_changed == 0, "local edit escaped the approved region")
    inside_changed = geometry.mask_pixels(inside)
    inside_total = geometry.mask_pixels(mask)
    require(inside_changed > 0, "local edit made no pixel change")
    delta = ImageStat.Stat(
        ImageChops.difference(source, final), mask)

    stream = BytesIO()
    final.save(stream, format="PNG")
    output = stream.getvalue()
    decoded = _decode_rgb(output, "composited local edit")
    decoded_outside = geometry.mask_pixels(ImageChops.multiply(
        geometry.changed_mask(source, decoded), ImageChops.invert(mask)))
    require(decoded_outside == 0, "composited PNG changed pixels outside the approved region")

    return output, dict(
        source_width=width, source_height=height,
        generated_width=generated.width, generated_height=generated.height,
        resized_to=[width, height],
        permission_mask_size=list(mask.size),
        normalized_region_context=list(region) if region is not None else None,
        pixel_region_context=list(mask.getbbox()) if mask.getbbox() else None,
        pixel_region_type="allowed-mask-bounding-box-context",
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
    row, job = frozen[0]
    require("material_passes" not in job, "material batches only allow masked texture enhancement")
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


def _mask_member(folder, shot, component_id):
    require(isinstance(component_id, str) and component_id.isascii() and
            all(ch.isalnum() or ch in "_-" for ch in component_id),
            "unsafe component identifier")
    folder = Path(folder)
    relative = "masks/" + shot + "__" + component_id + ".png"
    path = folder/relative
    require(path.is_file() and not path.is_symlink(), "frozen component mask required")
    raw = read_file(path)
    return relative, raw, geometry.decode_mask(
        raw, "component mask " + component_id)


def _view_masks(folder, shot, row, size):
    """Collect all projected surfaces, including walls omitted from the audit."""
    directory = Path(folder)/"masks"
    require(directory.is_dir() and not directory.is_symlink(), "invalid mask directory")
    prefix = shot + "__"
    masks, hashes = {}, {}
    for path in sorted(directory.iterdir()):
        if not path.name.startswith(prefix) or path.suffix != ".png":
            continue
        identifier = path.stem[len(prefix):]
        _, raw, mask = _mask_member(folder, shot, identifier)
        require(mask.size == size and mask.getbbox(),
                "invalid original camera component mask")
        masks[identifier] = mask
        hashes[identifier] = wb.sha(raw)
    if "mask_sha256" in row:
        require(row["mask_sha256"] == hashes,
                "frozen view mask inventory changed")
    return masks, hashes


def _geometry_context(context):
    folder = context["folder"]
    shot = context["shot"]
    component = context["component"]
    item = context["item"]
    redraw = context["redraw"]
    row = context["row"]
    contract = context["contract"]
    supplemental = finish_capture.load_supplemental_review(
        folder, item, contract, context["batch"], shot)
    require(supplemental is not None, "supplemental whitebox review required")
    review, supplemental_meta = supplemental
    require(review.get("status") == "geometry_evidence_ready" and
            review.get("sufficient") is True and
            (review.get("original_effect_evidence") or {}).get("status") ==
            "unchanged_unknown",
            "supplemental geometry evidence is not ready")
    require(review.get("next_action") ==
            "await_separate_effect_generation_authorization",
            "supplemental evidence does not request a separate edit decision")

    whitebox_raw = read_file(folder/(shot+".png"))
    require(wb.sha(whitebox_raw) == row["whitebox_sha256"],
            "source whitebox changed")
    whitebox = _decode_rgb(whitebox_raw, "source whitebox")
    masks, hashes = _view_masks(folder, shot, row, whitebox.size)
    require(component in masks, "frozen target mask required")
    target_mask = masks.pop(component)
    target_relative = "masks/" + shot + "__" + component + ".png"
    planned_mask = redraw.get("mask")
    planned_mask_sha = redraw.get("mask_sha256")
    if isinstance(planned_mask, str):
        require(planned_mask == target_relative and
                planned_mask_sha == hashes[component],
                "followup target mask no longer matches frozen geometry")

    discriminator_ids = list(
        item["capture_request"].get("discriminator_ids", []))
    discriminator_masks = {key: masks.pop(key) for key in discriminator_ids if key in masks}
    target = next(c for c in contract["components"] if c["id"] == component)
    feasibility = geometry.edit_feasibility(
        shot, component, supplemental_meta["capture"], target_mask,
        discriminator_masks, expected_discriminator_ids=discriminator_ids,
        surface=target.get("surface"))
    # Older batches did not freeze the full surface inventory. A missing
    # neighboring mask cannot establish that any boundary pixel is free.
    permission = geometry.build_edit_permissions(
        target_mask, discriminator_masks, redraw["region"], other_masks=masks.values(),
        band_radius=geometry.BOUNDARY_BAND_RADIUS if "mask_sha256" in row else 0)
    permission_meta, permission_blobs = geometry.permission_artifacts(permission)
    control_raw, control_meta = geometry.render_control_map(
        whitebox, component, target_mask, discriminator_masks,
        permission["boundary_band"])
    binding = {
        "view_masks_sha256": geometry.digest_json(hashes),
        "original_view_editability_sha256": geometry.digest_json(feasibility),
        "permission_sha256": geometry.digest_json(permission_meta),
        "control_map_sha256": geometry.digest_json(control_meta),
    }
    binding_sha256 = geometry.digest_json(binding)
    return dict(
        supplemental=(review, supplemental_meta),
        whitebox=whitebox, whitebox_raw=whitebox_raw,
        target_mask=target_mask, discriminator_masks=discriminator_masks,
        feasibility=feasibility, permission=permission,
        permission_meta=permission_meta, permission_blobs=permission_blobs,
        control_raw=control_raw, control_meta=control_meta,
        binding=binding, binding_sha256=binding_sha256)


def _confirmation_id(shot, component, plan_sha256, resolved_sha256,
                     geometry_binding_sha256):
    material = "\n".join((
        "local-supplemental-correction-v2", shot, component,
        plan_sha256, resolved_sha256, geometry_binding_sha256)).encode("ascii")
    return "LC-" + wb.sha(material)[:24]


def confirmation(folder, digest, shot, component):
    """Describe the validated local scope and return its explicit confirmation id."""
    context = _load_plan(folder, digest, shot, component)
    geometry_context = _geometry_context(context)
    feasibility = geometry_context["feasibility"]
    if not feasibility["feasible"]:
        return dict(
            version="local-supplemental-correction-confirmation-v2",
            shot=shot, component_id=component, status=feasibility["status"],
            confirmation_id=None, imagegen_calls=0,
            reasons=feasibility["reasons"],
            original_view_editability=feasibility,
            permission=geometry_context["permission_meta"],
            original_camera_control_map=geometry_context["control_meta"])
    token = _confirmation_id(
        shot, component, context["plan_sha256"], context["resolved_sha256"],
        geometry_context["binding_sha256"])
    return dict(
        version="local-supplemental-correction-confirmation-v2",
        shot=shot, component_id=component,
        status="ready_for_bounded_local_edit",
        confirmation_id=token,
        plan_sha256=context["plan_sha256"],
        resolved_audit_sha256=context["resolved_sha256"],
        source_image=context["plan"]["image"],
        region=context["redraw"]["region"],
        original_view_editability=feasibility,
        permission=geometry_context["permission_meta"],
        original_camera_control_map=geometry_context["control_meta"],
        geometry_binding=geometry_context["binding"],
        geometry_binding_sha256=geometry_context["binding_sha256"],
        imagegen_calls=0)


def correct(folder, digest, shot, component, authorization_note, confirmation_id):
    """Create one new local-corrected image without changing the source result."""
    require(isinstance(authorization_note, str) and 1 <= len(authorization_note.strip()) <= 1000
            and authorization_note.isprintable(), "authorization note required")
    context = _load_plan(folder, digest, shot, component)
    geometry_context = _geometry_context(context)
    require(geometry_context["feasibility"]["feasible"],
            "original view is not editable: " +
            ", ".join(geometry_context["feasibility"]["reasons"]))
    expected_confirmation = _confirmation_id(
        shot, component, context["plan_sha256"], context["resolved_sha256"],
        geometry_context["binding_sha256"])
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
    review, supplemental_meta = geometry_context["supplemental"]

    source_name = plan.get("image")
    require(isinstance(source_name, str) and Path(source_name).name == source_name,
            "invalid source effect image")
    source = folder/source_name
    source_data = read_file(source)
    require(wb.sha(source_data) == plan.get("image_sha256"),
            "source effect image changed")
    source_image = _decode_rgb(source_data, "source effect image")
    projection = geometry_context["target_mask"]
    require(source_image.width * projection.height == source_image.height * projection.width
            and source_image.width >= projection.width,
            "source effect image must cover the camera projection at its original aspect")
    original_whitebox = folder/(shot+".png")
    whitebox_data = geometry_context["whitebox_raw"]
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
    permission_meta = deepcopy(geometry_context["permission_meta"])
    permission_files = {}
    for artifact_name, file_name in PERMISSION_FILES.items():
        relative = ("local-corrections/" + shot + "/" + file_name)
        permission_files[artifact_name] = relative
        raw = geometry_context["permission_blobs"][artifact_name]
        with (attempt/file_name).open("xb") as stream:
            stream.write(raw)
    permission_meta["artifact_files"] = permission_files
    for name, raw in (
            (shot+".png", whitebox_data),
            ("current.png", source_data),
            ("original-control.png", geometry_context["control_raw"]),
            ("supplemental-whitebox.png", supplement_whitebox_data),
            ("supplemental-evidence.png", supplement_evidence_data)):
        with (attempt/name).open("xb") as stream:
            stream.write(raw)
    refs = [
        dict(file="current.png", sha256=wb.sha(source_data)),
        dict(file="original-control.png",
             sha256=wb.sha(geometry_context["control_raw"])),
        dict(file="supplemental-whitebox.png", sha256=whitebox_meta["sha256"]),
    ]
    prompt = _prompt(contract, item, review)
    job = dict(
        id=shot, prompt=prompt, whitebox=shot+".png",
        whitebox_sha256=row["whitebox_sha256"], contract_sha256=row["contract_sha256"],
        references=refs, component_id=component,
        supplemental_review_sha256=supplemental_meta["review_sha256"],
        supplementary_whitebox_sha256=whitebox_meta["sha256"],
        authorization_note=authorization_note.strip(),
        confirmation_id=confirmation_id,
        geometry_binding=geometry_context["binding"],
        geometry_binding_sha256=geometry_context["binding_sha256"],
        original_view_editability_sha256=geometry_context["binding"][
            "original_view_editability_sha256"],
        permission_sha256=geometry_context["binding"]["permission_sha256"],
        original_control_map_sha256=geometry_context["binding"][
            "control_map_sha256"])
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
    _, hashes = _view_masks(folder, shot, row, projection.size)
    require(geometry.digest_json(hashes) == geometry_context["binding"]["view_masks_sha256"],
            "view masks changed during local correction")
    require(wb.sha(read_file(supplement_whitebox)) == whitebox_meta["sha256"],
            "supplemental whitebox changed during local correction")
    require(wb.sha(read_file(supplement_evidence)) == evidence_meta["sha256"],
            "supplemental evidence changed during local correction")
    require(wb.sha(read_file(supplement_dir/"capture-review.json")) ==
            supplemental_meta["review_sha256"],
            "supplemental review changed during local correction")
    require(wb.sha(read_file(attempt/"original-control.png")) ==
            geometry_context["control_meta"]["output_sha256"],
            "original camera control map changed during local correction")
    for artifact_name, relative in permission_files.items():
        require(wb.sha(read_file(folder/relative)) ==
                permission_meta["artifacts"][artifact_name]["sha256"],
                "permission mask changed during local correction")
    composite, composite_meta = _composite_local(
        source_data, generated_raw,
        geometry_context["permission"]["allowed_mask"], redraw["region"])
    final_image = _decode_rgb(composite, "composited local edit")
    generated_image = _decode_rgb(generated_raw, "generated local edit")
    structural_check = geometry.structural_check(
        source_image, generated_image, final_image,
        geometry_context["permission"]["allowed_mask"],
        geometry_context["target_mask"],
        geometry_context["permission"]["boundary_band"])
    with (folder/output_name).open("xb") as stream:
        stream.write(composite)
    manifest = dict(
        version="local-supplemental-correction-v2",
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
        original_view_editability=geometry_context["feasibility"],
        permission=permission_meta,
        original_camera_control_map=geometry_context["control_meta"],
        original_control_map_file=(
            attempt/"original-control.png").relative_to(folder).as_posix(),
        original_control_map_sha256=wb.sha(geometry_context["control_raw"]),
        geometry_binding=geometry_context["binding"],
        geometry_binding_sha256=geometry_context["binding_sha256"],
        structural_check=structural_check,
        composite=composite_meta,
        imagegen_calls=1,
        original_image_modified=False,
        other_shots_modified=False)
    write(manifest_path, manifest)
    return manifest


def _permission_artifact(folder, shot, manifest, name):
    expected = "local-corrections/" + shot + "/" + PERMISSION_FILES[name]
    permission = manifest.get("permission")
    require(isinstance(permission, dict),
            "local correction permission summary missing")
    files = permission.get("artifact_files") or {}
    require(files.get(name) == expected,
            "local correction permission artifact path mismatch")
    row = (permission.get("artifacts") or {}).get(name)
    require(isinstance(row, dict), "local correction permission artifact missing")
    path = folder/expected
    require(path.is_file() and not path.is_symlink(),
            "local correction permission artifact missing")
    raw = read_file(path)
    require(wb.sha(raw) == row.get("sha256"),
            "local correction permission artifact changed")
    mask = geometry.decode_mask(raw, "local correction permission mask")
    require(list(mask.size) == permission.get("mask_size"),
            "local correction permission mask size mismatch")
    require(geometry.mask_pixels(mask) == row.get("pixels") and
            (list(mask.getbbox()) if mask.getbbox() else None) == row.get("bbox"),
            "local correction permission mask summary mismatch")
    return mask


def _verify_generation_evidence(folder, shot, context, geometry_context,
                                manifest, raw_data):
    folder = Path(folder)
    row = context["row"]
    review, supplemental_meta = geometry_context["supplemental"]
    supplemental_whitebox = review["supplemental_whitebox"]
    supplemental_evidence = supplemental_meta["capture"]["evidence"]
    expected_summaries = {
        "followup_plan_sha256": context["plan_sha256"],
        "resolved_audit_sha256": context["resolved_sha256"],
        "contract_sha256": row["contract_sha256"],
        "source_whitebox_sha256": row["whitebox_sha256"],
        "supplemental_whitebox_sha256": supplemental_whitebox["sha256"],
        "supplemental_evidence_sha256": supplemental_evidence["sha256"],
        "supplemental_review_sha256": supplemental_meta["review_sha256"],
        "raw_generated_sha256": wb.sha(raw_data),
    }
    for name, expected in expected_summaries.items():
        require(manifest.get(name) == expected,
                "local correction " + name + " mismatch")
    require(manifest.get("source_image") == context["plan"].get("image") and
            manifest.get("source_sha256") == context["plan"].get("image_sha256") and
            manifest.get("source_whitebox") == shot+".png" and
            manifest.get("redraw_option") == context["redraw"],
            "local correction frozen plan binding mismatch")

    attempt = folder/"local-corrections"/shot
    job_path = attempt/(shot+".json")
    receipt_path = attempt/(shot+"-receipt.json")
    for path, label in ((job_path, "job"), (receipt_path, "receipt")):
        require(path.is_file() and not path.is_symlink(),
                "local correction " + label + " missing")
    job_raw = read_file(job_path)
    receipt_raw = read_file(receipt_path)
    job_sha = wb.sha(job_raw)
    require(job_sha == manifest.get("job_sha256"),
            "local correction job digest mismatch")
    require(wb.sha(receipt_raw) == manifest.get("receipt_sha256"),
            "local correction receipt digest mismatch")
    job, receipt = parse(job_raw), parse(receipt_raw)

    expected_refs = [
        dict(file="current.png", sha256=context["plan"]["image_sha256"]),
        dict(file="original-control.png",
             sha256=geometry_context["control_meta"]["output_sha256"]),
        dict(file="supplemental-whitebox.png",
             sha256=supplemental_whitebox["sha256"]),
    ]
    require(job.get("id") == shot and
            job.get("whitebox") == shot+".png" and
            job.get("whitebox_sha256") == row["whitebox_sha256"] and
            job.get("contract_sha256") == row["contract_sha256"] and
            job.get("component_id") == context["component"] and
            job.get("confirmation_id") == manifest.get("confirmation_id") and
            job.get("geometry_binding") == geometry_context["binding"] and
            job.get("geometry_binding_sha256") ==
            geometry_context["binding_sha256"] and
            job.get("original_view_editability_sha256") ==
            geometry_context["binding"]["original_view_editability_sha256"] and
            job.get("permission_sha256") ==
            geometry_context["binding"]["permission_sha256"] and
            job.get("original_control_map_sha256") ==
            geometry_context["binding"]["control_map_sha256"] and
            job.get("supplemental_review_sha256") ==
            supplemental_meta["review_sha256"] and
            job.get("supplementary_whitebox_sha256") ==
            supplemental_whitebox["sha256"] and
            job.get("authorization_note") == manifest.get("authorization_note") and
            job.get("references") == expected_refs and
            job.get("prompt") == _prompt(
                context["contract"], context["item"], review),
            "local correction job no longer matches frozen inputs")
    require(receipt.get("id") == shot and
            receipt.get("job_sha256") == job_sha and
            receipt.get("whitebox_sha256") == row["whitebox_sha256"] and
            receipt.get("output_sha256") == wb.sha(raw_data) and
            receipt.get("file") == shot+"-result.png" and
            receipt.get("references") == expected_refs,
            "local correction receipt does not bind the raw output")
    image_row = dict(
        id=shot, job_sha256=job_sha,
        whitebox_sha256=row["whitebox_sha256"])
    codex_image.verify(attempt, image_row, receipt)
    return job_sha


def evaluate_structural_gate(folder, digest, shot, manifest):
    """Recompute the deterministic gate from the new, frozen local-edit evidence."""
    require(isinstance(manifest, dict) and manifest.get("shot") == shot,
            "local correction manifest mismatch")
    version = manifest.get("version")
    if version == "local-supplemental-correction-v1":
        return dict(
            version="local-structural-gate-v2",
            **{"pass": False},
            status="legacy_manifest_without_deterministic_structural_check",
            reasons=["legacy_manifest_without_deterministic_structural_check"])
    require(version == "local-supplemental-correction-v2",
            "unsupported local correction manifest version")
    if (manifest.get("permission") or {}).get("version") == "local-edit-permission-v1":
        return dict(
            version="local-structural-gate-v2",
            **{"pass": False},
            status="legacy_permission_requires_projection_replay",
            reasons=["legacy_permission_requires_projection_replay"])

    folder = Path(folder)
    component = manifest.get("component_id")
    require(isinstance(component, str) and component,
            "local correction target missing")
    context = _load_plan(folder, digest, shot, component)
    geometry_context = _geometry_context(context)
    require(geometry_context["feasibility"]["feasible"],
            "original view is not editable")
    require(manifest.get("original_view_editability") ==
            geometry_context["feasibility"],
            "local correction editability precheck changed")
    require(manifest.get("geometry_binding") == geometry_context["binding"] and
            manifest.get("geometry_binding_sha256") ==
            geometry_context["binding_sha256"],
            "local correction geometry binding changed")
    raw_permission = manifest.get("permission")
    require(isinstance(raw_permission, dict),
            "local correction permission summary missing")
    stored_permission = deepcopy(raw_permission)
    stored_permission.pop("artifact_files", None)
    require(stored_permission == geometry_context["permission_meta"],
            "local correction permission changed")
    require(manifest.get("original_camera_control_map") ==
            geometry_context["control_meta"] and
            manifest.get("original_control_map_sha256") ==
            geometry_context["control_meta"]["output_sha256"],
            "local camera control map changed")
    expected_confirmation = _confirmation_id(
        shot, component, context["plan_sha256"], context["resolved_sha256"],
        geometry_context["binding_sha256"])
    require(manifest.get("confirmation_id") == expected_confirmation,
            "local correction confirmation binding mismatch")

    masks = {
        name: _permission_artifact(folder, shot, manifest, name)
        for name in PERMISSION_FILES
    }
    target_path = folder/("masks/" + shot + "__" + component + ".png")
    require(target_path.is_file() and not target_path.is_symlink(),
            "frozen target mask missing")
    frozen_target = geometry.decode_mask(
        read_file(target_path), "frozen target mask")
    require(ImageChops.difference(
        masks["target_mask"], frozen_target).getbbox() is None,
            "frozen target mask and permission mask disagree")
    require(ImageChops.difference(
        masks["allowed_mask"],
        ImageChops.lighter(masks["target_mask"], masks["boundary_band"])
    ).getbbox() is None, "allowed mask is not target plus boundary band")
    require(ImageChops.multiply(
        masks["target_mask"], masks["boundary_band"]).getbbox() is None,
        "boundary band must be outside the target mask")

    control_expected = "local-corrections/" + shot + "/original-control.png"
    require(manifest.get("original_control_map_file") == control_expected,
            "local camera control map path mismatch")
    control_path = folder/control_expected
    require(control_path.is_file() and not control_path.is_symlink(),
            "local camera control map missing")
    require(wb.sha(read_file(control_path)) ==
            geometry_context["control_meta"]["output_sha256"],
            "local camera control map changed")

    source_name = manifest.get("source_image")
    require(isinstance(source_name, str) and Path(source_name).name == source_name,
            "invalid local correction source")
    source_data = read_file(folder/source_name)
    require(wb.sha(source_data) == manifest.get("source_sha256") and
            wb.sha(source_data) == context["plan"].get("image_sha256"),
            "local correction source changed")
    raw_name = manifest.get("raw_generated_file")
    require(raw_name == "local-corrections/" + shot + "/" + shot + "-result.png",
            "local correction raw output path mismatch")
    raw_data = read_file(folder/raw_name)
    require(wb.sha(raw_data) == manifest.get("raw_generated_sha256"),
            "local correction raw output changed")
    output_name = manifest.get("output_file")
    require(output_name == shot+"-local-corrected.png",
            "local correction output name mismatch")
    output_data = read_file(folder/output_name)
    require(wb.sha(output_data) == manifest.get("output_sha256"),
            "local correction output changed")
    _verify_generation_evidence(
        folder, shot, context, geometry_context, manifest, raw_data)
    source = _decode_rgb(source_data, "source effect image")
    generated = _decode_rgb(raw_data, "generated local edit")
    final = _decode_rgb(output_data, "composited local edit")
    expected_raw, _ = _composite_local(
        source_data, raw_data, masks["allowed_mask"],
        context["redraw"].get("region"))
    expected_final = _decode_rgb(
        expected_raw, "recomputed permission composite")
    require(ImageChops.difference(final, expected_final).getbbox() is None,
            "local correction final image is not the permission-limited composite")
    computed = geometry.structural_check(
        source, generated, final, masks["allowed_mask"],
        masks["target_mask"], masks["boundary_band"])
    require(computed == manifest.get("structural_check"),
            "local correction structural check does not match recomputation")
    return computed
