"""Read-only offline replay for original-view edit gates and old local outputs."""
import argparse
from io import BytesIO
import json
import os
from pathlib import Path

from PIL import Image, ImageChops, ImageStat

from harness import parse, require, write
import finish_local_correct as local
import finish_local_geometry as geometry
from order_review import read_file
import whitebox as wb


def _safe_identifier(value, label):
    require(isinstance(value, str) and value.isascii() and
            all(ch.isalnum() or ch in "_-" for ch in value),
            "unsafe " + label)
    return value


def _inside(path, root):
    path, root = Path(path), Path(root).resolve()
    current = path.absolute()
    while not current.exists():
        require(current.parent != current, "cannot resolve output path")
        current = current.parent
    current = current.resolve(strict=True)
    while True:
        try:
            if os.path.samefile(current, root):
                return True
        except FileNotFoundError:
            pass
        if current.parent == current:
            return False
        current = current.parent


def _tree_snapshot(root):
    root = Path(root)
    require(root.is_dir() and not root.is_symlink(), "protected tree missing")
    rows = {}
    for path in sorted(root.rglob("*")):
        relative = path.relative_to(root).as_posix()
        if path.is_symlink():
            rows[relative] = dict(type="symlink", target=str(path.readlink()))
        elif path.is_file():
            rows[relative] = dict(type="file", sha256=wb.sha(read_file(path)))
    return rows


def _legacy_final_permission(source_data, final_data, allowed_mask):
    source = local._decode_rgb(source_data, "legacy source effect")
    final = local._decode_rgb(final_data, "legacy local corrected image")
    require(source.size == final.size, "legacy local image size mismatch")
    allowed = geometry.fit_mask(allowed_mask, source.size)
    changed = geometry.changed_mask(source, final)
    inside = ImageChops.multiply(changed, allowed)
    outside = ImageChops.multiply(changed, ImageChops.invert(allowed))
    return dict(
        allowed_pixels=geometry.mask_pixels(allowed),
        changed_inside_allowed_pixels=geometry.mask_pixels(inside),
        changed_outside_allowed_pixels=geometry.mask_pixels(outside),
        outside_allowed_pixels_total=geometry.mask_pixels(ImageChops.invert(allowed)),
        permission_pass=geometry.mask_pixels(outside) == 0)


def _diagnostic_composite(source_data, generated_data, allowed_mask):
    """Crop an old raw output in memory without requiring it to contain a change."""
    source = local._decode_rgb(source_data, "source effect image")
    generated = local._decode_rgb(generated_data, "old raw ImageGen output")
    require(generated.width * source.height ==
            generated.height * source.width,
            "old raw ImageGen output changed aspect ratio")
    allowed = geometry.fit_mask(allowed_mask, source.size)
    final = geometry.approved_composite(source, generated, allowed_mask)
    changed = geometry.changed_mask(source, final)
    inside = ImageChops.multiply(changed, allowed)
    outside = ImageChops.multiply(changed, ImageChops.invert(allowed))
    delta = ImageStat.Stat(ImageChops.difference(source, final), allowed)
    stream = BytesIO()
    final.save(stream, format="PNG")
    raw = stream.getvalue()
    return raw, dict(
        in_memory_only=True,
        output_sha256=wb.sha(raw),
        allowed_pixels=geometry.mask_pixels(allowed),
        changed_inside_allowed_pixels=geometry.mask_pixels(inside),
        changed_outside_allowed_pixels=geometry.mask_pixels(outside),
        mean_abs_channel_delta=round(sum(delta.mean) / 3.0, 4))


def _case_report(folder, digest, shot, component, case_out):
    context = local._load_plan(folder, digest, shot, component)
    prepared = local._geometry_context(context)
    feasibility = prepared["feasibility"]
    artifacts = {}
    for name, file_name in local.PERMISSION_FILES.items():
        raw = prepared["permission_blobs"][name]
        path = case_out/file_name
        with path.open("xb") as stream:
            stream.write(raw)
        artifacts["permission_" + name] = dict(
            file=("cases/" + case_out.name + "/" + file_name),
            sha256=wb.sha(raw),
            pixels=prepared["permission_meta"]["artifacts"][name]["pixels"])
    control_path = case_out/"original-control.png"
    with control_path.open("xb") as stream:
        stream.write(prepared["control_raw"])
    artifacts["original_control_map"] = dict(
        file=("cases/" + case_out.name + "/original-control.png"),
        sha256=wb.sha(prepared["control_raw"]))

    plan_image = context["plan"]["image"]
    source_name = plan_image
    source_data = read_file(folder/source_name)
    require(wb.sha(source_data) == context["plan"].get("image_sha256"),
            "followup plan source image changed")
    source_origin = "followup_plan"
    source_matches_plan = True
    allowed = prepared["permission"]["allowed_mask"]
    existing_raw = None
    legacy_final = None
    raw_path = folder/"local-corrections"/shot/(shot+"-result.png")
    manifest_path = folder/(shot+"-local-correction.json")
    old_manifest = None
    if manifest_path.is_file() and not manifest_path.is_symlink():
        old_manifest = parse(read_file(manifest_path))
        require(old_manifest.get("version") in (
            "local-supplemental-correction-v1",
            "local-supplemental-correction-v2") and
                old_manifest.get("shot") == shot and
                old_manifest.get("component_id") == component,
                "old local correction manifest mismatch")
        old_source = old_manifest.get("source_image")
        require(isinstance(old_source, str) and Path(old_source).name == old_source,
                "old local correction source name invalid")
        candidate = read_file(folder/old_source)
        require(wb.sha(candidate) == old_manifest.get("source_sha256"),
                "old local correction source changed after its manifest")
        source_name, source_data = old_source, candidate
        source_origin = "historical_local_correction_manifest"
        source_matches_plan = (
            old_source == plan_image and
            old_manifest.get("source_sha256") ==
            context["plan"].get("image_sha256"))
    if raw_path.is_file() and not raw_path.is_symlink():
        raw_data = read_file(raw_path)
        if old_manifest is not None:
            require(
                old_manifest.get("raw_generated_file") ==
                raw_path.relative_to(folder).as_posix() and
                wb.sha(raw_data) == old_manifest.get("raw_generated_sha256"),
                    "old raw ImageGen output changed after its manifest")
        diagnostic, composite_meta = _diagnostic_composite(
            source_data, raw_data, allowed)
        source = local._decode_rgb(source_data, "source effect image")
        generated = local._decode_rgb(raw_data, "old raw ImageGen output")
        final = local._decode_rgb(diagnostic, "in-memory diagnostic composite")
        structural = geometry.structural_check(
            source, generated, final, allowed, prepared["target_mask"],
            prepared["permission"]["boundary_band"])
        existing_raw = dict(
            file=raw_path.relative_to(folder).as_posix(),
            sha256=wb.sha(raw_data),
            structural_check=structural,
            diagnostic_composite=composite_meta)

    old_final_path = folder/(shot+"-local-corrected.png")
    if old_final_path.is_file() and not old_final_path.is_symlink():
        old_final_data = read_file(old_final_path)
        if old_manifest is not None:
            require(
                old_manifest.get("output_file") == old_final_path.name and
                wb.sha(old_final_data) == old_manifest.get("output_sha256"),
                "old corrected image changed after its manifest")
        legacy_final = dict(
            file=old_final_path.relative_to(folder).as_posix(),
            sha256=wb.sha(old_final_data),
            permission=_legacy_final_permission(
                source_data, old_final_data, allowed))

    return dict(
        shot=shot, component_id=component,
        source_image=source_name,
        source_sha256=wb.sha(source_data),
        source_origin=source_origin,
        plan_image=plan_image,
        plan_image_sha256=context["plan"].get("image_sha256"),
        plan_history_source_matches=source_matches_plan,
        status=feasibility["status"],
        feasible=feasibility["feasible"],
        next_action=feasibility["next_action"],
        reasons=feasibility["reasons"],
        original_view_editability=feasibility,
        whitebox_scale_probe=geometry.whitebox_scale_probe(
            prepared["whitebox"], prepared["target_mask"],
            local._png_header(source_data, "source effect image")),
        permission=prepared["permission_meta"],
        original_camera_control_map=prepared["control_meta"],
        geometry_binding=prepared["binding"],
        geometry_binding_sha256=prepared["binding_sha256"],
        artifacts=artifacts,
        existing_raw_output=existing_raw,
        legacy_corrected_final=legacy_final,
        imagegen_calls=0,
        vision_model_calls=0,
        effect_images_written=0)


def run_report(folder, output, shots, cases, protected=None):
    """Analyze frozen cases without generating or changing any source artifact."""
    folder = Path(folder)
    output = Path(output)
    require(folder.is_dir() and not folder.is_symlink(), "controlled batch missing")
    require(not output.exists() and not output.is_symlink(), "new output directory required")
    require(len(shots) == len(set(shots)), "duplicate shot")
    require(len({shot for shot, _ in cases}) == len(cases), "duplicate case shot")
    require({shot for shot, _ in cases} <= set(shots), "case shot not in report")
    for shot in shots:
        _safe_identifier(shot, "shot")
    for _, component in cases:
        _safe_identifier(component, "component")
    roots = [folder] + [Path(value) for value in (protected or [])]
    roots = list(dict.fromkeys(Path(root).resolve() for root in roots))
    require(not any(_inside(output, root) for root in roots),
            "output must be outside protected source trees")
    before = {str(root): _tree_snapshot(root) for root in roots}
    digest = wb.sha(read_file(folder/"batch.json"))
    output.mkdir(mode=0o700)
    case_dir = output/"cases"
    case_dir.mkdir(mode=0o700)
    by_shot = {}
    for shot, component in cases:
        target = case_dir/(shot+"__"+component)
        target.mkdir(mode=0o700)
        by_shot[shot] = _case_report(
            folder, digest, shot, component, target)
    rows = []
    for shot in shots:
        if shot in by_shot:
            rows.append(by_shot[shot])
        else:
            rows.append(dict(
                shot=shot, status="not_applicable_no_local_edit_case",
                imagegen_calls=0, vision_model_calls=0,
                effect_images_written=0))
    after = {str(root): _tree_snapshot(root) for root in roots}
    require(before == after, "protected source tree changed during offline report")
    report = dict(
        version="local-edit-offline-replay-v1",
        source_batch=str(folder.resolve()),
        batch_sha256=digest,
        policy=dict(
            imagegen_calls=0, vision_model_calls=0,
            effect_images_written=0,
            old_records_modified=False,
            diagnostic_composites_in_memory_only=True),
        protected_trees=[
            dict(path=str(root), files=len(before[str(root)]),
                 tree_sha256=geometry.digest_json(before[str(root)]))
            for root in roots],
        original_trees_unchanged=before == after,
        shots=rows)
    write(output/"report.json", report)
    return report


def _parse_cases(values):
    result = []
    for value in values:
        parts = value.split(":", 1)
        require(len(parts) == 2 and parts[0] and parts[1],
                "--case must be SHOT:COMPONENT")
        result.append(tuple(parts))
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("folder", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--shot", action="append", required=True)
    parser.add_argument("--case", action="append", required=True)
    parser.add_argument("--protect", action="append", type=Path)
    args = parser.parse_args()
    report = run_report(
        args.folder, args.output, args.shot, _parse_cases(args.case),
        protected=args.protect)
    print(json.dumps(dict(
        output=str(args.output),
        version=report["version"],
        shots=len(report["shots"]),
        imagegen_calls=0,
        original_trees_unchanged=report["original_trees_unchanged"]),
        ensure_ascii=False))


if __name__ == "__main__":
    main()
