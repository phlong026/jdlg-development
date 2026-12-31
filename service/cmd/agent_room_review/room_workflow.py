"""Compile a fresh, owner-scoped room workflow from verified local evidence.

No remote, image writer, text model, charge or publication path. The generated
packet is an input to the worker, not a signed grant or a successful delivery.
"""
import argparse
import hashlib
import json
import math
from pathlib import Path
import subprocess

from harness import parse, require, write
from order_review import read_file
import joint
import scene_recheck
import whitebox as wb


def encoded(value):
    # Match Go's compact json.RawMessage escaping. Hash only the observation
    # array. No owner credentials or old conversation ID belong in this digest.
    data = json.dumps(value, ensure_ascii=False, allow_nan=False, separators=(",", ":"))
    for char in "<>&\u2028\u2029":
        data = data.replace(char, "\\u%04x" % ord(char))
    return data.encode()


def payload_sha(payload):
    return hashlib.sha256(encoded(payload)).hexdigest()


def check_scope(raw, plans, scope):
    expected = dict(version=wb.POLICY["version"], policy=wb.sha(wb.encode(wb.POLICY)),
                    delivery=wb.sha(raw), plans=wb.sha(wb.encode(plans)))
    require(scope == expected, "delivery, policy or projection changed since the joint survey")


def pose(room, shot, floor, points, targets):
    source = shot["source"]
    joint.check_source(floor, room, shot)
    require((source == room) == (not shot.get("portal")), "invalid camera passage")
    # The recheck can retire an inherited upstream or perimeter warning.
    # An unresolved edge still blocks the room before pose() is called.
    require(0 <= shot["background"] <= .30 and not shot["insufficient"] and
            not set(shot.get("review", [])) - {"upstream_view", "unresolved_edges"} and
            all(s["sufficient"] for s in shot["subjects"]), "insufficient camera evidence")
    physical = set(shot["targets"])
    require(physical and len(physical) == len(shot["targets"]) and
            physical == {s["index"] for s in shot["subjects"]}, "changed subject list")
    visible, bound = [], set()
    for i, target in enumerate(targets):
        matches = [p for p in points if p["kind"] == target["kind"] and p["point"] == target["point"]]
        require(len(matches) == 1, "ambiguous point or different drawing")
        point = matches[0]
        if point.get("part") in physical:
            require(point["instance_ok"] and point["semantic_ok"], "component identity not verified")
            bound.add(point["part"])
            visible.append(i)
    require(bound == physical, "unmapped physical subject")
    c = shot["camera"]
    x, y, z = c["Eye"]
    a, b, h = c["Look"]
    axis = math.hypot(a-x, b-y)
    require(axis > 0 and c["OrthoWidth"] == 0 and 0 < c["FOV"] < 180 and
            c["FOV"] == round(c["FOV"]) and floor["scale"] > 0, "invalid perspective")
    heading = round(1000 * math.degrees(math.atan2(a-x, y-b)))
    quarter = (heading + 45000) // 90000
    return dict(origin=[round(x/floor["scale"]), round(y/floor["scale"])], facing="abcd"[quarter % 4],
                yaw_milli=heading-quarter*90000, height_mm=round(z*1000), fov=round(c["FOV"]),
                pitch_milli=round(1000*math.degrees(math.atan2(h-z, axis))), through_portal=source != room,
                visible=visible)


def combine(raw, plans, audit, report):
    check_scope(raw, plans, report["baseline"]["scope"])
    delivery = parse(raw)
    original = wb.index(report["rows"])
    floors = wb.index(report["floors"])
    observations = wb.index(delivery["payload"])
    controls = wb.index([p["room"] for p in plans])
    checked = wb.index(audit["rooms"])
    require(not delivery.get("evidence") and not delivery.get("scene") and
            original.keys() == observations.keys() == controls.keys() == checked.keys(),
            "room coverage or conversation-specific evidence")
    rows = []
    for rid, item in checked.items():
        room, row = controls[rid], original[rid]
        require(item["floor"] == room["plan_id"] and item["page_sha256"] == room["page_sha256"] and
                item["scene_sha256"] == audit["scene_sha256"] and
                wb.sha(item["label"].encode()) == room["label_sha256"], "wrong floor, label or page")
        views = room["control"]["views"]
        require(len(views) == len(row["frames"]) and all(
            all(v["camera"][k] == frame[k] for k in ("origin", "facing", "fov")) and
            [v["reference"]["width"], v["reference"]["height"]] == row["size"]
            for v, frame in zip(views, row["frames"])), "different base projection")
        require(item["rechecked_clear"] == (not item["blockers"]), "contradictory preflight status")
        blockers = list(item["blockers"])
        directions = {"上": "edge_top", "右": "edge_right", "下": "edge_bottom", "左": "edge_left"}
        for edge in item.get("edges", []):
            if edge["resolved"]:
                continue
            side = directions[edge["side"]]
            if side not in blockers:
                blockers.append(side)
            if edge["reason"] == "possible_corner" and "possible_corner" not in blockers:
                blockers.append("possible_corner")
        result = dict(id=rid, plan_id=item["floor"], page_sha256=item["page_sha256"],
                      frames=len(item["selected"]), blockers=blockers)
        if item["rechecked_clear"]:
            require(views and item["selected"] and room["control"]["mode"] in ("single", "joint"),
                    "missing original controls")
            shots = item["selected"]
            require(scene_recheck.covers(shots, {n for s in shots for n in s["targets"]}),
                    "disconnected or duplicate cameras")
            result["poses"] = [pose(rid, shot, floors[item["floor"]], row["points"],
                                    views[0]["camera"]["targets"]) for shot in shots]
        rows.append(result)
    return dict(version="scene-gate-v1", scene_sha256=audit["scene_sha256"],
                payload_sha256=payload_sha(delivery["payload"]), rooms=rows)


def review(tool, flag, request):
    raw = encoded(request)
    require(len(raw) <= (1 << 20), "workflow request too large")
    result = subprocess.run([str(tool.resolve()), flag], input=raw, capture_output=True, timeout=90, check=True)
    return parse(result.stdout)


def verify_worker_pages(directory, plans):
    """Never relabel observations after a different PDF split or re-encoding."""
    require(directory.is_dir() and not directory.is_symlink() and plans, "missing frozen worker pages")
    expected = {}
    for plan in plans:
        room = plan["room"]
        page, sha = room["plan_id"], room["page_sha256"]
        doc, _, number = page.partition("P")
        require(page.isascii() and doc.startswith("D") and doc[1:].isdigit() and number.isdigit(),
                "invalid plan key")
        require(expected.setdefault(page, sha) == sha, "different sources for " + page)
    for page, sha in expected.items():
        choices = [directory / (page + ext) for ext in (".png", ".jpg")]
        files = [f for f in choices if f.exists() or f.is_symlink()]
        require(len(files) == 1, "missing or ambiguous worker page " + page)
        require(wb.sha(read_file(files[0])) == sha,
                "worker page differs: " + page + ". Use its original bytes for a new survey.")


def prepare(delivery_path, joint_dir, scene_dir, scene_sha, geometry_tool, review_tool, out, worker_pages=None):
    raw = read_file(delivery_path)
    delivery = parse(raw)
    before = wb.sha(read_file(review_tool))
    plans = review(review_tool, "--delivery", delivery)
    if worker_pages is not None:
        verify_worker_pages(worker_pages, plans)
    audit = scene_recheck.recheck(joint_dir, scene_dir, scene_sha, geometry_tool)
    report = read_file(joint_dir / "report.json")
    require(wb.sha(report) == audit["review_sha256"], "report changed during preflight")
    scene = combine(raw, plans, audit, parse(report))
    result = review(review_tool, "--workflow", dict(delivery=delivery, scene=scene))
    name = result["filename"]
    require(read_file(delivery_path) == raw and wb.sha(read_file(review_tool)) == before and result["packet"]["scene"] == scene and
            Path(name).name == name and name.startswith("rooms-") and name.endswith(".json"),
            "invalid compiled packet")
    if worker_pages is not None:
        verify_worker_pages(worker_pages, plans)
    out.mkdir(mode=0o700)
    write(out / "preflight.json", audit)
    write(out / "plans.json", result["plans"])
    packets = out / "packets"
    packets.mkdir(mode=0o700)
    write(packets / name, result["packet"])
    return dict(rooms=len(plans), quoted_rooms=sum(bool(p["targets"]) for p in result["plans"]),
                quoted_views=sum(len(p["targets"]) for p in result["plans"]),
                held=sum(bool(p.get("question")) for p in result["plans"]),
                imagegen_calls=0, renders=0, acceptance_receipts=0)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for key in ("delivery_path", "joint_dir", "scene_dir", "out"):
        parser.add_argument(key, type=Path)
    parser.add_argument("--worker-pages", type=Path, help="Exact selected pages from read_document")
    parser.add_argument("--scene-sha", required=True)
    parser.add_argument("--geometry-tool", required=True, type=Path)
    parser.add_argument("--review-tool", required=True, type=Path)
    print(json.dumps(prepare(**vars(parser.parse_args())), ensure_ascii=False))


if __name__ == "__main__":
    main()
