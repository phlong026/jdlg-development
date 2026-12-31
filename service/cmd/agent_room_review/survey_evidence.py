"""Locate missing construction details on the verified survey, without drawing.

The host binds each PDF to its exact survey pages before calling analyze().
Plan strokes and nearby dimensions are observations only. A new section
requires a separately pinned, structured transcription and its source PDF.
The returned candidate changes still need a new model and camera review.
"""
from collections import defaultdict
from io import BytesIO
import math
from pathlib import Path

from context_readings import same_segment
from harness import parse, require
from order_review import read_file
from survey_source import page_key
import whitebox as wb


def _integer(value, lo, hi):
    return type(value) is int and lo <= value <= hi


def _page(raw, number, size=None):
    """Only the local host with PyMuPDF can inspect CAD layers.

    Reading the media box with the existing pypdf worker is enough to
    request missing details, never a substitute for observing strokes.
    """
    require(_integer(number, 1, 100000), "invalid source page number")
    result = dict(lines=[[], []], dimensions=[], method="page_only")
    try:
        import fitz
    except ImportError:
        from pypdf import PdfReader
        doc = PdfReader(BytesIO(raw))
        require(not doc.is_encrypted and number <= len(doc.pages), "invalid PDF page")
        page = doc.pages[number-1]
        width, height = float(page.mediabox.width), float(page.mediabox.height)
        if page.rotation in (90, 270):
            width, height = height, width
        _resolution(width, height, size)
        return result
    with fitz.open(stream=raw, filetype="pdf") as doc:
        require(not doc.needs_pass and number <= len(doc), "invalid PDF page")
        if not size:
            return result
        page = doc[number-1]
        media = page.mediabox
        width, height = media.width, media.height
        if page.rotation in (90, 270):
            width, height = height, width
        scale = _resolution(width, height, size)
        # Poppler's legacy survey is based on MediaBox. Never project
        # CropBox-relative points by assuming an unknown page offset.
        if page.cropbox != media:
            return result
        result["method"] = "pdf_vectors"
        rotate = page.rotation_matrix
        for drawing in page.get_drawings():
            if not drawing.get("stroke_opacity"):
                continue
            layer = drawing.get("layer") or ""
            for item in drawing["items"]:
                if item[0] == "l":
                    pairs = [(item[1], item[2])]
                elif item[0] == "re":
                    r = item[1]
                    pairs = [(r.tl, r.tr), (r.tr, r.br), (r.br, r.bl), (r.bl, r.tl)]
                else:
                    continue
                for first, second in pairs:
                    a, b = first * rotate, second * rotate
                    axis = int(abs(a.y-b.y) > abs(a.x-b.x))
                    n = 1-axis
                    if abs(a[n]-b[n])*scale > .25 or abs(a[axis]-b[axis])*scale < 1:
                        continue
                    lo, hi = sorted((a[axis]*scale, b[axis]*scale))
                    result["lines"][axis].append(((a[n]+b[n])*scale/2, lo, hi, layer))
        for x0, y0, x1, y1, text, *_ in page.get_text("words"):
            if text.isascii() and text.isdigit() and len(text) <= 6:
                pos = fitz.Point((x0+x1)/2, (y0+y1)/2) * rotate
                result["dimensions"].append(dict(text=text, point=[round(pos.x*scale), round(pos.y*scale)]))
    return result


def _resolution(width, height, size):
    require(min(width, height) > 0, "invalid page bounds")
    if size:
        scale = max(size) / max(width, height)
        require(max(abs(w*scale-n) for w, n in zip((width, height), size)) <= 1,
                "page proportions do not match survey")
        return scale


def line_evidence(segments, position, span, scale):
    """Union collinear strokes, retaining the layer and real discontinuities."""
    lo, hi = span
    runs = defaultdict(list)
    for pos, left, right, layer in segments:
        a, b = max(lo, left), min(hi, right)
        if a < b and abs(pos-position)*scale <= .30:
            runs[round(pos, 1), layer].append((a, b))
    tracks = []
    for (pos, layer), pieces in runs.items():
        last, covered = lo, 0
        for a, b in sorted(pieces):
            covered += max(0, b-max(a, last))
            last = max(last, b)
        if covered >= .1*(hi-lo):
            tracks.append(dict(position=pos, layer=layer, coverage=round(covered/(hi-lo), 4)))
    tracks.sort(key=lambda t: (abs(t["position"]-position), -t["coverage"], t["layer"]))
    # A name used by CAD draughting is evidence of a line's provenance,
    # never proof that it is full height, solid, load bearing or opaque.
    wall = any(abs(t["position"]-position)*scale <= .035 and t["coverage"] >= .95
               and t["layer"].upper() in ("WALL", "A-WALL", "墙体") for t in tracks)
    return dict(wall_layer=wall, tracks=tracks[:12])


def _segment(part, floor, page):
    a, b = part["a"], part["b"]
    size, scale = floor["size"], floor["scale"]
    require(wb.point(a, size) and wb.point(b, size) and a != b, "bad component extent")
    if not part.get("back") and a[0] != b[0] and a[1] != b[1]:
        # An oblique line cannot be supported by horizontal/vertical tracks.
        return dict(id=part["id"], a=a, b=b, axis=None, length_mm=round(math.dist(a,b)*scale*1000),
                    method=page["method"], nearby_numbers=[], wall_layer=False, tracks=[])
    axis = int(abs(b[1]-a[1]) > abs(b[0]-a[0]))
    n = 1-axis
    # A fixture can have a rectangular footprint instead of a centre line.
    position = (a[n]+b[n])/2
    lo, hi = sorted([a[axis], b[axis]])
    info = line_evidence(page["lines"][axis], position, (lo, hi), scale)
    nearby = [d for d in page["dimensions"] if lo <= d["point"][axis] <= hi and
              abs(d["point"][n]-position)*scale <= 1.]
    return dict(id=part["id"], a=a, b=b, axis=axis, length_mm=round((hi-lo)*scale*1000),
                method=page["method"], nearby_numbers=nearby[:8], **info)


def _hidden(room, indexed):
    hits = defaultdict(set)
    probes = list(room.get("views", []))
    for attempt in room.get("searches", []):
        probes.extend(attempt["measured"])
    for probe in probes:
        for target in probe["insufficient"]:
            if target not in indexed or room["id"] not in indexed[target]["rooms"]:
                continue
            for obstacle, area in probe.get("blockers", {}).get(str(target), {}).items():
                index = int(obstacle)
                if area > 0 and index in indexed and room["id"] in indexed[index]["rooms"]:
                    hits[index].add(indexed[target]["id"])
    return hits


def _requests(floor, held, rows, page):
    parts = wb.index(floor["components"]) if floor["components"] else {}
    indexed = {p["index"]: p for p in parts.values() if p["index"] > 0}
    edges = {}
    for room in held:
        for edge in room["edges"]:
            if edge["resolved"]:
                continue
            part = parts.get(edge["id"])
            require(part and part["kind"] == "unknown" and room["id"] in part["rooms"] and
                    part["a"] == edge["a"] and part["b"] == edge["b"], "misplaced boundary evidence")
            require(edges.setdefault(edge["id"], edge) == edge, "contradictory boundary evidence")
    for key, edge in sorted(edges.items()):
        keys = [key]
        other = edge["opposite"]
        require(not other or other in parts, "missing opposite face")
        if other in edges:
            require(edges[other]["opposite"] == key and other != key and
                    not set(parts[key]["rooms"]).intersection(parts[other]["rooms"]), "unpaired boundary")
            if key > other:
                continue
            keys.append(other)
        segments = [_segment(parts[k], floor, page) for k in keys]
        rooms = sorted({rid for k in keys for rid in parts[k]["rooms"]})
        corner = any(edges[k]["reason"] == "possible_corner" for k in keys)
        yield dict(id=key, kind="envelope", floor=floor["id"], rooms=rooms, components=keys,
                   segments=segments, question=edge["question"], possible_corner=corner)

    partitions = {}
    for room in held:
        rid = room["id"]
        if "detail_only" in room["blockers"]:
            equipment = sorted({p["component"] for p in rows[rid]["points"]
                                if p["kind"] in ("washer", "dryer") and p.get("component")})
            if equipment:
                require(all(k in parts and rid in parts[k]["rooms"] for k in equipment),
                        "unbound equipment")
                yield dict(id=rid+"-installation", kind="installation", floor=floor["id"], rooms=[rid],
                           components=equipment, segments=[], footprint=rows[rid]["polygon"],
                           question="请补设备支承节点、排水点位、安装净距和通行净宽。")
        if "camera_coverage" not in room["blockers"]:
            continue
        hidden = _hidden(room, indexed)
        for index, p in indexed.items():
            if p["kind"] != "partition" or rid not in p["rooms"]:
                continue
            if index not in hidden:
                a, b = p["a"].copy(), p["b"].copy()
                n = int(abs(b[0]-a[0]) > abs(b[1]-a[1]))
                a[n] = b[n] = (a[n]+b[n])/2
                if not any(same_segment(["partition", *a, *b], d, floor["scale"])
                           for d in room["evidence"]["continuous_dividers"]):
                    continue
            partitions.setdefault(index, set()).update(hidden[index])
    for index, targets in sorted(partitions.items()):
        part = indexed[index]
        yield dict(id=part["id"], kind="partition", floor=floor["id"], rooms=part["rooms"],
                   components=[part["id"]], segments=[_segment(part, floor, page)],
                   blocked_targets=sorted(targets), question="请补隔断的材料、净高、厚度、门扇和通行缺口详图。")


def _structure(value, task, floor):
    require(isinstance(value, dict), "missing structure")
    kind = value.get("kind")
    if task["kind"] == "installation":
        require(set(value) == {"kind", "support", "clearance_mm", "drain", "access_mm"} and
                kind == "installation" and value["support"] in ("slab", "wall", "frame") and
                _integer(value["clearance_mm"], 0, 10000) and _integer(value["access_mm"], 1, 10000) and
                wb.point(value["drain"], floor["size"]), "invalid installation detail")
        x, y = value["drain"]
        require(any(a <= x <= b for a, b in wb.intervals(task["footprint"], y)), "drain outside room")
        return
    fields = {"kind", "material", "height_mm", "thickness_mm", "openings"}
    if task.get("possible_corner"):
        fields.add("corner_post_mm")
        require(_integer(value.get("corner_post_mm"), 0, 3000), "missing corner detail")
    require(set(value) == fields and _integer(value["height_mm"], 1, 20000) and
            _integer(value["thickness_mm"], 1, 3000), "incomplete height or thickness")
    materials = {"wall": ("opaque",), "partition": ("opaque", "glass"),
                 "guard": ("rail", "glass"), "window": ("glass",)}
    require(isinstance(kind, str) and kind in materials and value["material"] in materials[kind] and
            (task["kind"] != "partition" or kind in ("wall", "partition")), "unsupported detail")
    segments = task["segments"]
    axis = segments[0]["axis"]
    require(all(s["axis"] == axis for s in segments), "misaligned partition")
    if len(segments) == 2:
        require(axis is not None, "oblique paired faces require detailed survey")
        first, second = segments
        gap = abs(first["a"][1-axis]-second["a"][1-axis])
        # Two independently rounded face locations can differ by two pixels.
        require((first["b"][axis]-first["a"][axis])*(second["b"][axis]-second["a"][axis]) < 0 and
                abs(gap*floor["scale"]*1000-value["thickness_mm"]) <= 2*floor["scale"]*1000,
                "incompatible shared faces")
        start = max(min(s["a"][axis], s["b"][axis]) for s in segments)
        end = min(max(s["a"][axis], s["b"][axis]) for s in segments)
        length = round((end-start)*floor["scale"]*1000)
    else:
        length = segments[0]["length_mm"]
    openings = value["openings"]
    require(length > 0 and isinstance(openings, list) and len(openings) <= 64 and
            (kind != "window" or openings), "invalid openings")
    last = 0
    for op in openings:
        require(isinstance(op, dict) and set(op) == {"kind", "start_mm", "width_mm", "sill_mm", "head_mm"} and
                op["kind"] in ("door", "gap", "window") and (kind != "window" or op["kind"] == "window") and
                _integer(op["start_mm"], last, length) and _integer(op["width_mm"], 1, length-op["start_mm"]) and
                _integer(op["sill_mm"], 0, value["height_mm"]) and (op["kind"] == "window" or op["sill_mm"] == 0) and
                _integer(op["head_mm"], op["sill_mm"]+1, value["height_mm"]), "invalid or overlapping opening")
        last = op["start_mm"]+op["width_mm"]


def _changes(path, expected, scope, tasks, floors, documents):
    if path is None and expected is None:
        return []
    require(path is not None and expected, "independent supplement digest required")
    require(Path(path).is_file() and Path(path).stat().st_size <= 1 << 20, "invalid supplement size")
    raw = read_file(Path(path))
    require(wb.sha(raw) == expected, "wrong supplement digest")
    data = parse(raw)
    require(isinstance(data, dict) and set(data) == {"version", "scope_sha256", "items"} and
            data["version"] == "survey-supplement-v1" and data["scope_sha256"] == scope and
            isinstance(data["items"], list) and 0 < len(data["items"]) <= len(tasks), "stale or empty supplement")
    original_pages = {(documents[doc], number) for doc, number in map(page_key, floors)}
    changes, sections = {}, set()
    for entry in data["items"]:
        require(isinstance(entry, dict) and set(entry) == {"id", "source_file", "source_sha256", "page", "structure"}
                and isinstance(entry["id"], str) and entry["id"] in tasks and entry["id"] not in changes,
                "unknown or repeated detail")
        task = tasks[entry["id"]]
        filename = entry["source_file"]
        require(isinstance(filename, str) and Path(filename).name == filename and
                "\\" not in filename and Path(filename).suffix.lower() == ".pdf", "invalid section filename")
        require(isinstance(entry["source_sha256"], str) and _integer(entry["page"], 1, 500),
                "invalid section reference")
        reference = filename, entry["source_sha256"], entry["page"]
        if reference not in sections:
            file = Path(path).parent / filename
            require(file.is_file() and file.stat().st_size <= 20 << 20, "missing or oversized section")
            source = read_file(file)
            require(wb.sha(source) == entry["source_sha256"] and reference[1:] not in original_pages,
                    "changed or reused plan page")
            _page(source, entry["page"])
            sections.add(reference)
        _structure(entry["structure"], task, floors[task["floor"]])
        changes[task["id"]] = dict(**{k: task[k] for k in ("kind", "floor", "rooms", "components", "segments")},
                                    **entry, requires_recheck=True)
    return list(changes.values())


def analyze(sources, report, audit, extra=None, extra_sha=None):
    """Return local observations, open requests and validated, unapproved changes."""
    floors = wb.index(report["floors"])
    rows, checked = wb.index(report["rows"]), wb.index(audit["rooms"])
    require(rows.keys() == checked.keys() and {rid for f in floors.values() for rid in f["rooms"]} == rows.keys(),
            "different evidence coverage")
    require(set(sources) == {page_key(fid)[0] for fid in floors}, "different source documents")
    documents, tasks, bindings = {}, {}, []
    previous, raw = None, None
    for fid, floor in floors.items():
        key, page = page_key(fid)
        require(floor["scale"] > 0 and math.isfinite(floor["scale"]), "invalid source floor")
        rooms = [checked[rid] for rid in floor["rooms"]]
        require(rooms and all(r["floor"] == fid and r["page_sha256"] == rooms[0]["page_sha256"] for r in rooms),
                "different floor or page digest")
        if key != previous:
            path = Path(sources[key])
            require(path.is_file() and path.stat().st_size <= 20 << 20, "missing or oversized source")
            previous, raw = key, read_file(path)
            digest = wb.sha(raw)
            require(documents.setdefault(key, digest) == digest, "changed input during evidence collection")
        bindings.append([fid, rooms[0]["page_sha256"], floor["size"], floor["scale"]])
        held = [r for r in rooms if r["blockers"]]
        if held:
            observations = _page(raw, page, floor["size"])
            for task in _requests(floor, held, rows, observations):
                require(task["id"] not in tasks, "duplicate request")
                tasks[task["id"]] = task
    rooms = [dict(id=r["id"], floor=r["floor"], blockers=r["blockers"], questions=r["questions"],
                  request_ids=[t["id"] for t in tasks.values() if r["id"] in t["rooms"]])
             for r in checked.values() if r["blockers"]]
    scope = wb.sha(wb.encode(dict(version="survey-evidence-v1", documents=documents, pages=bindings,
                                  scene=audit["scene_sha256"], review=audit["review_sha256"], rooms=rooms,
                                  requests=list(tasks.values()))))
    changes = _changes(extra, extra_sha, scope, tasks, floors, documents)
    segments = [s for t in tasks.values() if t["kind"] == "envelope" for s in t["segments"]]
    summary = dict(rooms=len(rooms), edges=len(segments), wall_layer_edges=sum(s["wall_layer"] for s in segments),
                   dividers=sum(t["kind"] == "partition" for t in tasks.values()),
                   installations=sum(t["kind"] == "installation" for t in tasks.values()), requests=len(tasks),
                   supplemented=len(changes), pending=len(tasks)-len(changes))
    return dict(version="survey-evidence-v1", scope_sha256=scope, documents=documents, summary=summary,
                rooms=rooms, requests=list(tasks.values()), changes=changes, diagnostic_only=True)
