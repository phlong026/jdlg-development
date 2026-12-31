"""Rebuild metric floor meshes and sight evidence from registered plan readings.

No stored mesh, prior scene channel, signed image decision or image encoder is
an input. The supplied floor inventory is a cross-check, never a mesh source.
"""
from io import BytesIO
import math
from pathlib import Path
import subprocess

from PIL import Image

import finish_collection
import finish_route
import finish_studio
import floorbox
from harness import parse, require
from order_review import read_file
import scene_layout
import scene_orientation
import scene_recovery as recovery
import whitebox as wb


def _call(tool, flag, request):
    raw = wb.encode(request)
    require(len(raw) <= 16 << 20, "oversized measurement")
    args = [str(Path(tool).resolve())] + ([flag] if flag else [])
    result = subprocess.run(args, input=raw, capture_output=True, timeout=100)
    require(result.returncode == 0, "survey failed " + result.stderr.decode(errors="replace")[:240])
    return parse(result.stdout)


def _space(floor, row, item, sha):
    size = floor["size"]
    require(item["id"] == row["id"] and floor["id"] == item["plan_id"] and
            item["page_sha256"] == sha and row["page"] == floor["page"] and
            row["polygon"] == item["camera"]["polygon"] and row["size"] == size and
            row["scale"] == floor["scale"], "different measurement or drawing")
    blockers = item["camera"].get("blockers", [])
    require(all(wb.point(p, size) for p in row["polygon"]) and
            all(len(line) == 2 and all(wb.point(p, size) for p in line) for line in blockers),
            "outline or divider outside sheet")

    def part(entry, furniture=False):
        require(len(entry) == (6 if furniture else 5) and wb.point(entry[1:3], size) and
                wb.point(entry[3:5], size), "invalid measurement extents")
        obj = dict(kind=entry[0], a=entry[1:3], b=entry[3:5])
        if furniture:
            obj.update(back=entry[5])
        return obj

    return dict(id=row["id"], plan=dict(scale=floor["scale"], height=wb.POLICY["wall_height_m"],
                outline=row["polygon"], blockers=blockers, cuts=[part(v) for v in row["cuts"]],
                furniture=[part(v, True) for v in row["furniture"]]))


def _landings(report, payload, rows, directory):
    roles = ("common", "commoncheck")
    digests = report.get("supplements", {})
    if not any(r in digests for r in roles):
        return {}
    require(directory and all(r in digests for r in roles) and digests[roles[0]] != digests[roles[1]],
            "missing independent landing readings")
    rooms = [dict(id=d["id"], label=rows[d["id"]]["label"], page=d["plan_id"] + ".png",
                  sha=d["page_sha256"], box=d["box"]) for d in payload]
    sizes = {r["page"]: rows[r["id"]]["size"] for r in rooms}
    landings = {k: [] for k in sizes}
    for role in roles:
        source = Path(directory) / role
        packet, answers = [read_file(source / fname) for fname in ("packet.json", "answers.json")]
        data = parse(answers)
        require(wb.sha(answers) == digests[role] and parse(packet) == dict(role=role, rooms=rooms) and
                data["role"] == role and data["packet_sha256"] == wb.sha(packet),
                "unbound common area")
        pages = wb.index(data["pages"], "page")
        require(pages.keys() == sizes.keys(), "wrong common area coverage")
        for key, page in pages.items():
            p = page["polygon"]
            require(len(p) <= 64 and all(wb.point(v, sizes[key]) for v in p) and
                    all(a[0] == b[0] or a[1] == b[1] for a, b in zip(p, p[1:]+p[:1])) and page["note"],
                    "invalid common area polygon")
            if p:
                wb.simple(p)
            landings[key].append(p)
    return landings


def _assemble(original, rows, observations, sha, landings, tool):
    members = original["rooms"]
    spaces = [_space(original, rows[r], observations[r], sha) for r in members]
    edits = []
    for rid in members:
        proposed = rows[rid].get("construction", {}).get("edits", [])
        require(all(ed["room"] == rid for ed in proposed), "wrong repair owner")
        edits.extend(proposed)
    request = dict(page=original["id"], spaces=spaces, changes=edits,
                   landing=landings.get(original["page"], []))
    response = _call(tool, "--survey", request)
    floor = response["floor"]
    # A room's instance numbers bind the targets in its independent readings.
    # Never silently transfer an observation to a newly numbered component.
    for key in ("rooms", "components", "cells", "links", "owners", "landing", "retained", "warnings"):
        require(key not in original or original.get(key) == floor.get(key), "different assembly: " + key)
    decisions = response["decisions"] or []
    require(all([d for d in decisions if d["room"] == rid] == rows[rid].get("repairs", []) for rid in members),
            "unconfirmed model change")
    floor.update({k: original[k] for k in ("id", "size", "page", "scale")})
    scale2 = floor["scale"]**2
    floor["area_m2"] = sum(floorbox.area(c["polygon"]) * scale2 for c in floor["cells"])
    for field in ("landing", "retained"):
        floor[field+"_m2"] = sum(map(floorbox.area, floor.get(field) or [])) * scale2
    mesh = response["obj"].encode("ascii")
    floorbox.check_export(mesh, floor)
    return floor, mesh


def _solid(part, detail, scale):
    """Return the verified opaque prisms in metres. Air gaps never create passage rights."""
    a, b = part["a"], part["b"]
    if a[0] != b[0] and a[1] != b[1] and (
            not part.get("back") or abs(b[0]-a[0]) == abs(b[1]-a[1])):
        return None  # A diagonal line or square does not give a unique long axis.
    axis = int(abs(b[1]-a[1]) > abs(b[0]-a[0]))
    n = 1-axis
    lo, hi = sorted((a[axis]*scale, b[axis]*scale))
    height, depth = detail["height_mm"]/1000, detail["thickness_mm"]/1000
    require(hi > lo and 0 < height <= 20 and 0 < depth <= 3, "invalid measured dimensions")
    if part["kind"] == "unknown":
        require(a[n] == b[n] and not part["index"], "invalid line measurement")
        sign = (1 if b[axis] > a[axis] else -1) * (1 if axis else -1)
        left, right = sorted((a[n]*scale, a[n]*scale+depth*sign))
        update = dict(kind="wall", depth_m=depth)
    else:
        require(part["kind"] == "partition" and part["index"] > 0, "invalid partition measurement")
        if part.get("back") and abs(abs(b[n]-a[n])*scale-depth) > scale:
            return None
        center = (a[n]+b[n])*scale/2
        left, right = center-depth/2, center+depth/2
        # The ray intersection uses exact dimensions. Walking checks use a
        # conservative bounding rectangle, never making a new passage.
        p, q = [min(u, v) for u, v in zip(a, b)], [max(u, v) for u, v in zip(a, b)]
        p[n], q[n] = math.floor(left/scale), math.ceil(right/scale)
        update = dict(back="m", a=p, b=q)
    spans, cursor = [], lo
    for opening in detail["openings"]:
        start = lo + opening["start_mm"]/1000
        end = start + opening["width_mm"]/1000
        head = opening["head_mm"]/1000
        require(cursor <= start < end <= hi+.0005 and opening["sill_mm"] == 0 and 0 < head <= height,
                "invalid aperture span")
        spans.extend([(cursor, start, 0), (start, end, head)])
        cursor = end
    spans.append((cursor, hi, 0))
    boxes = []
    for start, stop, base in spans:
        if stop-start < 1e-6 or base >= height:
            continue
        xy = [(start, left), (stop, left), (stop, right), (start, right)]
        if axis:
            xy = [(y, x) for x, y in reversed(xy)]
        boxes.append([(x, -y, z) for z in (base, height) for x, y in xy])
    return (update, boxes) if boxes else None


def _replace_mesh(mesh, part, boxes):
    # Mesh.OBJ owns each vertex in exactly one group. Leaving removed
    # vertices under a different group would distort camera search bounds.
    lines = mesh.decode("ascii").splitlines()
    if part["index"]:
        old = "g partition_" + str(part["index"])
        require(lines.count(old) == 1, "missing divider geometry")
        start = lines.index(old)
        end = next((i for i in range(start+1, len(lines)) if lines[i].startswith("g ")), len(lines))
        removed = sum(line.startswith("v ") for line in lines[start:end])
        former = sum(line.startswith("v ") for line in lines[:start])
        require(removed > 0, "empty divider mesh")
        for i in range(end, len(lines)):
            if lines[i].startswith("f "):
                ids = [int(n)-removed for n in lines[i].split()[1:]]
                require(min(ids) > former, "shared divider vertices")
                lines[i] = "f %d %d %d" % tuple(ids)
        del lines[start:end]
    else:
        part["index"] = 1 + max([0] + [int(line.rsplit("_", 1)[1]) for line in lines
                                        if line.startswith("g ")])
    lines.append("g %s_%d" % (part["kind"], part["index"]))
    count = sum(line.startswith("v ") for line in lines)
    for box in boxes:
        lines.extend("v %.6f %.6f %.6f" % point for point in box)
        for a, b, c, d in ((0, 3, 2, 1), (4, 5, 6, 7), (0, 1, 5, 4),
                           (1, 2, 6, 5), (2, 3, 7, 6), (3, 0, 4, 7)):
            for triangle in ((a, c, b), (a, d, c)):
                lines.append("f %d %d %d" % tuple(count+i+1 for i in triangle))
        count += len(box)
    return ("\n".join(lines)+"\n").encode("ascii")


def _crosses(poly, line, scale):
    """Clip a zero-width portal against an axis-aligned solid. A corner touch is harmless."""
    start, end = 0., 1.
    for extent, a, b in zip(zip(*poly), line["a"], line["b"]):
        lo, hi = min(extent), max(extent)
        if a == b:
            if a*scale < lo-1e-9 or a*scale > hi+1e-9:
                return False
            continue
        u, v = sorted((x/scale-a)/(b-a) for x in (lo, hi))
        start, end = max(start, u), min(end, v)
    return start+1e-9 < end


def _collision(floor, part, boxes):
    """Do not overwrite a neighbouring room, support, fixture or existing passage."""
    scale = floor["scale"]
    shapes = [[(x, -y) for x, y, _ in box[:4]] for box in boxes]
    for p in floor["components"]:
        if p["id"] == part["id"]:
            continue
        if not p["index"]:
            if any(_crosses(q, p, scale) for q in shapes):
                return "boundary_conflict"
        else:
            footprint = scene_layout._footprint(p, scale)
            if any(scene_layout._intersect(q, footprint) for q in shapes):
                return "opening_conflict" if p["kind"] in ("door", "window") else "component_conflict"
    # Cells include fitted patches and contested regions. Exclude only
    # patches claimed solely by this room when checking a divider inside it.
    reserved = list(floor.get("landing") or []) + list(floor.get("retained") or [])
    for cell in floor.get("cells", []):
        owners = {floor["rooms"][k] for k in cell["rooms"]+cell.get("fitted", [])}
        if part["kind"] == "unknown" or not owners or not owners.issubset(part["rooms"]):
            reserved.append(cell["polygon"])
    for polygon in reserved:
        patch = [(x*scale, y*scale) for x, y in polygon]
        if any(scene_layout._intersect(q, patch) for q in shapes):
            return "space_conflict"
    return None


def _supplement(floor, mesh, changes):
    """Apply only complete, independently bound evidence from survey_evidence."""
    status = dict(applied=[], held=[])
    parts = wb.index(floor["components"]) if changes else {}
    used = set()
    for c in changes:
        keys, items = c["components"], c["segments"]
        require(c["floor"] == floor["id"] and c["requires_recheck"] is True and keys and
                set(keys) <= parts.keys() and len(keys) == len(set(keys)) and not used.intersection(keys) and
                sorted(c["rooms"]) == sorted({r for k in keys for r in parts[k]["rooms"]}),
                "unbound or repeated component")
        used.update(keys)
        if c["kind"] == "installation":
            status["held"].append(dict(id=c["id"], reason="installation_review"))
            continue
        require(c["kind"] in ("partition", "envelope") and c["id"] == keys[0] and
                [s["id"] for s in items] == keys and
                all(parts[k]["a"] == s["a"] and parts[k]["b"] == s["b"] and
                    parts[k]["kind"] == ("partition" if c["kind"] == "partition" else "unknown")
                    for k, s in zip(keys, items)), "misplaced component evidence")
        detail = c["structure"]
        # Do not conflate the two opposing faces of a wall, invent optical
        # properties, add doors without jambs or erase a corner post.
        expected = "partition" if c["kind"] == "partition" else "wall"
        supported = (len(keys) == 1 and detail["kind"] == expected and
                     detail["material"] == "opaque" and not detail.get("corner_post_mm") and
                     all(x["kind"] == "gap" for x in detail["openings"]))
        part = parts[keys[0]]
        result = _solid(part, detail, floor["scale"]) if supported else None
        if result is None:
            status["held"].append(dict(id=c["id"], reason="requires_detailed_model"))
            continue
        update, boxes = result
        reason = _collision(floor, part, boxes)
        if reason:
            status["held"].append(dict(id=c["id"], reason=reason))
            continue
        part.update(update)
        mesh = _replace_mesh(mesh, part, boxes)
        status["applied"].extend(keys)
    return mesh, status


def _probes(tool, floor, mesh, ledger, cameras):
    req, _ = recovery._request(floor, ledger, mesh)
    # The control method needs one nonempty physical group to initialize its
    # index. Panel attribution spans all cabinet fronts, not just this ID.
    subject = next((p["index"] for p in floor["components"] if p["index"] > 0 and
                    p["id"] not in ledger["suppressed"]), None)
    if not subject:
        require(not cameras and not ledger["suppressed"], "orphaned screen")
        return dict(frames=[], decorations=[], triangles=mesh.count(b"\nf "))
    return _call(tool, "--survey-probes", dict(req, candidates=cameras, subjects=[subject]))


def _ledger(tool, floor, mesh, rows, raw, sha, status):
    parts = wb.index(floor["components"])
    poses = scene_layout.check_poses(floor, scene_orientation.orientations(floor, BytesIO(raw)))
    applied = [p for p in poses if p["status"] == "apply"]
    assets, _ = finish_collection.schedule(floor, rows, applied, finish_collection.load())
    hits = finish_studio.screen_conflicts([floor])
    source = wb.sha(mesh)
    ledger = dict(id=floor["id"], source_sha256=source, page_sha256=sha,
                  poses=poses, collection=dict(assets=assets), probes=hits,
                  supplements=status, schematic_height_m=wb.POLICY["wall_height_m"],
                  height_source="policy_assumption", measured_floor_height=False)

    def set_screens(ids):
        temp = mesh
        for key in ids:
            temp = finish_studio._without_screen(temp, parts[key])
        ledger.update(suppressed=ids, derived_sha256=wb.sha(temp))

    candidate = sorted({h["blocker"] for h in hits})
    if len(candidate) > 4 or any(sum(h["blocker"] == k for h in hits) > 16 for k in candidate):
        candidate = []  # Unmeasured lines remain physical and require review.
    views = []
    if candidate and all("joint" in rows[rid] for rid in floor["rooms"]):
        views = [(name, s["camera"]) for rid in floor["rooms"] for name, s, _ in finish_route.views(rows[rid])]
    if not views or len(views) > 128:
        candidate = []
    set_screens(candidate)
    result = _probes(tool, floor, mesh, ledger, [c for _, c in views] if candidate else [])
    if candidate:
        require(len(result["frames"]) == len(views), "missing screen survey")
        for hit in hits:
            bid, fid = [str(parts[hit[k]]["index"]) for k in ("blocker", "fixture")]
            hit["projections"] = [dict(shot=key, front_before=p["before"][fid],
                                       front_without_blocker=p["without"][bid][fid])
                                  for (key, _), p in zip(views, result["frames"])]
    with Image.open(BytesIO(raw)) as page:
        ledger["screens"] = scene_layout.classify_screens(floor, hits, page.convert("L"))
    confirmed = [s["blocker"] for s in ledger["screens"] if s["action"] == "panel_edge"]
    if confirmed != candidate:
        set_screens(confirmed)
        result = _probes(tool, floor, mesh, ledger, [])
    ledger.update(decorations=result["decorations"], triangles=result["triangles"])
    return ledger


def build(report, geometry_tool, pages, delivery, changes=None, common_dir=None):
    """Return a new (floor, ledger, OBJ bytes) by sheet ID. No cached views."""
    floors, rows = wb.index(report["floors"]), wb.index(report["rows"])
    observations = wb.index(delivery["payload"])
    ids = [rid for f in floors.values() for rid in f["rooms"]]
    require(floors.keys() == pages.keys() and len(set(ids)) == len(ids) and
            set(ids) == rows.keys() == observations.keys(), "different survey coverage")
    changes = changes or []
    require(all(c["floor"] in floors for c in changes), "supplement on different sheet")
    landings = _landings(report, delivery["payload"], rows, common_dir)
    built = {}
    for fid, original in floors.items():
        require(original["rooms"] and original["page"] == fid + ".png" and
                fid.isascii() and fid.isalnum(), "invalid sheet key")
        sha = observations[original["rooms"][0]]["page_sha256"]
        raw, size = wb.page_data(Path(pages[fid]), sha)
        require(size == original["size"], "different sheet dimensions")
        floor, mesh = _assemble(original, rows, observations, sha, landings, geometry_tool)
        mesh, status = _supplement(floor, mesh, [c for c in changes if c["floor"] == fid])
        if status["applied"]:
            floorbox.check_export(mesh, floor)
        ledger = _ledger(geometry_tool, floor, mesh, rows, raw, sha, status)
        built[fid] = floor, ledger, mesh
    return built


def measure(floor, ledger, mesh, room, targets, camera, tool):
    """Intersect every ray of one registered frame, including off-target occluders."""
    require(wb.sha(mesh) == ledger["source_sha256"], "different geometric model")
    allowed = {c["index"] for c in floor["components"] if c["index"] > 0 and
               room in c["rooms"] and c["id"] not in ledger["suppressed"]}
    require(0 < len(targets) <= recovery.MAX_SUBJECTS and len(targets) == len(set(targets)) and
            set(targets) <= allowed, "unbound subject")
    req, _ = recovery._request(floor, ledger, mesh)
    result = _call(tool, "", dict(req, subjects=targets, candidates=[camera]))
    require(result["candidates"] == len(result["measurements"]) == 1 and
            result["triangles"] == ledger["triangles"] and result["decorations"] == ledger["decorations"],
            "camera or furnishing changed during survey")
    kinds = {p["index"]: p["kind"] for p in floor["components"] if p["index"] > 0}
    record = result["measurements"][0]
    stats = recovery.assess(record, kinds, targets)
    recovery._scene_review(stats, record, ledger, floor)
    if stats["background"] > .30:
        stats["review"].append("background")
    if (not stats["pass"] and not stats["review"]) or stats["insufficient"] or not stats["primary"]:
        stats["review"].append("subject_visibility")
    stats.update(camera=camera, targets=targets, landmarks=sorted(allowed.intersection(stats["landmarks"])))
    return stats


def measure_many(floor, ledger, mesh, requests, tool):
    # Normal candidate ranking keeps only a shortlist, so grouping candidates
    # in one call would lose failed cameras and their diagnostic evidence.
    return [measure(floor, ledger, mesh, *request, tool) for request in requests]
