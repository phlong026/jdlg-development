"""Local host for Codex's independent room readers. No network, drawing or billing adapter."""
import argparse
from copy import deepcopy
import hashlib
import json
from pathlib import Path
import shutil
import subprocess
import tempfile
from boundaries import boundary_packets, boundary_labels

ROLES = ("plan", "render", "survey", "review")


def require(ok, message):
    if not ok:
        raise ValueError(message)


def unique(pairs):
    result = dict(pairs)
    require(len(result) == len(pairs), "duplicate JSON field")
    return result


def parse(raw):
    return json.loads(raw, object_pairs_hook=unique)


def read(path):
    return parse(path.read_text(encoding="utf-8"))


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def write(path, obj):
    with path.open("x", encoding="utf-8") as f:
        json.dump(obj, f, ensure_ascii=False, indent=2, allow_nan=False)
        f.write("\n")


def valid_box(box):
    if set(box) != {"x", "y", "width", "height"}:
        return False
    return all(type(v) in (int, float) and 0 <= v <= 1 for v in box.values()) and all(
        box[size] > 0 and box[pos] + box[size] <= 1.000001
        for pos, size in (("x", "width"), ("y", "height")))


def targets(receipt):
    items = receipt["room_replay"]["items"]
    hashes = {row["ID"]: row for row in receipt["targets"]}
    require(len(hashes) == len(receipt["targets"]), "duplicate target")
    ids = [row["id"] for row in items]
    require(ids and len(ids) == len(set(ids)), "missing or duplicate rooms")
    plans = {"D1P" + str(p) for p in receipt["pages"] if type(p) is int and p > 0}
    require(len(plans) == len(receipt["pages"]), "invalid plan pages")
    require([i for i in hashes if i not in plans] == ids, "target mismatch")
    for row in items:
        key, plan = row["id"], row["plan_id"]
        require(plan in plans and key.startswith(plan + "R") and key[len(plan)+1:].isascii()
                and key[len(plan)+1:].isdigit(), "invalid room binding")
        require(row["kind"] == "room_render" and row["status"] == "completed"
                and row["label"] == hashes[key]["Label"] and valid_box(row["box"]), key)
    return items, hashes


def make_packets(receipt, cards, pages):
    items, hashes = targets(receipt)
    require(set(cards) == {item["id"] for item in items}, "question coverage")
    packets = {r: {"role": r, "rooms": []} for r in ROLES}
    for item in items:
        key, plan = item["id"], item["plan_id"]
        questions = cards[key]
        require(questions and len({q["key"] for q in questions}) == len(questions), key)
        for q in questions:
            require(q["kind"] in ("structure", "furniture") and q["facing"] in ("上", "右", "下", "左", ""), key)
            require(all(type(q[k]) is str and q[k].strip() for k in ("key", "plan", "render")), key)
        for role, packet in packets.items():
            side = "plan" if role in ("plan", "survey") else "render"
            room = dict(id=key, image=(plan if side == "plan" else key) + ".png",
                        sha256=pages[plan] if side == "plan" else hashes[key]["SHA256"])
            if side == "plan":
                room.update(label=item["label"], box=item["box"])
            room["questions"] = []
            for q in questions:
                choices = q[side + "_choices"]
                require(1 < len(choices) <= 23 and len(set(choices)) == len(choices)
                        and all(type(c) is str and c.strip() for c in choices), key)
                opts = {chr(65+i): v for i, v in enumerate(choices)}
                room["questions"].append({"question": q[side], "options": opts})
            packet["rooms"].append(room)
    return packets


def prepare(case, fixture, out):
    receipt, cards = read(case/"receipt.json"), read(case/"questions.json")
    pdf = case/"input.pdf"
    require(receipt["input_sha256"] == digest(pdf), "source PDF changed")
    items, hashes = targets(receipt)
    require(not out.exists(), "use a new output directory")
    with tempfile.TemporaryDirectory(dir=out.parent) as tmp:
        stage = Path(tmp)
        pages = {}
        for n in receipt["pages"]:
            plan = "D1P" + str(n)
            subprocess.run(["pdftoppm", "-singlefile", "-png", "-scale-to", "2400",
                            "-f", str(n), "-l", str(n), str(pdf.resolve()), str(stage/plan)],
                           check=True, timeout=45)
            pages[plan] = digest(stage/(plan+".png"))
        for item in items:
            key = item["id"]
            dst = stage/(key+".png")
            shutil.copyfile(fixture/dst.name, dst)
            require(digest(dst) == hashes[key]["SHA256"], key + " image changed")
        packets = make_packets(receipt, cards, pages)
        packets.update(boundary_packets(packets))
        for role, packet in packets.items():
            write(stage/(role+".json"), packet)
        manifest = {name: digest(case/name) for name in ("input.pdf", "receipt.json", "questions.json")}
        manifest.update({key+".png": sha for key, sha in pages.items()})
        write(stage/"manifest.json", manifest)
        stage.rename(out)


def decode(packet, sha, response):
    require(set(response) == {"role", "packet_sha256", "rooms"}
            and response["role"] == packet["role"] and response["packet_sha256"] == sha,
            "wrong role or stale response")
    require(len(response["rooms"]) == len(packet["rooms"]), "room count")
    results = []
    for task, row in zip(packet["rooms"], response["rooms"]):
        key = task["id"]
        require(set(row) == {"id", "answers"} and row["id"] == key
                and len(row["answers"]) == len(task["questions"]), "answer coverage " + key)
        decoded = []
        for question, answer in zip(task["questions"], row["answers"]):
            require(set(answer) == {"choice", "evidence"}, key)
            choice, evidence = answer["choice"], answer["evidence"]
            require(choice == "X" or choice in question["options"], "bad option " + key)
            require(type(evidence) is str and 4 <= len(evidence.strip()) <= 96
                    and evidence.isprintable(), "missing evidence " + key)
            decoded.append(dict(value=question["options"].get(choice, "X"), evidence=evidence))
        results.append(decoded)
    return results


def collect(case, folder):
    manifest = {name: digest(case/name) for name in ("input.pdf", "receipt.json", "questions.json")}
    frozen = read(folder/"manifest.json")
    require(all(frozen.get(k) == v for k, v in manifest.items()), "case data changed")
    receipt, cards = read(case/"receipt.json"), read(case/"questions.json")
    items, hashes = targets(receipt)
    require(receipt["input_sha256"] == manifest["input.pdf"], "source PDF changed")
    pages = {"D1P"+str(n): digest(folder/("D1P"+str(n)+".png")) for n in receipt["pages"]}
    manifest.update({key+".png": sha for key, sha in pages.items()})
    require(frozen == manifest, "plan page changed")
    packets = make_packets(receipt, cards, pages)
    extra = boundary_packets(packets)
    packets.update(extra)
    observations = {}
    for role, packet in packets.items():
        task, answer = folder/(role+".json"), folder/(role+".answers.json")
        require(read(task) == packet, "modified packet or plan page " + role)
        if not packet["rooms"]:
            observations[role] = []
            continue
        observations[role] = decode(packet, digest(task), read(answer))
        manifest[answer.name] = digest(answer)
        manifest[task.name] = digest(task)
    edges = boundary_labels(extra, observations)
    rooms, evidence = [], []
    for i, item in enumerate(items):
        key = item["id"]
        sha = digest(folder/(key+".png"))
        require(sha == hashes[key]["SHA256"], key + " image changed")
        room = dict(id=key, plan_id=item["plan_id"], box=item["box"], facts=[])
        record = dict(id=key, label=item["label"], plan_sha256=pages[item["plan_id"]],
                      render_sha256=sha, observations=[])
        for j, q in enumerate(cards[key]):
            readings = {role: observations[role][i][j] for role in ROLES}
            record["observations"].append(readings)
            fact = {role: v["value"] for role, v in readings.items()}
            if (key, j) in edges:
                entry = edges[key, j]
                readings["boundary"] = entry
                fact["edge"] = dict(kind=entry["kind"], wall=entry["wall"]["code"], edge=entry["edge"]["code"])
            room["facts"].append(dict(key=q["key"], kind=q["kind"], facing=q["facing"], **fact))
        rooms.append(room)
        evidence.append(record)
    return rooms, evidence, manifest


# Only a prebuilt, trusted geometry tool runs here. Evidence text and paths stay on the host.
PROFILE = """
default_permissions = "geometry"
[permissions.geometry.filesystem]
":minimal" = "read"
":workspace_roots" = "read"
"/Users" = "deny"
"/Volumes" = "deny"
[permissions.geometry.network]
enabled = false
"""


def sandbox(binary, rooms, *args):
    codex = shutil.which("codex")
    require(codex, "Codex CLI required")
    with tempfile.TemporaryDirectory() as tmp:
        job, config = Path(tmp)/"engine", Path(tmp)/"profile"
        job.mkdir()
        config.mkdir()
        (config/"config.toml").write_text(PROFILE)
        executable = job/"geometry"
        shutil.copy(binary, executable)
        command = [codex, "sandbox", "-P", "geometry", "-C", str(job), "--", str(executable), *args]
        result = subprocess.run(command, cwd=job, env={"CODEX_HOME": str(config), "HOME": str(job),
                                "PATH": "/usr/bin:/bin"}, timeout=45, check=True,
                                input=json.dumps(rooms, ensure_ascii=False, allow_nan=False).encode(),
                                stdout=subprocess.PIPE)
        return parse(result.stdout)


def geometry(binary, rooms):
    reports = sandbox(binary, rooms)
    require([r["id"] for r in reports] == [r["id"] for r in rooms], "result coverage")
    for room, report in zip(rooms, reports):
        require([c["key"] for c in report["checks"]] == [f["key"] for f in room["facts"]],
                "result order")
    return reports


def review(case, folder, binary, out, compare=False):
    rooms, records, manifest = collect(case, folder)
    tool_sha = digest(binary)
    reports = geometry(binary, rooms)
    result = dict(manifest=manifest, tool_sha256=tool_sha, rooms=records)
    if compare:
        original = deepcopy(rooms)
        for room in original:
            for fact in room["facts"]:
                fact.pop("edge", None)
        result["without_boundaries"] = geometry(binary, original)
    require(digest(binary) == tool_sha, "binary changed during review")
    for record, report in zip(records, reports):
        record.update(report)
    write(out, result)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="action", required=True)
    for name, args in [("prepare", ["case", "fixture", "out"]),
                       ("review", ["case", "folder", "binary", "out"])]:
        cmd = sub.add_parser(name)
        if name == "review":
            cmd.add_argument("--compare", action="store_true",
                             help="also evaluate the same observations without boundary specialists")
        for arg in args:
            cmd.add_argument(arg, type=Path)
    opts = vars(parser.parse_args())
    {"prepare": prepare, "review": review}[opts.pop("action")](**opts)
