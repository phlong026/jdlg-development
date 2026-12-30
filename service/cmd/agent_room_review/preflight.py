"""Bind independent paper and shot readings to local pages. No render inputs."""
import argparse
import hashlib
from pathlib import Path

from harness import digest, parse, require, sandbox, valid_box, write
from order_review import order_rows, prepare_packets, with_orders


def load_preflight(folder):
    manifest = {}

    def packet(path):
        raw = path.read_bytes()
        manifest[path.name] = hashlib.sha256(raw).hexdigest()
        return parse(raw)

    inputs = folder / "inputs"
    rows = packet(inputs / "rooms.json")
    require(isinstance(rows, list) and 0 < len(rows) <= 128, "room count")
    ids, payload, evidence = [], [], []
    for row in rows:
        require({"id", "plan_id", "label", "facing", "box", "page_sha256"} <= set(row)
                and not set(row) - {"id", "plan_id", "label", "facing", "box", "page_sha256", "must_show", "plan_revision"},
                "unexpected target fields")
        page, rid = row["plan_id"], row["id"]
        doc, _, number = page.partition("P")
        require(doc.startswith("D") and page.isascii() and doc[1:].isdigit() and number.isdigit()
                and rid.startswith(page+"R") and rid not in ids, "invalid target")
        require(valid_box(row["box"]) and isinstance(row["label"], str)
                and 0 < len(row["label"].strip()) <= 128, "invalid room")
        files = [inputs / (page+suffix) for suffix in (".png", ".jpg")]
        matches = [p for p in files if p.is_file() and not p.is_symlink()]
        require(len(matches) == 1, "missing or ambiguous page")
        image = matches[0]
        if image.name not in manifest:
            manifest[image.name] = digest(image)
        require(row["page_sha256"] == manifest[image.name], "page changed")
        ids.append(rid)
        target = {k: v for k, v in row.items() if k != "label"}
        if target.get("must_show") == []:
            del target["must_show"]
        if type(target.get("plan_revision")) is int and target["plan_revision"] == 0:
            del target["plan_revision"]
        target["label_sha256"] = hashlib.sha256(row["label"].encode()).hexdigest()
        payload.append(target)
        evidence.append(dict(id=rid, label=row["label"]))
    for role in ("plan", "shot"):
        answers = packet(folder / (role+".answers.json"))
        require(set(answers) == {"role", "rooms", "packet_sha256"} and answers["role"] == role
                and answers["packet_sha256"] == manifest["rooms.json"], "wrong role or packet")
        require([a["id"] for a in answers["rooms"]] == ids, "answer coverage")
        for room, record, answer in zip(payload, evidence, answers["rooms"]):
            keys = set(answer)
            require({"id", "walls", "anchors", "note"} <= keys
                    and not keys - {"id", "walls", "anchors", "note", "neighbors", "chain"}
                    and isinstance(answer["note"], str) and 4 <= len(answer["note"].strip()) <= 256,
                    "invalid observation")
            room[role] = {k: v for k, v in answer.items() if k not in ("id", "note")}
            if room[role].get("neighbors") == []:
                del room[role]["neighbors"]
            record[role] = answer["note"]
    return payload, evidence, manifest


def checked_reports(binary, sha, rooms):
    reports = sandbox(binary, rooms, "--preflight")
    require(isinstance(reports, list) and len(reports) == len(rooms) and sha == digest(binary), "incomplete run")
    for original, report in zip(rooms, reports):
        require(isinstance(report, dict), "invalid report")
        status, issues = report.get("status"), report.get("issues")
        if status == "ready":
            require(isinstance(report.get("guidance"), str) and report["guidance"].strip()
                    and issues == [], "invalid ready report")
        else:
            require("guidance" not in report and isinstance(issues, list) and issues
                    and all(isinstance(i, dict) and i.get("status") in ("review", "conflict")
                            and all(isinstance(i.get(k), str) and i[k] for k in ("code", "subject"))
                            for i in issues)
                    and status == ("conflict" if any(i["status"] == "conflict" for i in issues)
                                   else "review"), "invalid issues")
        require(all(report.get(k) == original[k] for k in ("id", "plan_id", "box", "page_sha256", "label_sha256"))
                and report.get("plan_revision", 0) == original.get("plan_revision", 0), "invalid result")
    return reports


def run(folder, binary, out, prepare_orders=None, orders=None):
    require(prepare_orders is None or orders is None, "choose only one order review mode")
    rooms, evidence, manifest = load_preflight(folder)
    sha = digest(binary)
    reports = checked_reports(binary, sha, rooms)
    if prepare_orders is not None or orders is not None:
        packet_root = (prepare_orders or orders).resolve()
        require(out.parent.is_dir() and not out.exists() and not out.is_symlink() and
                not out.resolve().is_relative_to(packet_root), "output must be outside reader packets")
        rows = order_rows(rooms, reports, evidence, manifest)
        if prepare_orders is not None:
            prepare_packets(folder / "inputs", prepare_orders, rows, manifest)
        else:
            rooms = with_orders(orders, rows, rooms, evidence, manifest)
            reports = checked_reports(binary, sha, rooms)
    write(out, dict(manifest=manifest, tool_sha256=sha, payload=rooms, evidence=evidence, rooms=reports))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for arg in ("folder", "binary", "out"):
        parser.add_argument(arg, type=Path)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--prepare-orders", type=Path, metavar="DIR", help="create independent order packets")
    mode.add_argument("--orders", type=Path, metavar="DIR", help="verify both order readings and recheck")
    run(**vars(parser.parse_args()))
