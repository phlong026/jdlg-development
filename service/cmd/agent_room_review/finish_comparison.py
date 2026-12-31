"""Compare two generations against one frozen view and its visible component masks, offline."""
import argparse
import json
import math
from pathlib import Path
import subprocess
import tempfile

from PIL import Image

import finish_control as control
import finish_local_offline as offline
import finish_replay as replay
from harness import parse, require, write
from order_review import read_file
import whitebox as wb


def _deltas(result):
    for metric in ("", "chance", "lift"):
        suffix = "_" + metric if metric else ""
        name = metric + "_" if metric else ""
        result[name+"delta_pp"] = 100 * (result["after"+suffix] - result["before"+suffix])
    return result


def _projection(tool, reference, old, new, frame):
    # Use the same directional anchors and random-position coverage for the
    # full projection and each silhouette. No crop or registration is fitted.
    proc = subprocess.run([str(tool.resolve()), "-white", str(reference),
                           "-old", str(old), "-new", str(new)], capture_output=True, timeout=120)
    if proc.returncode == 1 and proc.stderr.strip() in (
            b"insufficient contours in white", b"insufficient contours in old", b"insufficient contours in new"):
        return None
    require(proc.returncode == 0, "projection check failed: " + proc.stderr.decode(errors="replace")[-300:])
    scores = parse(proc.stdout)
    require(scores["method"] == "directional-contour-v1" and type(scores["samples"]) is int
            and scores["samples"] > 0, "invalid projection method or sample count")
    require(all(scores[k] == v for k, v in frame.items()), "inconsistent projection frame")
    for side in ("before", "after"):
        value, chance, lift = scores[side], scores[side+"_chance"], scores[side+"_lift"]
        require(0 <= value <= 1 and 0 <= chance <= 1 and
                math.isclose(lift, value-chance, abs_tol=1e-10), "invalid projection scores")
    return _deltas(scores)


def _aspect_error(shape, white):
    width, height = shape
    return 100 * ((width / height) / (white[0] / white[1]) - 1)


def _size(path):
    with Image.open(path) as image:
        return list(image.size)


def _shot(prepared, row, previous, old_dir, original, new_dir, tool):
    shot = row["id"]
    contract, masks = replay._validate_view(old_dir, original, prepared, row)
    history, history_sha = replay._history(old_dir, original)
    require(previous["historical_audit_sha256"] == history_sha and
            previous["image"] == history["image"] and previous["image_sha256"] == history["image_sha256"]
            and all(previous[key] == row[key] for key in
                    ("room", "camera", "whitebox_sha256", "contract_sha256")),
            "previous report does not match shot or historical output: " + shot)
    old = old_dir/history["image"]
    new = new_dir/(shot+"-result.png")
    measured = measure_pair(prepared, row, contract, masks, old, new, tool)
    require(measured["old_sha256"] == history["image_sha256"], "historical output changed: " + shot)
    return dict(measured, historical_audit_sha256=history_sha)


def measure_pair(prepared, row, contract, masks, old, new, tool):
    """Project both images against identical frozen engineering references."""
    shot = row["id"]
    new_sha = wb.sha(read_file(new))
    white = prepared/(shot+".png")
    frame = dict(white_size=_size(white), old_size=_size(old), new_size=_size(new))
    old_error = _aspect_error(frame["old_size"], frame["white_size"])
    new_error = _aspect_error(frame["new_size"], frame["white_size"])
    frame["aspect_changed"] = max(abs(old_error), abs(new_error)) > 1
    projection = _projection(tool, white, old, new, frame)
    components = []
    for item in contract["components"]:
        cid = item["id"]
        score = None
        reason = "unobservable"
        if cid in masks:
            mask = prepared/"masks"/(shot+"__"+cid+".png")
            if projection:
                score = _projection(tool, mask, old, new, frame)
            reason = None if score else "insufficient_contours"
        components.append(dict(item, mask_sha256=masks.get(cid), projection=score, reason=reason))
    return dict(shot=shot, room=row["room"], label=row["label"], camera=row["camera"],
                whitebox_sha256=row["whitebox_sha256"], contract_sha256=row["contract_sha256"],
                old_image=old.name, old_sha256=wb.sha(read_file(old)),
                new_image=new.name, new_sha256=new_sha, projection=projection,
                old_aspect_error_pct=old_error, new_aspect_error_pct=new_error, components=components,
                reason=None if projection else "insufficient_contours", **frame)


def _aggregate(rows):
    data = [r["projection"] for r in rows if r["projection"] is not None]
    samples = sum(p["samples"] for p in data)
    result = dict(count=len(rows), measured=len(data), samples=samples)
    for key in ("before", "after", "before_chance", "after_chance", "before_lift", "after_lift"):
        result[key] = sum(p[key] * p["samples"] for p in data) / samples if samples else None
    if samples:
        return _deltas(result)
    return dict(result, delta_pp=None, chance_delta_pp=None, lift_delta_pp=None)


def by_kind(items):
    return {key: _aggregate([c for c in items if c["kind"] == key])
            for key in sorted({c["kind"] for c in items})}


def _summary(shots):
    items = [c for s in shots for c in s["components"]]
    same = [s for s in shots if not s["aspect_changed"]]
    return dict(all=_aggregate(shots), same_aspect=_aggregate(same),
                aspect_changed=len(shots)-len(same), components=_aggregate(items),
                required=_aggregate([c for c in items if c["required"]]),
                by_scope={key: _aggregate([c for c in items if c["scope"] == key])
                          for key in sorted({c["scope"] for c in items})},
                by_kind=by_kind(items))


def compare(prepared, prepared_sha, previous_report, old_dir, new_dir, projection_tool, out,
            studio_sha=None):
    prepared, previous_report, old_dir, new_dir, tool, out = map(
        Path, (prepared, previous_report, old_dir, new_dir, projection_tool, out))
    roots = (prepared, old_dir, new_dir)
    require(not out.exists() and not out.is_symlink() and out.parent.is_dir() and
            not any(offline._inside(out, p) for p in (*roots, previous_report.parent)),
            "new output outside source trees required")
    raw = read_file(previous_report)
    prior = parse(raw)
    require(prior["version"] == "surface-replay-v1", "expected frozen surface replay report")
    before = [offline._tree_snapshot(p) for p in roots]
    tool_sha = wb.sha(read_file(tool))
    previous = wb.index(prior["shots"], "shot")
    current = wb.index([row for row, _ in control.jobs(prepared, prepared_sha)])
    original = wb.index([row for row, _ in control.jobs(old_dir, prior["batch_sha256"])])
    require(current.keys() == original.keys() == previous.keys(), "different shot sets")
    studio = new_dir/"studio.json"
    require(studio_sha or not (studio.exists() or studio.is_symlink()), "studio digest required")
    if studio_sha:
        import finish_studio
        native = wb.index(finish_studio.verify(new_dir, studio_sha), "shot")
        batch = parse(read_file(studio))
        trial = wb.index(batch["rows"])
        require(batch["prepared_sha256"] == prepared_sha and native.keys() == current.keys() == trial.keys()
                and all(trial[k][field] == row[field] for k, row in current.items()
                        for field in ("room", "camera", "contract_sha256")),
                "different studio controls")
        baseline = "source_whitebox_sha256" if "scene_sha256" in batch else "whitebox_sha256"
        require(all(trial[k][baseline] == row["whitebox_sha256"] for k, row in current.items()),
                "different studio baseline")
    shots = [_shot(prepared, row, previous[k], old_dir, original[k], new_dir, tool)
             for k, row in current.items()]
    if studio_sha:
        require(all(s["new_sha256"] == native[s["shot"]]["sha256"] for s in shots),
                "unbound comparison image")
        # The detailed rendering is an input to the current generation. Compare
        # both images to it separately, never as a substitute for plan anchors.
        for shot in shots:
            binding = trial[shot["shot"]]["passes"]["__studio"]
            reference = new_dir/binding["file"]
            require(_size(reference) == shot["white_size"] and wb.sha(read_file(reference)) == binding["sha256"],
                    "invalid studio reference")
            frame = {k: shot[k] for k in ("white_size", "old_size", "new_size", "aspect_changed")}
            shot["studio_reference_sha256"] = binding["sha256"]
            shot["studio_projection"] = _projection(tool, reference, old_dir/shot["old_image"],
                                                    new_dir/shot["new_image"], frame)
    require(before == [offline._tree_snapshot(p) for p in roots] and raw == read_file(previous_report)
            and tool_sha == wb.sha(read_file(tool)), "comparison input changed")
    report = dict(
        version="finish-comparison-v1", prepared_sha256=prepared_sha,
        previous_report_sha256=wb.sha(raw), batch_sha256=prior["batch_sha256"],
        projection_tool_sha256=tool_sha, original_trees_unchanged=True,
        policy=dict(diagnostic_only=True, new_image_binding="shot filename only",
                    visual_confirmation=False, acceptance_receipts=0, vision_model_calls=0, imagegen_calls=0,
                    reference="frozen whitebox for views, visible binary silhouette for components",
                    aggregation="weighted by reference anchors, unmeasured views and masks excluded",
                    aspect="signed ratio error in percent; same_aspect excludes deviations over 1%",
                    limits="Normalized frames and visible edges cannot verify camera, identity or quantity."),
        summary=_summary(shots), shots=shots)
    if studio_sha:
        report["studio_sha256"] = studio_sha
        if "scene_sha256" in batch:
            report["scene_sha256"] = batch["scene_sha256"]
            report["policy"]["scene"] = "revised geometry; primary scores still use the original frozen projection"
        report["policy"]["new_image_binding"] = "native studio originals"
        report["policy"]["studio_reference"] = "secondary comparison to current generation input only"
        report["summary"]["studio_reference"] = _aggregate(
            [dict(projection=s["studio_projection"]) for s in shots])
    with tempfile.TemporaryDirectory(dir=out.parent) as temp:
        stage = Path(temp)/"comparison"
        stage.mkdir(mode=0o700)
        write(stage/"report.json", report)
        stage.rename(out)
    return report


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("prepared", "prepared_sha", "previous_report", "old_dir", "new_dir", "projection_tool", "out"):
        parser.add_argument(name)
    parser.add_argument("--studio-sha")
    print(json.dumps(compare(**vars(parser.parse_args()))["summary"], ensure_ascii=False))
