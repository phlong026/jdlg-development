"""Offline comparison of two native Studio generations sharing one frozen camera set."""
import argparse
from pathlib import Path
import tempfile

import finish_comparison as metrics
import finish_control as control
import finish_local_offline as offline
import finish_material as material
import finish_replay as replay
import finish_studio as studio
from harness import parse, require, write
from order_review import read_file
import whitebox as wb


def check_view(base, row, derived):
    source = "source_whitebox_sha256" if derived else "whitebox_sha256"
    require(all(base[k] == row[k] for k in ("id", "room", "camera", "contract_sha256"))
            and row["frozen_job_sha256"] == base["job_sha256"] and row[source] == base["whitebox_sha256"]
            and (not derived or row.get("scene_ready") is True), "incompatible studio view")


def check_outputs(before, after):
    require(before and before.keys() == after.keys(), "different native shots")
    ids = [v["sha256"] for batch in (before, after) for v in batch.values()]
    require(len(set(ids)) == len(ids), "repeated native output")


def check_required(row, contract, masks):
    required = {c["id"] for c in contract["components"] if c["required"] and c["scope"] == "identifiable"}
    require(required == set(row["parts"]) and required <= masks.keys(), "incomplete required masks")


def check_clay(earlier, current):
    require(earlier != current, "duplicate clay reference")


def calibrated_mask(frozen, mask, earlier):
    """Recover a physical ID only when its complete original silhouette agrees."""
    require(frozen.size == mask.size == earlier.size and mask.mode == "L" and
            all(layer.mode in ("I", "I;16") for layer in (frozen, earlier)), "incompatible instance grids")
    pixels = mask.tobytes()
    first = pixels.find(b"\xff")
    require(first >= 0, "empty frozen mask")
    index = frozen.getpixel((first % mask.width, first // mask.width))
    require(material.select_ids(frozen, [index]).tobytes() == pixels, "ambiguous physical mask")
    return index, material.select_ids(earlier, [index])


def _compare_components(prepared, prior_scene, record, tool, old, new, frame):
    key = record["shot"]
    frozen = material._read_png(prepared/(key+"__instance.png"))
    earlier = material._read_png(prior_scene/(key+"__studio_instance.png"))
    items = []
    with tempfile.TemporaryDirectory() as tmp:
        reference = Path(tmp)/"mask.png"
        for part in record["components"]:
            item = {name: part[name] for name in ("id", "kind", "required")}
            items.append(item)
            item.update(projection=None, reason="no_original_mask")
            if not part["mask_sha256"]:
                continue
            original = material._read_png(prepared/"masks"/(key+"__"+part["id"]+".png")).convert("L")
            index, mask = calibrated_mask(frozen, original, earlier)
            item.update(index=index, pixels=mask.histogram()[255], reason="hidden_after_calibration")
            if item["pixels"]:
                mask.save(reference)
                score = metrics._projection(tool, reference, old, new, frame)
                item.update(projection=score, reason=None if score else "insufficient_contours")
    return items


def _bound(folder, sha, base, prepared_sha, require_scene=False):
    current = studio.jobs(folder, sha)
    batch = parse(read_file(folder/"studio.json"))
    require(not require_scene or bool(batch.get("scene_sha256")), "expected derived scene with calibrated instances")
    require(batch["prepared_sha256"] == prepared_sha and current.keys() == base.keys(), "different control")
    for key, (row, _) in current.items():
        check_view(base[key], row, "scene_sha256" in batch)
    return {key: row["whitebox_sha256"] for key, (row, _) in current.items()}


def compare(prepared, prepared_sha, before, before_sha, after, after_sha, tool, out,
            prior_scene=None, prior_scene_sha=None):
    """An optional earlier clay pass gives a second fixed reference."""
    require(bool(prior_scene) == bool(prior_scene_sha), "incomplete prior scene reference")
    if prior_scene:
        check_clay(prior_scene_sha, after_sha)
    prepared, before, after, tool, out = map(Path, (prepared, before, after, tool, out))
    sources = [prepared, before, after]
    if prior_scene:
        prior_scene = Path(prior_scene)
        sources.append(prior_scene)
    require(not out.exists() and not out.is_symlink() and out.parent.is_dir()
            and not any(offline._inside(out, location) for location in sources), "separate new output required")
    originals = [offline._tree_snapshot(d) for d in sources]
    tool_sha = wb.sha(read_file(tool))
    controls = control.jobs(prepared, prepared_sha)
    base = wb.index([r for r, _ in controls])
    if prior_scene:
        require(all("material_passes" in job for _, job in controls), "missing frozen instance channel")
    _bound(before, before_sha, base, prepared_sha)
    current = _bound(after, after_sha, base, prepared_sha)
    if prior_scene:
        check_clay(_bound(prior_scene, prior_scene_sha, base, prepared_sha, require_scene=True), current)
    old, new = [wb.index(studio.verify(d, sha), "shot") for d, sha in ((before, before_sha), (after, after_sha))]
    check_outputs(old, new)
    require(base.keys() == old.keys(), "missing native results")
    shots = []
    for key, row in base.items():
        name = key+"-result.png"
        contract, masks = replay._validate_view(prepared, row, prepared, row)
        check_required(row, contract, masks)
        record = metrics.measure_pair(prepared, row, contract, masks, before/name, after/name, tool)
        require(record["old_sha256"] == old[key]["sha256"] and record["new_sha256"] == new[key]["sha256"],
                "native output changed")
        frame = {k: record[k] for k in ("white_size", "old_size", "new_size", "aspect_changed")}
        for category, folder in (("earlier_clay", prior_scene), ("current_clay", after)):
            if folder:
                ref = folder/(key+".png")
                record[category] = metrics._projection(tool, ref, before/name, after/name, frame)
                record[category+"_sha256"] = wb.sha(read_file(ref))
        if prior_scene:
            record["unchanged_clay"] = record["earlier_clay_sha256"] == record["current_clay_sha256"]
            record["earlier_components"] = _compare_components(
                prepared, prior_scene, record, tool, before/name, after/name, frame)
        shots.append(record)
    require(originals == [offline._tree_snapshot(d) for d in sources] and wb.sha(read_file(tool)) == tool_sha,
            "comparison inputs changed")
    stats = metrics._summary(shots)
    for category in ("earlier_clay", "current_clay"):
        if category in shots[0]:
            stats[category] = metrics._aggregate([dict(projection=s[category]) for s in shots])
    if prior_scene:
        items = [item for shot in shots for item in shot["earlier_components"]]
        stats["earlier_components"] = metrics._aggregate(items)
        stats["earlier_required"] = metrics._aggregate([a for a in items if a["required"]])
        stats["earlier_by_kind"] = metrics.by_kind(items)
    report = dict(version="native-studio-pair-v1", prepared_sha256=prepared_sha, before_sha256=before_sha,
                  after_sha256=after_sha, prior_scene_sha256=prior_scene_sha, tool_sha256=tool_sha,
                  diagnostic_only=True, imagegen_calls=0, acceptance_receipts=0, original_trees_unchanged=True,
                  method="directional-contour-v1", primary="frozen whitebox and original component masks",
                  limitation="Current clay is a generation input. Edge matches cannot prove dimensions, count or identity.",
                  summary=stats, shots=shots)
    with tempfile.TemporaryDirectory(dir=out.parent) as root:
        folder = Path(root)/"comparison"
        folder.mkdir(mode=0o700)
        write(folder/"report.json", report)
        folder.rename(out)
    return report


if __name__ == "__main__":
    args = argparse.ArgumentParser(description=__doc__)
    for name in ("prepared", "prepared_sha", "before", "before_sha", "after", "after_sha", "tool", "out"):
        args.add_argument(name)
    args.add_argument("--prior-scene")
    args.add_argument("--prior-scene-sha")
    print(wb.encode(compare(**vars(args.parse_args()))["summary"]["all"]).decode())
