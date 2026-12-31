"""Offline postflight of native room images. Never sign, overwrite or regenerate."""
import argparse
from pathlib import Path
import subprocess
import tempfile

import finish_comparison as metrics
import finish_control as control
import finish_local_offline as offline
import finish_material as material
import finish_replay as replay
import finish_studio as studio
import finish_studio_pair as pair
import finish_surface as surfaces
from harness import parse, require, write
from order_review import read_file
import whitebox as wb

EDITABLE = {"desk","bed","bench","sofa","chair","table","cabinet","fridge","wardrobe","counter","island"}


def approved_indices(prepared, row, contract, masks, view, parts, grid):
    """Intersect the immutable subject masks with actual same-camera evidence."""
    pair.check_required(row, contract, masks)
    require(view["camera"] == row["camera"], "different correction camera")
    subjects = wb.index(view["subjects"], "index") if view["subjects"] else {}
    inventory = wb.index(parts)
    frozen = material._read_png(prepared/(row["id"]+"__instance.png"))
    approved = set()
    for item in contract["components"]:
        cid = item["id"]
        if not item["required"] or item["kind"] not in EDITABLE:
            continue
        # Original contact with the image edge or a heavily obscured face
        # cannot become an edit permission merely by changing the furniture.
        if (item.get("partial", True) or item.get("touches_frame", True) or
                not 0 <= item.get("occluded_fraction", 1) <= .40):
            continue
        mask = material._read_png(prepared/"masks"/(row["id"]+"__"+cid+".png")).convert("L")
        index, current = pair.calibrated_mask(frozen, mask, grid)
        require(cid in inventory and (inventory[cid]["index"], inventory[cid]["kind"]) == (index, item["kind"]),
                "changed physical subject or component kind")
        target = subjects.get(index)
        if not target or target["sufficient"] is not True or target["scope"] != "identifiable":
            continue
        face = view["surfaces"].get(str(index))
        if not face or not face.get("isolated_pixels"):
            continue
        require(target["visible"] == current.histogram()[255] == sum(face["parts"].values()) and
                target["isolated"] == face["isolated_pixels"], "subject disagrees with calibrated instance")
        approved.add(index)
    return approved


def permissions(parts, measurements, area, approved):
    """Only sufficiently visible, fully framed, independently measured subjects."""
    allowed, partial = [], []
    for part in parts:
        idx, kind = part["index"], part["kind"]
        face = measurements.get(str(idx))
        if not face or not sum(face["parts"].values()):
            continue
        if kind not in EDITABLE | surfaces.OPENINGS:
            continue
        visible, isolated = sum(face["parts"].values()), face.get("isolated_pixels", 0)
        if (not .999 <= face["in_frame"] <= 1 or visible < .0015*area or
                surfaces.scope(kind, face) != "identifiable" or
                (kind in surfaces.PANELS and face["parts"].get("front", 0) < .10*visible) or
                (kind in EDITABLE and idx in approved and not .60*isolated <= visible <= isolated <= area)):
            partial.append(part["id"])
        elif kind in EDITABLE and idx in approved:
            allowed.append(idx)
    require(len(allowed) == len(set(allowed)) and len(allowed) <= 64, "ambiguous or excessive edit scope")
    return allowed, partial


def native_review(shot):
    """Record raw-image regressions separately from any local candidate."""
    earlier = "earlier_clay" in shot
    reference = "earlier_clay" if earlier else "projection"
    score = shot[reference]
    trend = "unmeasured"
    if score is not None:
        trend = "declined" if score["after"] < score["before"] else (
            "improved" if score["after"] > score["before"] else "unchanged")
    required = [c for c in shot["earlier_components" if earlier else "components"] if c["required"]]
    return dict(reference=reference, trend=trend,
                declined=[c["id"] for c in required if c["projection"] is not None and
                          c["projection"]["after"] < c["projection"]["before"]],
                unmeasured=[c["id"] for c in required if c["projection"] is None])


def preserved(scores):
    return bool(scores) and all(p is not None and p["after"] >= p["before"] for p in scores)


def check_result(reply, allowed, exists):
    changed = reply["changed"]
    require(reply["method"] == "interior-alignment-v1" and changed is exists and
            reply["outside_changed"] == 0 and 0 <= reply["before"] <= reply["after"] <= 1,
            "invalid local edit report")
    require([p["index"] for p in reply["details"]] == allowed, "different alignment scope")
    chosen = [p for p in reply["details"] if p["reason"] == "corrected"]
    require(len(chosen) == int(changed) and all(
            a["changed_pixels"] > 0 and .75 <= a["held_after"] <= 1 and
            a["held_after"]-a["held_before"] >= .15 for a in chosen), "unverified local correction")


def _shot(tool, prepared, current, row, view, floor, original, stage):
    key = row["id"]
    photo = current/(key+"-result.png")
    contract, masks = replay._validate_view(prepared, row, prepared, row)
    record = dict(shot=key, original_sha256=original["sha256"], selected="native",
                  selected_sha256=original["sha256"], acceptance=False, needs_visual_review=True)
    if not original["aspect_match"]:
        return dict(record, status="review_aspect", alignment=None)
    ids = current/(key+"__studio_instance.png")
    grid = material._read_png(ids)
    approved = approved_indices(prepared, row, contract, masks, view, floor["components"], grid)
    allowed, partial = permissions(floor["components"], view["surfaces"], grid.width*grid.height, approved)
    record.update(allowed=allowed, partial=partial)
    with tempfile.TemporaryDirectory(dir=stage) as root:
        trial = Path(root)/(key+"-aligned.png")
        args = [str(tool), "-align", "-white", str(current/(key+".png")), "-ids", str(ids), "-new", str(photo),
                "-allow", ",".join(map(str, allowed)), "-out", str(trial)]
        proc = subprocess.run(args, timeout=120, capture_output=True)
        require(proc.returncode == 0, "alignment failed: "+proc.stderr.decode(errors="replace")[-240:])
        reply = parse(proc.stdout)
        check_result(reply, allowed, trial.exists())
        record["alignment"] = reply
        if not reply["changed"]:
            return dict(record, status="native_retained")
        # Native pixels and the approved scene are immutable. Check the separate
        # candidate again against the original geometry and every required mask.
        verified = metrics.measure_pair(prepared, row, contract, masks, photo, trial, tool)
        require(verified["old_sha256"] == original["sha256"] and
                verified["old_size"] == verified["new_size"], "unbound source or resized correction")
        anchors = [verified["projection"]] + [v["projection"] for v in verified["components"] if v["required"]]
        record["engineering_checks"] = anchors
        if not preserved(anchors):
            return dict(record, status="rejected_by_frozen_evidence")
        trial.rename(stage/trial.name)
        return dict(record, selected="aligned", candidate=trial.name, selected_sha256=verified["new_sha256"],
                    status="aligned_candidate_review")


def run(source, prepared, prepared_sha, current, current_sha, tool, out,
        before=None, before_sha=None, prior_scene=None, prior_scene_sha=None):
    require(bool(before) == bool(before_sha) and bool(prior_scene) == bool(prior_scene_sha)
            and (before or not prior_scene), "incomplete comparison")
    source, prepared, current, tool, out = map(Path, (source, prepared, current, tool, out))
    roots = list(dict.fromkeys([source, prepared, current] + [Path(p) for p in (before, prior_scene) if p]))
    require(not out.exists() and not out.is_symlink() and out.parent.is_dir() and
            not any(offline._inside(out, p) for p in roots), "new independent postflight directory required")
    original = [offline._tree_snapshot(p) for p in roots]
    tool = tool.resolve()
    tool_sha = wb.sha(read_file(tool))
    controls = control.jobs(prepared, prepared_sha)
    require(all("material_passes" in job for _, job in controls), "missing frozen instance channel")
    base = wb.index([r for r, _ in controls])
    pair._bound(current, current_sha, base, prepared_sha, require_scene=True)
    native = wb.index(studio.verify(current, current_sha), "shot")
    batch = parse(read_file(prepared/"batch.json"))
    report = read_file(source/"report.json")
    scene = parse(read_file(current/"scene.json"))
    require(scene["review_sha256"] == batch["review_sha256"] == wb.sha(report), "wrong source floor")
    floors = wb.index(parse(report)["floors"])
    views = wb.index(scene["views"])
    require(native.keys() == views.keys() == base.keys() and all(v["ready"] for v in views.values()),
            "unready or incomplete scene")
    with tempfile.TemporaryDirectory(dir=out.parent) as root:
        stage = Path(root)/"delivery"
        stage.mkdir(mode=0o700)
        measured = None
        warnings = {}
        if before:
            comparison = pair.compare(prepared, prepared_sha, before, before_sha, current, current_sha,
                                      tool, stage/"comparison", prior_scene, prior_scene_sha)
            warnings = {s["shot"]: native_review(s) for s in comparison["shots"]}
            measured = wb.sha(read_file(stage/"comparison"/"report.json"))
        shots = []
        for key, row in base.items():
            view = views[key]
            floor = floors[view["floor"]]
            require(view["room"] == row["room"] and row["room"] in floor["rooms"], "wrong room ownership")
            result = _shot(tool, prepared, current, row, view, floor, native[key], stage)
            if before:
                result["native_review"] = warnings[key]
            shots.append(result)
        require(original == [offline._tree_snapshot(p) for p in roots] and tool_sha == wb.sha(read_file(tool)),
                "inputs changed during delivery checks")
        result = dict(version="studio-postflight-v1", prepared_sha256=prepared_sha, current_sha256=current_sha,
                      review_sha256=scene["review_sha256"], tool_sha256=tool_sha, comparison_sha256=measured,
                      scope="candidates_only", imagegen_calls=0, acceptance_receipts=0, originals_unchanged=True,
                      summary=dict(shots=len(shots), aligned=sum(s["selected"] == "aligned" for s in shots),
                                   requires_visual_review=len(shots)), shots=shots)
        write(stage/"report.json", result)
        stage.rename(out)
    return result


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("source", "prepared", "prepared_sha", "current", "current_sha", "tool", "out"):
        parser.add_argument(name)
    for name in ("before","before-sha","prior-scene","prior-scene-sha"):
        parser.add_argument("--"+name)
    print(wb.encode(run(**vars(parser.parse_args()))["summary"]).decode())
