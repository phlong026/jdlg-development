"""Frozen plan views and independent checks of what each render really shows."""
import argparse
import hashlib
import json
import struct
from pathlib import Path

from harness import collect, digest, geometry, parse, read, require, write
from order_review import read_file
from preflight import checked_reports

CUES = {
    "entrance": {"frame": "门框", "return": "门洞连接的墙面和近端转角", "threshold": "门槛与地面衔接"},
    "depth": {"foot": "被比较家具落脚点", "reference": "参照物落脚点", "depth": "有共同地面参照可判前后"},
    "passage": {"floor": "通路地面完整可追踪", "destination": "通到所问空间的接合处"},
    "span": {"start": "构件或待查墙段起点", "end": "构件或待查墙段终点", "surface": "所问范围可辨，无遮挡影响判定"},
    "identity": {"body": "可辨设备本体", "identifier": "可区分功能或数量的特征"},
    "adjacency": {"near": "最近的物理分隔、窗框或临空落差", "beyond": "紧邻一侧直接可辨，远景树木不算"},
    "divider": {"floor": "分隔所在位置的地面或墙脚", "junction": "分隔、开口或连续界面的衔接"},
}


def encoded(obj):
    return json.dumps(obj, ensure_ascii=False, indent=2, allow_nan=False).encode()


def validate_note(value):
    require(type(value) is str and value.isprintable() and 4 <= len(value.strip()) <= 512, "invalid visual note")


def make_packet(root, packet, images):
    root.mkdir(mode=0o700)
    for name, sha in images.items():
        image = read_file(name)
        require(hashlib.sha256(image).hexdigest() == sha, "image changed")
        with (root / name.name).open("xb") as target:
            target.write(image)
    with (root / "packet.json").open("xb") as f:
        f.write(encoded(packet))


def load_answers(root, packet, manifest, extra=()):
    role = packet["role"]
    pages = {r["page"]: r["sha"] for r in packet["rows"]}
    require(root.is_dir() and not root.is_symlink() and
            {p.name for p in root.iterdir()} == set(pages) | {"packet.json", "answers.json"},
            "unexpected reader files")
    for page, sha in pages.items():
        require(hashlib.sha256(read_file(root / page)).hexdigest() == sha, "reader page changed")
    raw = read_file(root / "packet.json")
    require(raw == encoded(packet), "stale visual task " + role)
    sha = hashlib.sha256(raw).hexdigest()
    data = read_file(root / "answers.json")
    answer = parse(data)
    require(set(answer) == {"role", "packet_sha256", "rows", *extra} and answer["role"] == role
            and answer["packet_sha256"] == sha and isinstance(answer["rows"], list)
            and len(answer["rows"]) == len(packet["rows"]), "wrong visual answer " + role)
    manifest[role + "/packet.json"] = sha
    manifest[role + "/answers.json"] = hashlib.sha256(data).hexdigest()
    return answer


def sight_packet(role, records, scope, cards):
    tasks = []
    require(set(scope) == {"checks", "links"} and isinstance(scope["checks"], dict)
            and isinstance(scope["links"], list), "invalid scope")
    for record in records:
        rid = record["id"]
        for card in cards[rid]:
            key = card["key"]
            topic = scope["checks"].get(rid, {}).get(key)
            if topic is None:
                continue
            require(topic in CUES, "invalid topic")
            tasks.append(dict(id=rid, key=key, page=rid+".png", sha=record["render_sha256"],
                              question=card["render"], topic=topic, cues=CUES[topic]))
    require(tasks and len(tasks) == sum(len(v) for v in scope["checks"].values()), "unknown visual checks")
    return dict(role=role, rows=tasks)


def prepare_sight(source, out, records, scope, cards):
    out.mkdir(mode=0o700)
    for role in ("inspect", "verify"):
        packet = sight_packet(role, records, scope, cards)
        make_packet(out / role, packet, {source / r["page"]: r["sha"] for r in packet["rows"]})


def apply_sight(folder, rooms, records, scope, cards, manifest):
    index = {(r["id"], f["key"]): (f, o) for r, e in zip(rooms, records)
             for f, o in zip(r["facts"], e["observations"])}
    for role in ("inspect", "verify"):
        packet = sight_packet(role, records, scope, cards)
        answers = load_answers(folder / role, packet, manifest)
        for row, a in zip(packet["rows"], answers["rows"]):
            require(set(a) == {"id", "key", "seen", "note"} and a["id"] == row["id"]
                    and a["key"] == row["key"] and isinstance(a["seen"], list)
                    and all(type(k) is str and k in row["cues"] for k in a["seen"])
                    and len(set(a["seen"])) == len(a["seen"]), "invalid cue list")
            validate_note(a["note"])
            fact, evidence = index[a["id"], a["key"]]
            fact.setdefault("sight", dict(topic=row["topic"]))[role] = a["seen"]
            evidence.setdefault("sight", {})[role] = a


def scene_packet(detail, doc, rooms, evidence, manifest=None):
    rows, pages = [], {}
    for r, note in zip(rooms, evidence):
        if r["plan_id"].partition("P")[0] != doc:
            continue
        page = r["plan_id"]+".png"
        if page not in pages:
            data = read_file(detail / "inputs" / page)
            require(data.startswith(b"\x89PNG\r\n\x1a\n") and data[12:16] == b"IHDR"
                    and hashlib.sha256(data).hexdigest() == r["page_sha256"], "original PNG required")
            pages[page] = struct.unpack(">II", data[16:24])
        width, height = pages[page]
        objects = [dict(kind=a["kind"], wall=a["wall"], count=a["count"])
                   for a in r["plan"]["anchors"]]
        row = dict(id=r["id"], label=note["label"], box=r["box"], page=page, sha=r["page_sha256"],
                   width=width, height=height, facing=r["facing"], objects=objects)
        for key in ("plan_revision", "must_show"):
            if key in r:
                row[key] = r[key]
        rows.append(row)
    require(rows, "document missing")
    # Freeze both first readings and optional order evidence, without
    # leaking the decisions or any free text to the camera reader.
    selected = [r for r in rooms if r["plan_id"].partition("P")[0] == doc]
    signature = hashlib.sha256(encoded([selected, manifest or {}])).hexdigest()
    return dict(role="scene", source_sha256=signature, rows=rows)


def check_coordinates(row, camera):
    require(isinstance(camera, dict) and isinstance(camera["targets"], list), "camera required")
    for p in [*camera["polygon"], *camera["origins"], *(t["point"] for t in camera["targets"]),
              *(p for seg in camera.get("blockers", []) for p in seg)]:
        require(isinstance(p, list) and len(p) == 2 and all(type(n) is int for n in p)
                and 0 <= p[0] < row["width"] and 0 <= p[1] < row["height"], "point outside page")


    # Reject a completely misplaced footprint. Location boxes provide
    # a sanity check only; their edges never define the room geometry.
    box = row["box"]
    # Go verifies that these points belong to the simple polygon. One
    # actual common point is stronger than overlapping bounding boxes.
    def located(point):
        x, y = point[0] / row["width"], point[1] / row["height"]
        return box["x"] < x < box["x"] + box["width"] and box["y"] < y < box["y"] + box["height"]

    require(any(located(t["point"]) for t in camera["targets"]) or
            any(located(p) for p in camera["origins"]), "camera has no reference inside its room")


def apply_scene(folder, packet, rooms, notes, manifest):
    answers = load_answers(folder, packet, manifest, ("shared",))
    index = {r["id"]: r for r in rooms}
    pages = {r["id"]: r for r in packet["rows"]}
    for task, row, note in zip(packet["rows"], answers["rows"], notes):
        key = task["id"]
        require(set(row) == {"id", "camera", "note"} and key == row["id"] == note["id"], "scene order")
        validate_note(row["note"])
        check_coordinates(task, row["camera"])
        index[key]["camera"] = row["camera"]
        note["camera"] = row["note"]
    require(isinstance(answers["shared"], list), "invalid shared list")
    runs = []
    for i, item in enumerate(answers["shared"]):
        require(set(item) == {"kind", "wall", "from_room", "to_room", "from_kind", "to_kind",
                              "start", "end", "note"}, "invalid run")
        validate_note(item["note"])
        a, b = item["from_room"], item["to_room"]
        require(a != b and a in pages and b in pages and pages[a]["page"] == pages[b]["page"],
                "cross-page run")
        run = dict(item, id="run"+str(i+1), width=pages[a]["width"], height=pages[a]["height"])
        runs.append(dict(run))
        del run["note"]
        for key in (a, b):
            index[key].setdefault("shared", []).append(run)
    return runs


def plan(detail, doc, binary, out, scene=None, orders=None):
    from preflight import load_preflight
    from order_review import order_rows, with_orders
    rooms, evidence, manifest = load_preflight(detail)
    tool = digest(binary)
    old = checked_reports(binary, tool, rooms)
    if orders is not None:
        rows = order_rows(rooms, old, evidence, manifest)
        rooms = with_orders(orders, rows, rooms, evidence, manifest)
    packet = scene_packet(detail, doc, rooms, evidence, manifest)
    if scene is None:
        make_packet(out, packet, {detail / "inputs" / r["page"]: r["sha"] for r in packet["rows"]})
        return
    keep = {r["id"] for r in packet["rows"]}
    rooms = [r for r in rooms if r["id"] in keep]
    evidence = [r for r in evidence if r["id"] in keep]
    baseline = checked_reports(binary, tool, rooms)
    runs = apply_scene(scene, packet, rooms, evidence, manifest)
    reports = checked_reports(binary, tool, rooms)
    write(out, dict(manifest=manifest, tool_sha256=tool, payload=rooms, evidence=evidence, runs=runs,
                    rooms=reports, without_scene=baseline))


def link_views(rooms, runs, links):
    require(len(runs) == len(links), "incomplete run coverage")
    index = {r["id"]: {f["key"]: f for f in r["facts"]} for r in rooms}
    pairs = []
    for run, link in zip(runs, links):
        physical = {k: v for k, v in run.items() if k != "note"}
        require(set(link) == {"run", "key", "endpoints"} and link["run"] == physical,
                "wrong physical run")
        # These typed endpoint questions use the same controlled vocabulary
        # as the geometry tool. A yes/no window question cannot describe a run.
        choices = link["endpoints"]
        names = {"counter": ("台面", "台柜", "操作台"), "cabinet": ("柜",), "window_band": ("窗",)}
        require(any(name in link["key"] for name in names.get(run["kind"], ()))
                and isinstance(choices, list) and len(choices) >= 2
                and all(isinstance(v, str) and v and v != "X" for v in choices)
                and len(set(choices)) == len(choices)
                and all(any(x.startswith(prefix) and x[len(prefix):].strip() for x in choices)
                        for prefix in ("延至", "止于")), "expected a typed extent question")
        for rid in (run["from_room"], run["to_room"]):
            fact = index.get(rid, {}).get(link["key"])
            require(fact is not None and fact["kind"] == "structure" and not fact["facing"]
                    and fact.get("sight", {}).get("topic") == "span"
                    and all(fact[role] in choices or fact[role] == "X"
                            for role in ("plan", "survey", "render", "review"))
                    and not any(fact is prev for prev, _ in pairs), "wrong shared endpoint fact")
            pairs.append((fact, run["id"]))
    for fact, run_id in pairs:
        fact["shared_id"] = run_id


def review(case, folder, scope, out, sight=None, preflight=None, binary=None):
    rooms, records, manifest = collect(case, folder)
    raw = read_file(scope)
    scope = parse(raw)
    cards = read(case / "questions.json")
    require(digest(case / "questions.json") == manifest["questions.json"], "changed questions")
    if sight is None:
        prepare_sight(folder, out, records, scope, cards)
        return
    manifest["scope.json"] = hashlib.sha256(raw).hexdigest()
    tool = digest(binary)
    raw = read_file(preflight)
    pre = parse(raw)
    manifest["preflight.json"] = hashlib.sha256(raw).hexdigest()
    require(tool == pre["tool_sha256"] and len(rooms) == len(pre["payload"])
            and checked_reports(binary, tool, pre["payload"]) == pre["rooms"], "stale preflight")
    for r, record, p in zip(rooms, records, pre["payload"]):
        require(all(r[k] == p[k] for k in ("id", "plan_id", "box"))
                and record["plan_sha256"] == p["page_sha256"]
                and hashlib.sha256(record["label"].encode()).hexdigest() == p["label_sha256"],
                "different room or source")
        expected = [{k: v for k, v in run.items() if k != "note"} for run in pre["runs"]
                    if r["id"] in (run["from_room"], run["to_room"])]
        require(expected == p.get("shared", []), "run not bound to source")
    baseline = geometry(binary, rooms)
    apply_sight(sight, rooms, records, scope, cards, manifest)
    link_views(rooms, pre["runs"], scope["links"])
    for link in scope["links"]:
        for rid in (link["run"]["from_room"], link["run"]["to_room"]):
            card = next(q for q in cards[rid] if q["key"] == link["key"])
            require(card["plan_choices"] == card["render_choices"] == link["endpoints"],
                    "different endpoint vocabulary")
    reports = geometry(binary, rooms)
    require(tool == digest(binary), "binary changed")
    for row, report, first in zip(records, reports, baseline):
        row.update(report)
        # A missing view must never clear a previous warning. Store
        # visibility separately from the operational hold.
        risk = {first["verdict"], report["verdict"]} | {s["status"] for s in report.get("shared", [])}
        row["hold"] = "conflict" if "conflict" in risk else "review" if "unknown" in risk else "none"
    write(out, dict(manifest=manifest, tool_sha256=tool, rooms=records, without_views=baseline))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="action", required=True)
    for name, args in [("prepare-plan", "detail doc binary out"), ("plan", "detail doc binary out scene"),
                       ("prepare-sight", "case folder scope out"), ("review", "case folder scope out sight preflight binary")]:
        cmd = sub.add_parser(name)
        for arg in args.split():
            cmd.add_argument(arg, type=str if arg == "doc" else Path)
        if name.endswith("plan"):
            cmd.add_argument("--orders", type=Path)
    opts = vars(parser.parse_args())
    action = plan if opts.pop("action").endswith("plan") else review
    action(**opts)
