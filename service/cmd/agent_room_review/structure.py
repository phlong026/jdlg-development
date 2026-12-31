"""Bind two independent structural readings and replay the full replan batch, without rendering."""
import argparse
import hashlib
import struct
import tempfile
from pathlib import Path

from harness import digest, parse, require, write
from order_review import read_file
from preflight import checked_reports
from replan import same_report
from room_views import encoded, load_answers, make_packet, validate_note

ROLES = ("detail", "survey2")
VIEW_COUNTS = {"single": (1,), "joint": (2, 3), "detail": (1,), "hold": (0,)}
CHOICES = {
    "support": ("unknown", "floor", "wall"),
    "screen": ("unknown", "transparent", "opaque"),
    "enclosure": ("unknown", "solid", "glazing", "railing"),
    "pair": ("unknown", "shared", "separate"),
    "sink_side": ("unknown", "left", "right"),
}


def baseline(strict, binary):
    raw = read_file(strict)
    pre = parse(raw)
    rooms, notes, manifest = pre["payload"], pre["evidence"], pre["manifest"]
    require(rooms and len(rooms) == len(notes) == len(pre.get("without_replan", []))
            and "without_replan.json" in manifest and "without_structure" not in pre
            and "without_structure.json" not in manifest
            and all("structure" not in obj for obj in rooms + notes), "expected frozen replan batch")
    require(all(isinstance(r.get("camera"), dict) and isinstance(r["camera"].get("blockers"), list)
                for r in rooms), "frozen camera and explicit blockers required")
    tool = digest(binary)
    reports = checked_reports(binary, tool, rooms)
    require(same_report(reports, pre["rooms"]) and all("control" not in r for r in reports),
            "baseline reports changed")
    rows, pages = [], {}
    for room, note, report in zip(rooms, notes, reports):
        page = room["plan_id"] + ".png"
        require(Path(page).name == page and note["id"] == room["id"]
                and hashlib.sha256(note["label"].encode()).hexdigest() == room["label_sha256"]
                and manifest.get(page) == room["page_sha256"], "different room or source")
        pages[page] = room["page_sha256"]
        if report["status"] != "ready":
            rows.append(dict(id=room["id"], label=note["label"], page=page,
                             sha=room["page_sha256"], box=room["box"]))
    binding = dict(source=hashlib.sha256(raw).hexdigest(), tool_sha256=tool)
    return pre, binding, rows, pages


def page_data(path, sha):
    image = read_file(path)
    require(hashlib.sha256(image).hexdigest() == sha and len(image) >= 24
            and image.startswith(b"\x89PNG\r\n\x1a\n") and image[12:16] == b"IHDR", "original PNG required")
    size = struct.unpack(">II", image[16:24])
    require(all(size), "invalid page dimensions")
    return image, size


def prepare(strict, scene, binary, out):
    require(scene.is_dir() and not scene.is_symlink(), "invalid source folder")
    require(not out.exists() and not out.is_symlink(), "use a new packet directory")
    _, binding, rows, pages = baseline(strict, binary)
    with tempfile.TemporaryDirectory(dir=out.parent) as tmp:
        stage = Path(tmp)
        # Keep a separate source for every page, including pages with only ready rooms.
        source = stage / "pages"
        source.mkdir(mode=0o700)
        for page, sha in pages.items():
            image, _ = page_data(scene / page, sha)
            (source / page).write_bytes(image)
        (stage / "baseline.json").write_bytes(encoded(binding))
        images = {source / r["page"]: r["sha"] for r in rows}
        for role in ROLES:
            make_packet(stage / role, dict(role=role, source=binding["source"], rows=rows), images)
        stage.rename(out)


def validate_reading(row, answer, size):
    require(isinstance(answer, dict) and set(answer) == {"id", "facts", "note"}
            and answer["id"] == row["id"] and isinstance(answer["facts"], dict), "invalid reading")
    validate_note(answer["note"])

    def point(p):
        return isinstance(p, list) and len(p) == 2 and all(
            type(n) is int and 0 <= n < limit for n, limit in zip(p, size))

    def rectangle(r):
        return isinstance(r, list) and len(r) == 4 and point(r[:2]) and point(r[2:]) and r[0] < r[2] and r[1] < r[3]

    for key, value in answer["facts"].items():
        if key == "clear_zones":
            require(isinstance(value, list) and 1 <= len(value) <= 6
                    and all(rectangle(zone) for zone in value), "invalid clear zones")
        elif key == "partitions":
            require(isinstance(value, list) and 1 <= len(value) <= 32
                    and all(isinstance(seg, list) and len(seg) == 2 and all(point(p) for p in seg)
                            and seg[0] != seg[1] for seg in value), "invalid partitions")
        elif key == "band":
            require(rectangle(value), "invalid equipment band")
        elif key == "split_x":
            require(type(value) is int and 0 < value < size[0], "invalid split coordinate")
        else:
            require(key in CHOICES and value in CHOICES[key], "invalid structural fact")


def run(strict, packets, binary, out):
    require(packets.is_dir() and not packets.is_symlink() and not out.resolve().is_relative_to(packets.resolve())
            and {p.name for p in packets.iterdir()} == {*ROLES, "pages", "baseline.json"},
            "invalid reader directory or output")
    pre, binding, rows, pages = baseline(strict, binary)
    raw = read_file(packets / "baseline.json")
    require(raw == encoded(binding), "different source or engine")
    manifest = pre["manifest"]
    manifest["without_structure.json"] = binding["source"]
    manifest["structure-baseline.json"] = hashlib.sha256(raw).hexdigest()
    source = packets / "pages"
    require(source.is_dir() and not source.is_symlink() and {p.name for p in source.iterdir()} == set(pages),
            "unexpected source pages")
    sizes = {}
    for page, sha in pages.items():
        _, sizes[page] = page_data(source / page, sha)
        manifest["pages/" + page] = sha
    index = {}
    for room, note in zip(pre["payload"], pre["evidence"]):
        width, height = sizes[room["plan_id"] + ".png"]
        room["structure"] = dict(width=width, height=height, detail={}, survey2={})
        index[room["id"]] = (room, note)
    for role in ROLES:
        packet = dict(role=role, source=binding["source"], rows=rows)
        answers = load_answers(packets / role, packet, manifest)
        for row, answer in zip(rows, answers["rows"]):
            validate_reading(row, answer, sizes[row["page"]])
            manifest[role + "/" + row["page"]] = row["sha"]
            room, note = index[row["id"]]
            room["structure"][role] = answer["facts"]
            note.setdefault("structure", {})[role] = answer
    reports = checked_reports(binary, binding["tool_sha256"], pre["payload"])
    for old, new in zip(pre["rooms"], reports):
        control = new.get("control")
        require(isinstance(control, dict), "missing structural control")
        mode, views = control.get("mode"), control.get("views")
        require(isinstance(mode, str) and isinstance(views, list) and len(views) in VIEW_COUNTS.get(mode, ())
                and (new["status"] == "ready") == (mode == "single"), "invalid structural control")
        if old["status"] == "ready":
            require(same_report(old, {k: v for k, v in new.items() if k != "control"}),
                    "previously ready room changed")
    pre.update(tool_sha256=binding["tool_sha256"], without_structure=pre["rooms"], rooms=reports)
    write(out, pre)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="action", required=True)
    for name, inputs in [("prepare", "scene"), ("run", "packets")]:
        cmd = sub.add_parser(name)
        for arg in ("strict", inputs, "binary", "out"):
            cmd.add_argument(arg, type=Path)
    opts = vars(parser.parse_args())
    {"prepare": prepare, "run": run}[opts.pop("action")](**opts)
