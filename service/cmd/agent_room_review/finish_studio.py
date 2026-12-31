"""Produce independent, camera-bound interior trials. Never authorizes delivery."""
import argparse
from collections import Counter
import os
from pathlib import Path
import subprocess
import sys
import tempfile

import codex_image
import finish_collection as collection
import finish_control as control
import finish_material as material
import finish_surface as surfaces
from harness import parse, require, write
from order_review import read_file
import whitebox as wb
from whitebox_gallery import _KINDS

VERSION = "interior-studio-v1"
CHANNELS = ("__studio", "__studio_instance", "__studio_depth")
FURNITURE = {"bed", "basin", "sink", "sofa", "toilet", "table", "desk", "chair", "bench", "shower",
             "cabinet", "wardrobe", "fridge", "appliance", "counter", "island", "cooktop", "washer", "dryer"}
NAMES = dict(_KINDS, counter="地柜与台面", fridge="冰箱", chair="座椅", bench="长凳",
             partition="隔断", column="柱", door="门洞", appliance="电器")


def screen_conflicts(floors):
    """Find inferred sight blockers rendered through the front edge of a fitted unit."""
    # Forward depth axes of whitebox.fixture / cabinetParts. A floating item
    # has no defensible front. Only line blockers become +/-26 mm strips in
    # whitebox.Assemble. A measured partition with a footprint is different.
    fronts = {"a": (1, "b"), "b": (0, "a"), "c": (1, "a"), "d": (0, "b")}
    # Only types whose front is identified by whitebox.SurfaceParts.
    panels = surfaces.PANELS | {"appliance"}
    hits = []
    for floor in floors:
        blockers = [c for c in floor["components"] if c["kind"] == "partition" and not c.get("back")]
        for part in floor["components"]:
            if part["kind"] not in panels or part.get("back") not in fronts:
                continue
            axis, corner = fronts[part["back"]]
            u = 1 - axis
            low, high = part["a"][u], part["b"][u]
            require(high > low and floor["scale"] > 0, "invalid fixture width or floor scale")
            for edge in blockers:
                a, b = edge["a"], edge["b"]
                gap = abs(a[axis] - part[corner][axis]) * floor["scale"]
                if a[axis] != b[axis] or gap > .026:
                    continue
                overlap = min(high, max(a[u], b[u])) - max(low, min(a[u], b[u]))
                if overlap > 0:
                    hits.append(dict(floor=floor["id"], rooms=part["rooms"], fixture=part["id"],
                                     kind=part["kind"], blocker=edge["id"], front_coverage=overlap/(high-low)))
    return hits


def _without_screen(raw, component):
    require(component["kind"] == "partition" and not component.get("back") and component["index"] > 0,
            "can only test an inferred screen")
    target = ("partition_" + str(component["index"])).encode()
    inside = False
    kept = bytearray()
    for line in raw.splitlines(keepends=True):
        fields = line.split()
        if fields[:1] == [b"g"]:
            inside = fields[1:] == [target]
        # Retain every vertex and group so all other face indices stay valid.
        if not (inside and fields[:1] == [b"f"]):
            kept.extend(line)
    require(len(kept) < len(raw), "missing screen mesh")
    return bytes(kept)


def probe_screens(requests, hits, tool):
    def fronts(frames):
        return {key: {v["id"]: v["surface"]["parts"].get("front", 0) for v in frame["visible"]}
                for key, frame in frames.items()}

    grouped = {}
    for h in hits:
        grouped.setdefault(h["floor"], {}).setdefault(h["blocker"], []).append(h)
    for fid, groups in grouped.items():
        req = requests[fid]
        parts = wb.index(req["components"])
        raw = read_file(Path(req["obj"]))
        before = fronts(control._run_semantics(tool, {fid: req}))
        for blocker, candidates in groups.items():
            with tempfile.TemporaryDirectory() as tmp:
                path = Path(tmp)/"probe.obj"
                path.write_bytes(_without_screen(raw, parts[blocker]))
                after = fronts(control._run_semantics(tool, {fid: dict(req, obj=str(path))}))
            for hit in candidates:
                cid = hit["fixture"]
                hit["projections"] = [dict(shot=k, front_before=before[k].get(cid, 0),
                                           front_without_blocker=after[k].get(cid, 0)) for k in before]
        require(raw == read_file(Path(req["obj"])), "mesh changed during diagnostic")


def inspect(source, review_sha, semantic_tool=None):
    data = read_file(Path(source)/"report.json")
    require(wb.sha(data) == review_sha, "different joint report")
    report = parse(data)
    require(report["version"] == "joint-v1" and report["policy"] == wb.POLICY, "invalid joint report")
    hits = screen_conflicts(report["floors"])
    result = dict(review_sha256=review_sha, floors=len(report["floors"]), diagnostic_only=True,
                  screen_conflicts=hits)
    if semantic_tool:
        tool = Path(semantic_tool).resolve()
        requests, _, manifest = control._semantic_rows(Path(source), report, wb.index(report["rows"]))
        require(manifest["report.json"] == review_sha, "unbound joint review")
        result["semantic_tool_sha256"] = wb.sha(read_file(tool))
        probe_screens(requests, hits, tool)
        require(wb.sha(read_file(tool)) == result["semantic_tool_sha256"], "projection tool changed")
    return result


def prompt(contract):
    cam = contract["camera"]
    visible = contract["components"]
    design = contract.get("collection")
    assets = wb.index(design["assets"]) if design and design["assets"] else {}
    # In collection mode the frozen free-text brief selected the palette.
    # Shape cues now come only from the per-instance projected schedule.
    style = collection.TITLES[design["palette"]] if design else contract["style"]
    contrast = "木作与墙面" if design else "浅木与暖白材质"
    windows = any(v["kind"] == "window" and v["scope"] != "unobservable" for v in visible)
    lines = [
        "横幅 4:3，满幅单张写实建筑摄影。两张输入属于同一机位。第一张白模锁定几何和视线，"
        "第二张是该镜头的三维光照材质图，沿用其色板、真实受光关系、家具轮廓和遮挡。"
        "保持原有目平线、俯仰、画边裁切、消失点及视野宽度，切勿重新取景、后退或增广视角。",
        f"空间为{contract['label']}，镜头高 {cam['Eye'][2]:.2f} 米，水平视角 {cam['FOV']:g} 度。",
        "统一装修语言，仅对实际入镜的品类应用以下要求。" + style,
        f"高端住宅实景摄影，白平衡自然，保留{contrast}的明度差。用多次漫反射、窗边柔光衰减、"
        "细腻接触阴影、真实粗糙度与低调反光表现质感。木材要有连续木纹、细收口和真实板厚。"
        "织物有软包圆角、自然褶皱及缝线，金属有细微拉丝。避免过黄、暗角、过曝、塑料感和锐化光晕。",
        "只在下列投影位置已有的外窗内保留柔焦自然景色，窗框分格与原图一致。" if windows else
        "本镜无外窗，使用画外间接光。明亮的开口和留白不能改成窗、室外天空或绿植。",
        "开放边界保持室内连续关系，透过门洞看见的相邻空间保留原样。所有墙、窗、门框、柜体、"
        "家具及设备保持原位、外形、数量和遮挡。只露出局部的构件延续原投影，禁止补出画外部分。",
        "以下是已入镜构件。位置是左上到右下的百分比范围，仅作定位，不能把编号、数字和标记画进照片。"
    ]
    for v in visible:
        if v["scope"] == "unobservable" or not v["box"]:
            continue
        box = ",".join(str(round(n, 1)) for n in v["box"])
        name = v.get("display_name") or NAMES.get(v["kind"], v["kind"])
        desc = (collection.finish(v, assets.get(v["id"])) if design and v["scope"] == "identifiable"
                else surfaces.visible_finish(v))
        if v["scope"] == "fragment":
            name += "局部"
        lines.append(f"{name} [{box}] {desc}")
    if "decorations" in contract:
        from finish_scene import decor_prompt, material_prompt
        if design:
            lines.extend(collection.cues(design))
        else:
            lines.extend(material_prompt(visible))
        lines.extend(decor_prompt(contract["decorations"], any(c["kind"] == "basin" for c in visible),
                                  design["palette"] if design else None))
    else:
        lines.append("工艺与软装精致克制，只允许少量不遮挡的小件陈设。禁止新增门扇、玻璃隔断、家具、"
                     "灯具和大面积装饰，禁止凭房间名称改变用途。输出单张照片，无人、无字、无边框、无拼图、无水印。")
    return "\n".join(lines)


def geometry_check(ids, depth, refined, new_depth, kinds, required, decorations=(), diagnostic=False):
    require(ids.size == depth.size == refined.size == new_depth.size, "different camera raster")
    original, updated, shared = Counter(), Counter(), Counter()
    changed_ids = changed_depth = 0
    for a, z, b, w in zip(ids.getdata(), depth.getdata(), refined.getdata(), new_depth.getdata()):
        require((a == 0) == (z == 0) and (b == 0) == (w == 0), "invalid visibility")
        original[a] += 1
        updated[b] += 1
        changed_depth += z != w
        fixed = a == 0 or kinds.get(a) not in FURNITURE
        if a == b:
            shared[a] += 1
            require(not fixed or z == w, "static structure depth changed")
        else:
            changed_ids += 1
            require(not fixed or (b != 0 and (kinds.get(b) in FURNITURE or b in decorations)),
                    "static structure exchanged")
    subjects = {}
    for i in required:
        require(diagnostic or (original[i] and updated[i] and shared[i] > 0), "subject lost in detailed view")
        union = original[i] + updated[i] - shared[i]
        subjects[str(i)] = dict(original=original[i], refined=updated[i], overlap=shared[i],
                                iou=shared[i] / union if union else 0.)
    return dict(changed_instance_pixels=changed_ids, changed_depth_pixels=changed_depth, subjects=subjects)


def validate_view(row, shot, contract, manifest):
    require(row["id"] == shot["id"] and row["camera"] == shot["camera"] == contract["camera"]
            and row["room"] == contract["room"] and row["whitebox_sha256"] == manifest[shot["id"]+".png"],
            "changed camera, room or projection")
    require(contract["version"] == "finish-contract-v2" and
            set(contract["required_ids"]) == set(row["parts"]), "changed subjects")


def _run_floor(tool, req, stage, frozen):
    req = dict(req, studio=True)
    with tempfile.TemporaryDirectory(dir=stage) as tmp:
        task = subprocess.run([str(tool.resolve()), "-out-dir", tmp], input=wb.encode(req),
                              capture_output=True, timeout=180*len(req["shots"]))
        require(task.returncode == 0, "studio render failed " + task.stderr.decode(errors="replace")[:400])
        frames = parse(task.stdout)
        require([r["id"] for r in frames] == [s["id"] for s in req["shots"]], "incomplete light pass")
        kinds = {c["index"]: c["kind"] for c in req["components"] if c["index"] > 0}
        index = {c["id"]: c["index"] for c in req["components"]}
        for r in frames:
            key = r["id"]
            row, job = frozen[key]
            for name in material.PASSES[:-1]:
                path = Path(tmp)/(key+"__"+name+".png")
                require(wb.sha(read_file(path)) == job["material_passes"][name]["sha256"],
                        "engineering projection changed " + key + " " + name)
            files = {}
            for suffix in CHANNELS:
                f = Path(tmp)/(key+suffix+".png")
                files[suffix] = dict(file=f.name, sha256=wb.sha(read_file(f)))
                require(material._read_png(f).mode in (("RGB", "RGBA") if suffix == "__studio"
                                                      else ("I", "I;16")), "invalid studio channel")
            images = [material._read_png(Path(tmp)/(key+"__"+p+".png")).convert("I")
                      for p in ("instance", "depth", "studio_instance", "studio_depth")]
            metrics = geometry_check(*images, kinds, [index[cid] for cid in row["parts"]])
            require(all(metrics[k] == r["studio"][k] for k in ("changed_instance_pixels", "changed_depth_pixels")),
                    "inconsistent geometry statistics")
            for binding in files.values():
                f = Path(tmp)/binding["file"]
                f.rename(stage/f.name)
            yield key, files, dict(r["studio"], **metrics)


def check_meshes(requests, batch, manifest):
    for fid in requests:
        require(fid in batch["meshes"] and batch["meshes"][fid] == manifest[fid+"-floor.obj"],
                "indirect lighting requires the original floor")


def prepare(source, prepared, prepared_sha, tool, out, scene_semantic_tool=None,
            palette=None, catalog=None, catalog_sha=None):
    """Render from the original source and require the immutable control passes."""
    source, prepared, tool, out = map(Path, (source, prepared, tool, out))
    require(scene_semantic_tool or not any((palette, catalog, catalog_sha)), "collection needs derived scene")
    if scene_semantic_tool:
        from finish_scene import build
        batch = read_file(prepared/"batch.json")
        require(wb.sha(batch) == prepared_sha, "batch changed")
        return build(source, parse(batch)["review_sha256"], scene_semantic_tool, tool, out,
                     prepared, prepared_sha, palette, catalog, catalog_sha)
    require(not out.exists() and not out.is_symlink() and out.parent.is_dir() and
            not any(p.resolve() in out.resolve().parents for p in (source, prepared)), "new separate output required")
    frozen = {row["id"]: (row, job) for row, job in control.jobs(prepared, prepared_sha)}
    batch = parse(read_file(prepared/"batch.json"))
    data = read_file(source/"report.json")
    require(wb.sha(data) == batch["review_sha256"], "different joint report")
    report = parse(data)
    rows = wb.index(report["rows"])
    selected = list(dict.fromkeys(row["room"] for row, _ in frozen.values()))
    requests, mapping, manifest = control._semantic_rows(source, report, selected)
    check_meshes(requests, batch, manifest)
    require(mapping.keys() == frozen.keys(), "different view set")
    require(wb.sha(data) == manifest["report.json"] and report["policy"] == wb.POLICY, "unbound report")
    for hit in screen_conflicts(report["floors"]):
        if hit["floor"] in requests:
            print("复核遮挡线与设备或柜体正面重叠", wb.encode(hit).decode(), file=sys.stderr)
    tool_sha = wb.sha(read_file(tool))
    items = {}
    with tempfile.TemporaryDirectory(dir=out.parent) as tmp:
        stage = Path(tmp)/"studio"
        stage.mkdir(mode=0o700)
        for floor in report["floors"]:
            if floor["id"] not in requests:
                continue
            req = control._material_request(requests[floor["id"]], floor, rows)
            inputs = wb.index(req["shots"])
            for key, shot in inputs.items():
                row, job = frozen[key]
                require("material_passes" in job, "prepare a material batch first")
                control.draw.eligible(rows[row["room"]])
                contract = parse(read_file(prepared/"contracts"/(key+".json")))
                validate_view(row, shot, contract, manifest)
            for key, files, metrics in _run_floor(tool, req, stage, frozen):
                row, _ = frozen[key]
                raw, _ = wb.page_data(prepared/(key+".png"), row["whitebox_sha256"])
                (stage/(key+".png")).write_bytes(raw)
                contract_data = read_file(prepared/"contracts"/(key+".json"))
                require(wb.sha(contract_data) == row["contract_sha256"], "changed contract")
                job = dict(version=VERSION, id=key, whitebox=key+".png", camera=row["camera"],
                           whitebox_sha256=row["whitebox_sha256"], contract_sha256=row["contract_sha256"],
                           prompt=prompt(parse(contract_data)), references=[files["__studio"]])
                write(stage/(key+".json"), job)
                items[key] = dict(row, job_sha256=wb.sha(read_file(stage/(key+".json"))),
                                  passes=files, geometry=metrics, frozen_job_sha256=row["job_sha256"])
        require(items.keys() == frozen.keys() and wb.sha(read_file(tool)) == tool_sha, "renderer changed")
        write(stage/"studio.json", dict(version=VERSION, prepared_sha256=prepared_sha, tool_sha256=tool_sha,
              review_sha256=wb.sha(data), rows=[items[k] for k in frozen],
              mode="independent_trial_without_acceptance"))
        sha = wb.sha(read_file(stage/"studio.json"))
        stage.rename(out)
    return sha


def jobs(folder, sha, for_dispatch=False):
    data = read_file(folder/"studio.json")
    require(wb.sha(data) == sha, "studio batch changed")
    batch = parse(data)
    require(batch["version"] == VERSION, "not a studio trial")
    result = {}
    for key, row in wb.index(batch["rows"]).items():
        require(key.isascii() and key.replace("-", "").isalnum() and key.startswith(row["room"]+"-V"),
                "invalid shot name")
        data = read_file(folder/(key+".json"))
        job = parse(data)
        require(wb.sha(data) == row["job_sha256"] and job["version"] == VERSION and job["id"] == key and
                row["camera"] == job["camera"] and job["whitebox"] == key+".png" and
                row["whitebox_sha256"] == job["whitebox_sha256"] == wb.sha(read_file(folder/job["whitebox"])),
                "changed studio job")
        require(set(row["passes"]) == set(CHANNELS) and job["references"] == [row["passes"]["__studio"]],
                "changed reference list")
        for suffix, item in row["passes"].items():
            require(item["file"] == key+suffix+".png" and
                    wb.sha(read_file(folder/item["file"])) == item["sha256"], "changed studio reference")
        result[key] = row, job
    if "scene_sha256" in batch:
        from finish_scene import check_schedule
        scene = check_schedule(folder, batch, result)
        if for_dispatch:
            require(all(collection.can_send(f["collection"]["assets"]) for f in scene["floors"]
                        if "collection" in f), "local asset not cleared for ImageGen reference")
    return result


def dispatch(folder, sha, shot):
    """Only the explicitly selected shot. No correction, retry or fallback."""
    current = jobs(folder, sha, for_dispatch=True)
    require(shot in current, "shot outside trial")
    row, job = current[shot]
    # Receipts and comparisons are verified as a complete frozen batch.
    require(all(r.get("scene_ready", True) for r, _ in current.values()), "scene needs review")
    for suffix in ("-claim.json", "-events.jsonl", "-receipt.json", "-result.png"):
        p = folder/(shot+suffix)
        require(not p.exists() and not p.is_symlink(), "trial already started")
    return codex_image.generate(folder, row, job, references=job["references"])


def check_original(folder, key, expected):
    events = [parse(line) for line in read_file(folder/(key+"-events.jsonl")).splitlines()]
    root = Path(os.environ.get("CODEX_HOME") or Path.home()/".codex")/"generated_images"
    original = codex_image.locate(root, events)
    require(wb.sha(read_file(original)) == expected, "trial differs from original native image")
    try:
        material._read_png(original, None)
    except (OSError, SyntaxError) as exc:
        raise ValueError("invalid native PNG") from exc


def verify(folder, sha):
    seen, sessions, results = set(), set(), []
    for key, (row, job) in jobs(folder, sha).items():
        receipt = parse(read_file(folder/(key+"-receipt.json")))
        require(receipt["id"] == key and receipt["state"] == "generated" and
                receipt["engine"] == "codex-imagegen" and receipt["file"] == key+"-result.png" and
                receipt["references"] == job["references"] and receipt["job_sha256"] == row["job_sha256"] and
                receipt["whitebox_sha256"] == row["whitebox_sha256"], "incorrect native receipt")
        codex_image.verify(folder, row, receipt)
        check_original(folder, key, receipt["output_sha256"])
        _, size = wb.page_data(folder/receipt["file"], receipt["output_sha256"])
        require(size == [receipt["width"], receipt["height"]] and receipt["output_sha256"] not in seen and
                receipt["output_sha256"] not in {row["whitebox_sha256"], job["references"][0]["sha256"]} and
                receipt["thread"] not in sessions, "duplicate or unbound candidate")
        seen.add(receipt["output_sha256"])
        sessions.add(receipt["thread"])
        results.append(dict(shot=key, sha256=receipt["output_sha256"], size=size,
                            aspect_match=size[0]*material.SIZE[1] == size[1]*material.SIZE[0]))
    return results


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    cmds = parser.add_subparsers(dest="action", required=True)
    audit = cmds.add_parser("inspect")
    audit.add_argument("source")
    audit.add_argument("review_sha")
    audit.add_argument("--semantic-tool")
    prep = cmds.add_parser("prepare")
    for name in ("source", "prepared", "prepared_sha", "tool", "out"):
        prep.add_argument(name)
    prep.add_argument("--scene-semantic-tool")
    collection.arguments(prep)
    for action in ("codex", "verify"):
        execute = cmds.add_parser(action)
        execute.add_argument("folder", type=Path)
        execute.add_argument("sha")
        if action == "codex":
            execute.add_argument("--execute-shot", dest="shot", required=True)
    args = vars(parser.parse_args())
    action = args.pop("action")
    if action == "prepare":
        print(prepare(**args))
    elif action == "inspect":
        print(wb.encode(inspect(**args)).decode())
    else:
        print(wb.encode(dispatch(**args) if action == "codex" else verify(**args)).decode())
