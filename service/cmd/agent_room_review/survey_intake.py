"""Start a private survey from selected PDF pages. Never dispatch a drawing.

A PDF alone yields a page inventory and questions. Two independently frozen
sets of 2D readings permit an unapproved floor mesh, without joint reports,
previous models, camera renders, or acceptance decisions.
"""
import argparse
from collections import defaultdict
from io import BytesIO
import json
import math
from pathlib import Path
from tempfile import TemporaryDirectory

from pypdf import PdfReader

from harness import parse, require, write
from order_review import read_file
import floorbox
import survey_evidence as evidence
import survey_model as model
import survey_initial
import survey_source as source
import whitebox as wb


def vector_candidates(lines, extent):
    """A double-faced interruption can indicate an opening, not its type."""
    walls, openings = [], []
    names = {"WALL": "wall", "A-WALL": "wall", "墙体": "wall", "DOOR": "door",
             "A-DOOR": "door", "门": "door", "WINDOW": "window", "A-WIND": "window", "窗": "window"}
    for axis, strokes in zip(("x", "y"), lines):
        rows = defaultdict(list)
        for pos, left, right, layer in strokes:
            kind = names.get(layer.upper())
            if kind:
                target = walls if kind == "wall" else openings
                target.append(dict(kind=kind, axis=axis, position=round(pos, 2), layer=layer,
                                   span=[round(left, 2), round(right, 2)]))
                if kind == "wall":
                    rows[round(pos, 1)].append((left, right))
        # The two ends must interrupt two distinct, parallel faces.
        # Different gaps on one face or a duplicated line are insufficient.
        gaps = defaultdict(list)
        tolerance = max(.5, extent*.002)
        for pos, runs in sorted(rows.items()):
            end = None
            for a, b in sorted(runs):
                if end is not None and extent*.008 <= a-end <= extent*.125:
                    gaps[round(end/tolerance), round(a/tolerance)].append((pos, end, a))
                end = b if end is None else max(end, b)
        for candidates in gaps.values():
            for first, second in zip(candidates, candidates[1:]):
                if extent*.001 <= second[0]-first[0] <= extent*.03:
                    openings.append(dict(kind="wall_gap", axis=axis, faces=[first[0], second[0]],
                                         span=[round(max(first[1], second[1]), 2),
                                               round(min(first[2], second[2]), 2)]))
    return dict(walls=walls, opening_candidates=openings)


def _texts(raw, page, number, scale):
    try:
        import fitz
    except ImportError:
        # No guessed positions on hosts with only the standard PDF reader.
        for text in (page.extract_text() or "").splitlines():
            yield text, None, None
        return
    with fitz.open(stream=raw, filetype="pdf") as doc:
        p = doc[number-1]
        rotate = p.rotation_matrix
        for block in p.get_text("dict", flags=fitz.TEXTFLAGS_TEXT)["blocks"]:
            for line in block.get("lines", []):
                x, y = line["dir"]
                axis = "x" if abs(y) < .01 else "y" if abs(x) < .01 else None
                if axis and p.rotation in (90, 270):
                    axis = "y" if axis == "x" else "x"
                for span in line["spans"]:
                    x0, y0, x1, y1 = span["bbox"]
                    center = fitz.Point((x0+x1)/2, (y0+y1)/2)*rotate
                    yield span["text"], [round(center.x*scale, 2), round(center.y*scale, 2)], axis


def _sheet(raw, reader, fid, size):
    _, number = source.page_key(fid)
    require(number <= len(reader.pages), "missing requested page")
    page = reader.pages[number-1]
    paper = source._paper(page)
    size = size or [round(v) for v in paper["dimensions"]]
    source._check_ratio(paper, size)
    require(min(size) > 0, "zero-sized PDF page")
    scale = max(size)/max(paper["dimensions"])
    drawing = evidence._page(raw, number, size)
    hints = vector_candidates(drawing["lines"], max(size))
    numbers, labels = [], []
    for text, point, axis in _texts(raw, page, number, scale):
        text = " ".join(text.split())
        if not text or not text.isprintable() or len(text) > 80:
            continue
        parts = text.split()
        if all(s.isascii() and s.isdigit() and len(s) <= 6 for s in parts):
            # Multiple numerals can share one PDF text run. The position
            # describes that run, not a measured endpoint for either value.
            numbers.extend(dict(text=s, axis=axis, run_center=point) for s in parts)
        else:
            labels.append(dict(text=text, axis=axis, run_center=point))
    questions = []
    if not hints["walls"]:
        questions.append("未取得带图层的墙线，请补可读矢量底图或逐段描出房间边界及门窗。")
    if not numbers:
        questions.append("未取得可判读的尺寸字，请补比例尺和两端测点。")
    if not labels:
        questions.append("请标识每个空间的用途和范围。")
    return dict(id=fid, paper=paper, size=size, method=drawing["method"], dimensions=numbers,
                label_candidates=labels, questions=questions, **hints)


def measurements(inputs, delivery, names, plans=None):
    """Retain disagreements. The traced geometry is a draft, not an approval."""
    traces, scales, sizes = inputs["trace"]
    checks, other_scales, other_sizes = inputs["survey"]
    items = wb.index(delivery["payload"])
    require(items.keys() == traces.keys() == checks.keys() == names.keys() and sizes == other_sizes,
            "different room or page coverage")
    controls = wb.index([p["room"] for p in plans]) if plans is not None else None
    require(controls is None or controls.keys() == items.keys(), "incomplete controls")
    rows, floors, surveys = [], {}, {}
    # whitebox.Repair assigns component ownership in sorted room order.
    for rid in sorted(items):
        item = items[rid]
        fid = item["plan_id"]
        source.page_key(fid)
        page = fid+".png"
        size, scale = sizes[page], scales[page]
        require(abs(scale/other_scales[page]-1) <= wb.POLICY["scale_relative_error"],
                "inconsistent independent scale")
        descriptor = dict(size=size, sha256=item["page_sha256"])
        require(surveys.setdefault(fid, descriptor) == descriptor, "different survey pages")
        floor = floors.setdefault(fid, dict(id=fid, rooms=[], page=page, size=size, scale=scale))
        floor["rooms"].append(rid)
        trace, check = traces[rid], checks[rid]
        polygon = item["camera"]["polygon"]
        iou = wb.overlap(polygon, check["polygon"])
        matched, count, reference = wb.match_cuts(trace["cuts"], check["openings"], scale)
        issues = []
        # Independent readings are ordered like whitebox.packet_rows, which
        # may include shared targets absent from the submitted camera.
        views = controls[rid]["control"]["views"] if controls else []
        targets = (views[0]["camera"] if views else item["camera"]).get("targets", [])
        if not targets or len(targets) != len(check["points"]):
            issues.append("missing_targets")
        elif any(p is None or math.dist(p, t["point"])*scale > wb.POLICY["anchor_error_m"]
                 for p, t in zip(check["points"], targets)):
            issues.append("anchor_mismatch")
        if iou < wb.POLICY["outline_iou"]:
            issues.append("outline_mismatch")
        if matched != count or matched != reference:
            issues.append("opening_mismatch")
        if not wb.boundary_agrees(trace["cuts"], check["openings"], scale):
            issues.append("unconfirmed_boundary")
        rows.append(dict(id=rid, label=names[rid], page=page, scale=scale, survey_scale=other_scales[page],
                         size=size, polygon=polygon, cuts=trace["cuts"], furniture=trace["furniture"],
                         survey_polygon=check["polygon"], survey_openings=check["openings"],
                         targets=targets, survey_points=check["points"], outline_iou=iou, openings_matched=matched,
                         openings_traced=count, openings_surveyed=reference, issues=issues))
    return dict(floors=list(floors.values()), rows=rows), surveys


def bind_points(report, built):
    """Annotate newly assembled draft rows with floor-wide part IDs."""
    for row in report["rows"]:
        floor, _, _ = built[Path(row["page"]).stem]
        parts = floorbox.local_parts(row["id"], floor["components"])
        row["points"] = []
        if "missing_targets" in row["issues"]:
            continue
        points = wb.assign(row["targets"], row["survey_points"], parts, row["scale"])
        for point in points:
            if point["part"]:
                part = parts[point["part"]-1]
                point.update(part=part["index"], component=part["id"])
        row["points"] = points
        if any(not p["ok"] for p in points):
            row["issues"].append("unbound_subject")


def _draft(staging, data, documents, pages, paired, worker_pages, worker_tool, review_tool, geometry_tool,
           check_views, extra, extra_sha):
    request, labels, folder, baseline = map(Path, paired[:4])
    require(wb.sha(read_file(baseline)) == paired[4], "wrong independent baseline digest")
    raw, names, locked, _, plans, readings, _ = wb.verified_inputs(request, labels, folder, review_tool, baseline)
    require(locked["answers"]["trace"] != locked["answers"]["survey"], "duplicated readings")
    delivery = parse(raw)
    require(set(delivery) == {"user_id", "conversation_id", "design_version", "sources", "payload"},
            "measurements must not include grants")
    report, surveys = measurements(readings, delivery, names, plans)
    require(set(pages) == surveys.keys(), "page selection differs from measurements")
    measured = staging.parent/"selected"
    bindings = source.register(documents, surveys, worker_pages, measured, worker_tool)
    sheets = {fid: measured/(fid+".png") for fid in pages}
    built = model.build(report, geometry_tool, sheets, delivery)
    bind_points(report, built)
    data.update(status="draft", baseline_sha256=paired[4], readings=locked["answers"], bindings=bindings)
    inventory = []
    for fid, (floor, ledger, mesh) in built.items():
        name = fid+".obj"
        require(wb.sha(mesh) == ledger["source_sha256"], "unbound mesh")
        (staging/name).write_bytes(mesh)
        inventory.append(dict(floor=floor, ledger=ledger, mesh=name))
    require(wb.sha(read_file(baseline)) == paired[4] and parse(read_file(baseline)) == locked and
            read_file(request) == raw and all(wb.sha(read_file(folder/k/"answers.json")) == digest
            for k, digest in locked["answers"].items()), "changed measurements")
    write(staging/"draft-model.json", dict(diagnostic_only=True, floors=inventory, rooms=report["rows"]))
    data["summary"].update(rooms=len(report["rows"]), floors=len(inventory),
                           components=sum(len(f["floor"]["components"]) for f in inventory),
                           targets=sum(len(r["targets"]) for r in report["rows"]),
                           bound_targets=sum(p["ok"] for r in report["rows"] for p in r["points"]),
                           rooms_with_disagreements=sum(bool(r["issues"]) for r in report["rows"]))
    if check_views:
        survey_initial.review(staging, data, documents, raw, delivery, locked, plans, report, sheets,
                              built, review_tool, geometry_tool, worker_pages, extra, extra_sha)
        require(wb.sha(read_file(baseline)) == paired[4] and read_file(request)==raw and
                all(wb.sha(read_file(folder/k/"answers.json")) == digest for k,digest in locked["answers"].items())
                and (not extra or wb.sha(read_file(extra))==extra_sha), "changed survey inputs")
    return surveys


def prepare(documents, pages, out, paired=None, worker_pages=None, worker_tool=None,
            poppler_replay=False, review_tool=None, geometry_tool=None, check_views=False, extra=None, extra_sha=None):
    require((not check_views or paired) and (extra is None)==(extra_sha is None) and
            (not extra or check_views), "view check and registered details require paired measurements")
    require(not out.exists() and not out.is_symlink() and out.parent.is_dir(), "new output directory required")
    require(1 <= len(pages) <= 20 and len(set(pages)) == len(pages) and
            set(documents) == {source.page_key(p)[0] for p in pages}, "wrong document or page selection")
    data = dict(version="survey-intake-v1", diagnostic_only=True, status="awaiting_readings", pages=[],
                documents={k: digest for k, (_, digest) in documents.items()},
                summary=dict(pages=len(pages), floors=0, rooms=0, components=0, renders=0,
                             imagegen_calls=0, acceptance_receipts=0))
    tools = (review_tool, geometry_tool, worker_tool)
    with TemporaryDirectory(dir=out.parent) as temp:
        staging = Path(temp)/"draft"
        staging.mkdir(mode=0o700)
        surveys = {}
        if paired is not None:
            require(len(paired) == 5 and worker_pages and review_tool and geometry_tool and
                    bool(worker_tool) != poppler_replay, "a paired survey requires one explicit worker profile")
            hashes = {tool: wb.sha(read_file(tool)) for tool in tools if tool}
            surveys = _draft(staging, data, documents, pages, paired, worker_pages, worker_tool,
                             review_tool, geometry_tool, check_views, extra, extra_sha)
            require(all(wb.sha(read_file(tool)) == digest for tool, digest in hashes.items()), "changed survey tools")
            data["tools"] = {role: hashes[tool] for role, tool in zip(("review", "geometry", "worker"), tools) if tool}
        else:
            require(not (worker_pages or poppler_replay or any(tools)), "missing paired survey arguments")
        for key, (path, digest) in documents.items():
            require(path.is_file() and path.stat().st_size <= 20 << 20, "missing or oversized document")
            raw = read_file(path)
            require(wb.sha(raw) == digest, "wrong PDF digest")
            reader = PdfReader(BytesIO(raw))
            require(not reader.is_encrypted and 1 <= len(reader.pages) <= 500, "unreadable source")
            for fid in pages:
                if source.page_key(fid)[0] != key:
                    continue
                sheet = _sheet(raw, reader, fid, surveys[fid]["size"] if surveys else None)
                if not surveys:
                    sheet["questions"].append("请分别提交描图和独立复测，核对比例、轮廓、开口、设备及分隔。")
                sheet["questions"].append("请核对层高、构造详图和通行位置。")
                data["pages"].append(sheet)
        data["pages"].sort(key=lambda row: pages.index(row["id"]))
        for key in ("dimensions", "label_candidates", "walls", "opening_candidates"):
            data["summary"][key] = sum(len(p[key]) for p in data["pages"])
        write(staging/"intake.json", data)
        require(not out.exists() and not out.is_symlink(), "output location changed")
        staging.rename(out)
    return data["summary"]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("out", type=Path)
    parser.add_argument("--document", nargs=3, action="append", required=True, metavar=("ID", "SHA", "PDF"))
    parser.add_argument("--page", dest="pages", action="append", required=True)
    parser.add_argument("--paired", nargs=5, metavar=("DELIVERY", "LABELS", "FOLDER", "BASELINE", "SHA"))
    parser.add_argument("--worker-pages", type=Path)
    parser.add_argument("--review-tool", type=Path)
    parser.add_argument("--geometry-tool", type=Path)
    parser.add_argument("--check-views", action="store_true", help="Measure the plan cameras without a prior joint survey")
    parser.add_argument("--extra", type=Path)
    parser.add_argument("--extra-sha")
    profile = parser.add_mutually_exclusive_group()
    profile.add_argument("--worker-tool", type=Path)
    profile.add_argument("--poppler-replay", action="store_true")
    args = vars(parser.parse_args())
    entries = args.pop("document")
    docs = {key: (Path(path), digest) for key, digest, path in entries}
    require(len(docs) == len(entries), "duplicate document")
    print(json.dumps(prepare(docs, **args), ensure_ascii=False))


if __name__ == "__main__":
    main()
