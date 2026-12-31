"""Host-side checks for two independent readings of relative order along a wall."""
import hashlib
import json

from harness import digest, parse, require

ROLES = ("layout", "verify")


def order_rows(rooms, reports, evidence, manifest):
    rows = []
    for room, report, record in zip(rooms, reports, evidence):
        issues = report["issues"]
        if report["status"] != "review" or any(
                i["code"] not in ("order_unknown", "position_estimate") for i in issues):
            continue
        kinds = {kind for i in issues for kind in i["subject"].split("/")}
        anchors = room["plan"]["anchors"]
        walls = {a["wall"] for a in anchors if a["kind"] in kinds and "position" in a}
        for wall in sorted(walls):
            items = sorted(a["kind"] for a in anchors if a["wall"] == wall)
            if len(items) >= 2:
                page = room["plan_id"]
                name = page + (".png" if page + ".png" in manifest else ".jpg")
                rows.append(dict(id=room["id"], label=record["label"], box=room["box"], page=name,
                                 sha=room["page_sha256"], wall=wall, items=items))
    return rows


def packet_bytes(role, rows, manifest):
    # Bind the camera/revision and both initial observations without
    # disclosing the other readers' answers to the visual tasks.
    sources = {k: manifest[k] for k in ("rooms.json", "plan.answers.json", "shot.answers.json")}
    return json.dumps(dict(role=role, sources=sources, rows=rows), ensure_ascii=False, indent=2, allow_nan=False).encode()


def read_file(path):
    require(path.is_file() and not path.is_symlink(), "missing or linked file " + path.name)
    return path.read_bytes()


def prepare_packets(inputs, directory, rows, manifest):
    directory.mkdir(mode=0o700)
    for role in ROLES:
        (directory / role).mkdir()
    for name, sha in {r["page"]: r["sha"] for r in rows}.items():
        data = read_file(inputs / name)
        require(hashlib.sha256(data).hexdigest() == sha, "source page changed")
        for role in ROLES:
            with (directory / role / name).open("xb") as out:
                out.write(data)
    for role in ROLES:
        with (directory / role / "packet.json").open("xb") as out:
            out.write(packet_bytes(role, rows, manifest))


def check_reading(row, answer):
    require(isinstance(answer, dict) and set(answer) == {"id", "wall", "relation", "groups", "evidence"}
            and answer["id"] == row["id"] and answer["wall"] == row["wall"], "wrong order question")
    relation, groups, text = answer["relation"], answer["groups"], answer["evidence"]
    require(isinstance(text, str) and text.isprintable() and 4 <= len(text.strip()) <= 256,
            "invalid order evidence")
    if relation == "ordered":
        require(isinstance(groups, list) and all(
            group == ["washer", "dryer"] or
            (isinstance(group, list) and len(group) == 1 and group[0] in row["items"])
            for group in groups), "invalid order group")
        items = [item for group in groups for item in group]
        require(sorted(items) == row["items"] and len(set(items)) == len(items), "incomplete order")
    else:
        require(relation in ("offset", "unknown") and groups == [], "invalid wall relation")
    return dict(relation=relation, groups=groups, evidence=text)


def read_role(directory, role, rows, manifest):
    folder = directory / role
    require(folder.is_dir() and not folder.is_symlink(), "missing or linked order folder")
    packet = read_file(folder / "packet.json")
    require(packet == packet_bytes(role, rows, manifest), "order packet changed " + role)
    packet_sha = hashlib.sha256(packet).hexdigest()
    manifest[role + "/packet.json"] = packet_sha
    pages = {r["page"]: r["sha"] for r in rows}
    require({p.name for p in folder.iterdir()} == set(pages) | {"packet.json", "answers.json"},
            "unexpected reader materials")
    for name, sha in pages.items():
        image = folder / name
        require(image.is_file() and not image.is_symlink() and digest(image) == sha, "order page changed")
        manifest[role + "/" + name] = sha
    raw = read_file(folder / "answers.json")
    answers = parse(raw)
    require(isinstance(answers, dict) and set(answers) == {"role", "packet_sha256", "rows"}
            and answers["role"] == role and answers["packet_sha256"] == packet_sha
            and isinstance(answers["rows"], list) and len(answers["rows"]) == len(rows),
            "wrong order role, packet or coverage")
    manifest[role + "/answers.json"] = hashlib.sha256(raw).hexdigest()
    return [check_reading(row, answer) for row, answer in zip(rows, answers["rows"])]


def with_orders(directory, rows, rooms, evidence, manifest):
    readings = {role: read_role(directory, role, rows, manifest) for role in ROLES}
    records = {e["id"]: e for e in evidence}
    for i, row in enumerate(rows):
        pair = {role: readings[role][i] for role in ROLES}
        records[row["id"]].setdefault("orders", []).append(dict(wall=row["wall"], **pair))

    payload = [room.copy() for room in rooms]
    for room in payload:
        walls = records[room["id"]].get("orders", [])
        # A repeated kind (e.g. a second window) can select another wall.
        # Never lose a reported offset on that wall by accepting a partial room.
        if walls and all(w[role]["relation"] == "ordered" for w in walls for role in ROLES):
            room["orders"] = [dict(wall=w["wall"], layout=w["layout"]["groups"],
                                   verify=w["verify"]["groups"]) for w in walls]
    return payload
