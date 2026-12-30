"""Replay a frozen preflight, bind two independent plan readings and recheck the entire batch."""
import argparse
import hashlib
import json
import struct
import tempfile
from pathlib import Path

from harness import digest, parse, require, write
from order_review import read_file
from preflight import checked_reports
from room_views import load_answers, make_packet, validate_note

ROLES = ("locate", "confirm")
POINTS = {"bath_door", "wet_door", "cabinet_point", "suite_door", "wardrobe_point",
          "bath_jamb_start", "bath_jamb_end", "desk_screen_start", "desk_screen_end"}
EQUIPMENT = {"sink", "wardrobe", "gym_order", "laundry", "wet_partition",
             "cabinet_point", "wardrobe_point", "wet_door"}
CHOICES = {
    "fixture": ("empty", "cabinet"), "entry_zone": ("around_end",),
    **dict.fromkeys(("upper", "right", "lower", "left"), ("mixed", "solid")),
    "wet_partition": ("internal",), "sink": ("center",), "screen": (),
    "laundry": ("shared_left",), "door": ("corridor",), "wardrobe": ("left",),
    "bath_side": ("right",), "bath_segment": ("offset",), "gym_order": ("treadmill_first",),
}


def same_report(left, right):
    # Ignore object key order, but do not silently equate JSON booleans with numbers.
    return json.dumps(left, sort_keys=True, allow_nan=False) == json.dumps(right, sort_keys=True, allow_nan=False)


def baseline(strict, binary):
    raw = read_file(strict)
    pre = parse(raw)
    rooms, notes, manifest = pre["payload"], pre["evidence"], pre["manifest"]
    require("without_replan" not in pre and "without_replan.json" not in manifest
            and len(rooms) == len(notes) and all("replan" not in obj for obj in rooms + notes),
            "expected the original preflight")
    require(all(isinstance(r.get("camera"), dict) and isinstance(r["camera"].get("blockers"), list)
                for r in rooms), "frozen camera and explicit blockers required")
    tool = digest(binary)
    reports = checked_reports(binary, tool, rooms)
    require(same_report(reports, pre["rooms"]), "baseline reports changed")
    # A suite door may belong to the adjacent corridor. Re-read that neighbor
    # as a witness even when it already passed. Its entire report stays frozen.
    witnesses = set()
    for room, report in zip(rooms, reports):
        if any(i["code"] == "anchor_extra" and i["subject"] == "door" for i in report["issues"]):
            plan = room["plan"]
            if plan["walls"][0] == "open":
                witnesses.update(n["id"] for n in plan.get("neighbors", []) if n["wall"] == "a")
    rows = []
    for room, note, report in zip(rooms, notes, reports):
        page = room["plan_id"] + ".png"
        require(note["id"] == room["id"] and hashlib.sha256(note["label"].encode()).hexdigest()
                == room["label_sha256"] and manifest.get(page) == room["page_sha256"],
                "different room or source")
        if report["status"] != "ready" or room["id"] in witnesses:
            rows.append(dict(id=room["id"], label=note["label"], page=page,
                             sha=room["page_sha256"], box=room["box"]))
    return pre, tool, hashlib.sha256(raw).hexdigest(), rows


def prepare(strict, scene, binary, out):
    require(not out.exists() and not out.is_symlink(), "use a new packet directory")
    _, _, source, rows = baseline(strict, binary)
    images = {scene / r["page"]: r["sha"] for r in rows}
    with tempfile.TemporaryDirectory(dir=out.parent) as tmp:
        stage = Path(tmp)
        for role in ROLES:
            make_packet(stage / role, dict(role=role, source=source, rows=rows), images)
        stage.rename(out)


def validate_reading(row, answer, size):
    require(isinstance(answer, dict) and set(answer) == {"id", "facts", "note"}
            and answer["id"] == row["id"] and isinstance(answer["facts"], dict), "invalid reading")
    validate_note(answer["note"])
    facts = answer["facts"]
    for key, value in facts.items():
        if key in POINTS:
            require(isinstance(value, list) and len(value) == 2
                    and all(type(n) is int and 0 <= n < limit for n, limit in zip(value, size)),
                    "invalid plan point")
        else:
            require(key in CHOICES and (value == "unknown" or value in CHOICES[key]), "invalid plan fact")
    if facts.get("fixture") == "empty":
        require(all(facts.get(k, "unknown") == "unknown" for k in EQUIPMENT), "contradictory empty room")


def run(strict, packets, binary, out):
    require(packets.is_dir() and not packets.is_symlink()
            and not out.resolve().is_relative_to(packets.resolve()), "invalid reader directory or output")
    pre, tool, source, rows = baseline(strict, binary)
    manifest = pre["manifest"]
    manifest["without_replan.json"] = source
    index = {r["id"]: (r, e) for r, e in zip(pre["payload"], pre["evidence"])}
    sizes = {}
    for role in ROLES:
        folder = packets / role
        packet = dict(role=role, source=source, rows=rows)
        answers = load_answers(folder, packet, manifest)
        for row, answer in zip(rows, answers["rows"]):
            page = row["page"]
            manifest[role + "/" + page] = row["sha"]
            if page not in sizes:
                # load_answers has verified both the PNG digest and its binding to this packet.
                with (folder / page).open("rb") as image:
                    header = image.read(24)
                require(len(header) == 24 and header.startswith(b"\x89PNG\r\n\x1a\n")
                        and header[12:16] == b"IHDR", "original PNG required")
                sizes[page] = struct.unpack(">II", header[16:])
            validate_reading(row, answer, sizes[page])
            room, note = index[row["id"]]
            room.setdefault("replan", {})[role] = answer["facts"]
            note.setdefault("replan", {})[role] = answer
    reports = checked_reports(binary, tool, pre["payload"])
    require(all(old["status"] != "ready" or same_report(old, new)
                for old, new in zip(pre["rooms"], reports)), "previously ready room changed")
    pre.update(tool_sha256=tool, without_replan=pre["rooms"], rooms=reports)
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
