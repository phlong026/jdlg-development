"""Offline scene reconstruction shared by the full archive and selected Studio batches."""
import argparse
from collections import Counter
from pathlib import Path
import subprocess
import tempfile

import finish_control as control
import finish_material as material
import finish_route
import finish_studio as studio
import finish_surface
from harness import parse, require, write
from order_review import read_file
import scene_layout
import scene_reframe
import finish_collection as collection
import whitebox as wb

VERSION = "floor-scene-v1"
DECOR = {"diffuser": "浅琥珀玻璃小圆瓶香薰，黑色瓶颈、五根浅色藤枝",
         "soap": "白瓷椭圆皂碟上放一块米色香皂", "books": "叠放两本书，下方雾蓝、上方米色",
         "vase": "一只收口圆腹暖白瓷花瓶，细金边，三支短茎奶白色干花",
         "lamp": "米白亚麻锥形灯罩、细香槟金灯杆与圆木底座的台灯",
         "pencils": "米灰圆柱笔筒与三支深灰铅笔", "fruit": "浅橡木圆果盘与三颗金黄色水果"}
ASSETS = {"lounge_chair": "浅木骨架米色软包弧背休闲椅，带扶手", "ottoman": "同款米色布艺软包脚凳"}


def material_prompt(visible):
    """Only add finish cues for identifiable instances in this projection."""
    counts = Counter(c["kind"] for c in visible if c["scope"] == "identifiable" and c["box"])
    lines = ["以第二张彩图为待精修底片，第一张灰阶图核对轮廓。保持满幅原图，门窗边线和家具接地点逐一对应。"
             "只深化已有表面。光线柔和通透，局部有明暗层次，阴影随接触距离自然变软。"]
    if counts["fridge"]:
        lines.append(f"保持可辨认的 {counts['fridge']} 台独立嵌入式冰箱，分别有通高面板与纤细竖向暗拉手，"
                     "按已有轮廓区分各台，保留踢脚收口，不能合为一面墙。")
    if counts["chair"]:
        lines.append("座椅的弧面织物保留柔软厚度和细密包边，靠背弯曲方向和斜向摆放忠于投影，保留局部露出的椅腿。")
    if counts["desk"] or counts["table"]:
        lines.append("木桌面有真实的端面木纹、抛光倒角与下缘细阴缝，保留原有桌腿截面、支撑方式与桌上物摆位。")
    if counts["basin"] or counts["sink"]:
        lines.append("洁具与龙头按图表现清晰薄壁、真实内腔、细微釉面反射和金属拉丝方向，出水口有精细收边。")
    if counts["bed"]:
        lines.append("床品按投影搭配同色系床单、压线与密实织物，枕头和盖毯有自然重力褶皱。床头灯按图中实际数量保留。")
    return lines


def decor_prompt(items, basin=False, palette=None):
    labels = DECOR
    if palette:
        labels = dict(DECOR, books="两本叠放的书，沿用图中织物点色与暖白", fruit="原木果盘与三颗金黄色水果")
    lines = ["本镜只保留以下三维投影可见的软装。按白模固定数量、朝向和落点，其他镜头出现的物品不可移入。"]
    if basin:
        lines.append("台盆及龙头如入镜，沿用同一款方形短嘴香槟金龙头。台面小件与龙头的左右关系以投影为准。")
    for item in items:
        box = ",".join(str(round(x, 1)) for x in item["box"])
        lines.append(f"{labels.get(item['kind'], item['kind'])} [{box}] 保持画边裁切与遮挡")
    lines.append("禁止新增或移动任何陈设、灯具、门扇、玻璃隔断和家具。输出单张照片，无人、无字、无边框、无拼图、无水印。")
    return lines


def _box(image, index):
    a, b, c, d = material.select_ids(image, [index]).getbbox()
    return [100*a/image.width, 100*b/image.height, 100*c/image.width, 100*d/image.height]


def visibility(support, result, decor, required):
    """Measure occlusion with and without accessories on exactly the same poses."""
    require(support.size == result.size, "different support frame")
    before, after = (Counter(i.getdata()) for i in (support, result))
    ids = {d["index"] for d in decor}
    require(len(ids) == len(decor) and not ids.intersection(before) and
            all(0 < i <= 65535 for i in ids), "invalid decoration identity")
    if ids:
        require(all(a == b or b in ids for a, b in zip(support.getdata(), result.getdata())),
                "non-decorative surface moved")
    else:
        require(support.tobytes() == result.tobytes(), "geometry changed without decoration")
    subjects = [dict(index=i, before=before[i], visible=after[i]) for i in sorted(required)]
    present = [dict(index=d["index"], host=d["host"], kind=d["kind"],
                    pixels=after[d["index"]], box=_box(result, d["index"]))
               for d in decor if after[d["index"]]]
    return dict(subjects=subjects, decorations=present,
                lost=[i for i in required if not after[i]],
                obscured=[i for i in required if before[i] and after[i] < before[i]*.8])


def assess_subjects(evidence, surfaces, original, kinds, area):
    """Use the joint photography thresholds on the final detailed silhouette."""
    insufficient = []
    for item in evidence["subjects"]:
        i = item["index"]
        s = surfaces[i]
        n = item["visible"]
        isolated = s.get("isolated_pixels", 0)
        ratio = n / isolated if isolated else 0.
        require(sum(s["parts"].values()) == n and n <= isolated, "invalid subject silhouette")
        scope = finish_surface.scope(kinds[i], s) if n else "unobservable"
        ok = n / area >= .0015 and s["in_frame"] >= .88 and ratio >= .60 and scope == "identifiable"
        item.update(original=original.get(i, 0), isolated=isolated, unoccluded=ratio,
                    in_frame=s["in_frame"], scope=scope, sufficient=ok)
        if not ok:
            insufficient.append(i)
    evidence.update(insufficient=insufficient,
                    primary=any(s["visible"] >= .02*area for s in evidence["subjects"]))


def _record(path):
    return dict(file=path.name, sha256=wb.sha(read_file(path)))


def sheet_binding(requests, batch, manifest):
    if "plan_pages" not in batch:
        return "legacy_manifest"
    require(batch["plan_pages"] == {fid: manifest[fid+".png"] for fid in requests}, "floor plan changed")
    return "frozen_pages"


def check_schedule(folder, batch, jobs):
    raw = read_file(folder/"scene.json")
    require(wb.sha(raw) == batch["scene_sha256"], "scene report changed")
    data = parse(raw)
    require(data["version"] == VERSION and data.get("prepared_sha256") and
            data["prepared_sha256"] == batch["prepared_sha256"] and
            data["review_sha256"] == batch["review_sha256"] and
            data["tool_sha256"] == batch["tool_sha256"], "wrong source for scene")
    views = wb.index(data["views"])
    require(jobs.keys() == views.keys(), "scene inventory changed")
    for key, (row, job) in jobs.items():
        view = views[key]
        require(view["camera"] == row["camera"] and view["whitebox_sha256"] == row["whitebox_sha256"]
                and view["source_whitebox_sha256"] == row["source_whitebox_sha256"]
                and view["contract_sha256"] == row["contract_sha256"] == job["contract_sha256"]
                and view["ready"] == row["scene_ready"] == (not view["review"])
                and view["passes"] == row["passes"]
                and view["job_sha256"] == row["job_sha256"]
                and view["support"] == _record(folder/(key+"__scene_support.png")), "changed scene view")
    return data


def _shot_contract(old, surfaces, req, poses, image, decorations):
    # A new projection can reveal an entire appliance that the original
    # contract omitted. Never retain a removed partition or a stale box.
    seen = Counter(image.getdata())
    meta = control.physical_finishes(req["components"])
    dining = {room for part in req["components"] if part["kind"] == "table" for room in part.get("rooms", [])}
    required = old["required_ids"]
    visible = []
    for v in req["components"]:
        cid, i = v["id"], v["index"]
        pixels = seen.get(i, 0)
        if i <= 0 or not pixels or v["kind"] == "wall":
            continue
        if cid not in required and v["kind"] not in finish_surface.OPENINGS and pixels < control.MIN_VISIBLE*image.width*image.height:
            continue
        item = dict(id=cid, kind=v["kind"], finish=meta[cid]["finish"],
                    scope=finish_surface.scope(v["kind"], surfaces[i]), box=_box(image, i))
        if pixels < control.MIN_VISIBLE*image.width*image.height:
            item["scope"] = "fragment"
        if v["kind"] == "chair" and not dining.intersection(v.get("rooms", [])):
            item["finish"] = item["finish"].replace("餐椅", "座椅")
        if i in poses:
            pose = poses[i]
            item["display_name"] = {"lounge_chair": "休闲椅", "ottoman": "脚凳"}.get(pose["asset"])
            item["finish"] = ASSETS.get(pose["asset"], item["finish"]) + "，按图中角度摆放，不可转正"
        visible.append(item)

    return dict(old, components=visible, decorations=decorations)


def panel_conflict(projection, visible):
    expected = projection["front_without_blocker"]
    return projection["front_before"] > 0 or (expected >= 100 and visible < max(100, .8*expected))


def unresolved_screen(screens, before, after):
    visible = before | after
    return any(item["action"] == "review" and (item["blocker"] in visible or
               set(item["fixtures"]).intersection(visible)) for item in screens)


def upstream_review(entry):
    review = []
    if not entry["planned"] or not entry["joint_ok"]:
        review.append("upstream_view")
    if entry["unresolved_edges"]:
        review.append("unresolved_edges")
    return review


def _stage_view(tmp, stage, request, selection, original, framed, ledger):
    key = framed["id"]
    entry, targets, pair = selection[key]
    def image(suffix):
        return material._read_png(tmp/(key+"__"+suffix+".png"))

    support = image("scene_support").convert("I")
    ids = image("studio_instance").convert("I")
    indices = {p["index"]: p["kind"] for p in request["components"] if p["index"] > 0}
    accessories = ledger["decorations"]
    decor_ids = {a["index"] for a in accessories}
    require(not decor_ids.intersection(indices) and all(a["host"] in indices for a in accessories),
            "decoration collision or missing support")
    required = [t["index"] for t in targets]
    evidence = visibility(support, ids, accessories, required)
    baseline = {v["index"]: v["pixels"] for v in original["visible"]}
    surfaces = {int(i): s for i, s in framed["scene"]["surfaces"].items()}
    after = Counter(ids.getdata())
    require(all(sum(surfaces.get(i, {}).get("parts", {}).values()) == after[i] for i in indices),
            "final surface does not match instance channel")
    assess_subjects(evidence, surfaces, baseline, indices, ids.width*ids.height)
    for i in required:
        scene_reframe.check_blockers(surfaces[i], i)
    metrics = studio.geometry_check(image("instance"), image("depth"), ids, image("studio_depth"),
                                    indices, required, decor_ids, diagnostic=True)
    require(all(metrics[k] == framed["studio"][k] for k in ("changed_instance_pixels", "changed_depth_pixels")),
            "inconsistent refined geometry")
    # Re-check the full composed scene; isolated changes can interact.
    parts = {p["index"]: p["id"] for p in request["components"] if p["index"] > 0}
    front = {parts[i]: s["parts"].get("front", 0) for i, s in surfaces.items()
             if indices[i] in finish_surface.PANELS | {"appliance"}}
    review = upstream_review(entry)
    if framed["scene"]["background_pixels"] > .30*ids.width*ids.height:
        review.append("background")
    for hit in ledger["probes"]:
        if hit["blocker"] in ledger["suppressed"]:
            projection = next(p for p in hit["projections"] if p["shot"] == key)
            # Edge bevels reduce front area. Never accept a vanishing panel.
            if panel_conflict(projection, front.get(hit["fixture"], 0)):
                review.append("panel_obscured")
    if (evidence["insufficient"] or not evidence["primary"] or evidence["obscured"] or
            any(not item["overlap"] for item in metrics["subjects"].values())):
        review.append("subject_visibility")
    visible_before = {v["id"] for v in original["visible"]}
    visible_after = {parts[i] for i in surfaces if after[i]}
    if unresolved_screen(ledger["screens"], visible_before, visible_after):
        review.append("ambiguous_partition")
    require(not set(ledger["suppressed"]).intersection(visible_after),
            "reclassified partition is still visible")
    before = Counter(support.getdata())
    if any(p["status"] == "review" and (baseline.get(p["index"]) or after[p["index"]]) for p in ledger["poses"]):
        review.append("pose_conflict")
    if any(after[i] < .8*max(before[i], baseline.get(i, 0))
           for i in indices if indices[i] in finish_surface.OPENINGS):
        review.append("opening_obscured")
    for name in ("scene_clay", "scene_support", "studio", "studio_instance", "studio_depth"):
        dest = key+(".png" if name == "scene_clay" else "__"+name+".png")
        (tmp/(key+"__"+name+".png")).rename(stage/dest)
    passes = {s: _record(stage/(key+s+".png")) for s in studio.CHANNELS}
    entry.update(whitebox_sha256=wb.sha(read_file(stage/(key+".png"))), passes=passes,
                 support=_record(stage/(key+"__scene_support.png")), geometry=dict(framed["studio"], **metrics),
                 front_pixels=front, surfaces=surfaces, review=review,
                 background=framed["scene"]["background_pixels"]/(ids.width*ids.height), **evidence)
    if pair is None:
        entry["ready"] = False
        return
    row, old = pair
    poses = {p["index"]: p for p in ledger["poses"] if p["status"] == "apply"}
    contract = _shot_contract(old, surfaces, request, poses, ids, entry["decorations"])
    if "collection" in ledger:
        design = ledger["collection"]
        by_id = {a["id"]: a["index"] for a in design["assets"]}
        by_id.update({a["id"]: a["index"] for a in request["components"] if a["kind"] in finish_surface.PANELS})
        for item in contract["components"]:
            index = by_id.get(item["id"])
            if index and collection.partial_asset(surfaces[index], item["kind"]):
                item["scope"] = "fragment"
        projected = collection.for_view(contract["components"], design["assets"])
        contract["collection"] = dict(design, assets=projected)
        entry["visible_assets"] = [a["index"] for a in projected]
    shown = {x["id"] for x in contract["components"] if x["scope"] == "identifiable"}
    if not set(old["required_ids"]) <= shown:
        review.append("required_surface")
    entry.update(ready=not review, contract_sha256=row["contract_sha256"])
    job = dict(version=studio.VERSION, id=key, whitebox=key+".png", camera=row["camera"],
               whitebox_sha256=entry["whitebox_sha256"], contract_sha256=row["contract_sha256"],
               prompt=studio.prompt(contract), references=[passes["__studio"]])
    write(stage/(key+".json"), job)
    entry["job_sha256"] = wb.sha(read_file(stage/(key+".json")))
    return dict(row, job_sha256=entry["job_sha256"], passes=passes, scene_ready=entry["ready"],
                source_whitebox_sha256=row["whitebox_sha256"], whitebox_sha256=entry["whitebox_sha256"],
                frozen_job_sha256=row["job_sha256"], geometry=entry["geometry"])


def _floor(source, floor, req, manifest, selection, rows, semantic, renderer, stage, design=None):
    from scene_orientation import orientations
    fid = floor["id"]
    page = floor["page"]
    require(page == fid+".png", "unexpected sheet")
    path = source/page
    _, size = wb.page_data(path, manifest[page])
    require(size == floor["size"], "unregistered plan")
    plan = material._read_png(path, tuple(size)).convert("L")
    hits = studio.screen_conflicts([floor])
    reqs = {fid: req}
    if hits:
        # A different selected room must not change the building on this floor.
        cameras = [dict(id=k, camera=s["camera"]) for rid in floor["rooms"]
                   for k, s, _ in finish_route.views(rows[rid])]
        studio.probe_screens({fid: dict(req, shots=cameras)}, hits, semantic)
    screens = scene_layout.classify_screens(floor, hits, plan)
    poses = scene_layout.check_poses(floor, orientations(floor, path))
    transforms = [{k: p[k] for k in ("index", "degrees", "width", "depth", "asset")}
                  for p in poses if p["status"] == "apply"]
    original = control._run_semantics(semantic, reqs)
    mesh = read_file(Path(req["obj"]))
    source_sha = manifest[fid+"-floor.obj"]
    require(source_sha == wb.sha(mesh), "unbound floor mesh")
    suppressed = [s["blocker"] for s in screens if s["action"] == "panel_edge"]
    parts = wb.index(floor["components"])
    for blocker in suppressed:
        mesh = studio._without_screen(mesh, parts[blocker])
    ledger = dict(id=fid, source_sha256=source_sha, derived_sha256=wb.sha(mesh), page_sha256=manifest[page],
                  screens=screens, probes=hits, suppressed=suppressed, poses=poses)
    jobs = {}
    with tempfile.TemporaryDirectory(dir=stage) as root:
        obj = Path(root)/"derived.obj"
        obj.write_bytes(mesh)
        task = dict(req, obj=str(obj))
        request = control._material_request(task, floor, rows)
        for shot in request["shots"]:
            shot["subjects"] = [t["index"] for t in selection[shot["id"]][1]]
        request.update(studio=True, scene=dict(poses=transforms, decorate=True))
        if design:
            records, bindings = collection.schedule(floor, rows, transforms, design["products"])
            assets = {a["index"] for a in records}
            projections = [c["index"] for c in floor["components"] if c["index"] > 0
                           and (c["index"] in assets or c["kind"] in finish_surface.PANELS)]
            # In a frozen selection also measure non-target assets before
            # describing them. Unmeasured instances stay fragments.
            for shot in request["shots"]:
                if selection[shot["id"]][2] is not None:
                    extra = [index for index in projections if index not in shot["subjects"]]
                    shot["subjects"].extend(extra[:max(0, 64-len(shot["subjects"]))])
            request["scene"].update(assets=bindings, palette=design["palette"])
            ledger["collection"] = dict(assets=records, palette=design["palette"],
                                        catalog_sha256=design["catalog_sha256"])
        tmp = Path(root)/"channels"
        tmp.mkdir()
        run = subprocess.run([str(renderer), "-out-dir", str(tmp)], input=wb.encode(request),
                             capture_output=True, timeout=180*len(task["shots"]))
        require(run.returncode == 0, "scene render failed " + run.stderr.decode(errors="replace")[:300])
        frames = parse(run.stdout)
        require([r["id"] for r in frames] == [s["id"] for s in task["shots"]], "scene coverage changed")
        ledger["decorations"] = frames[0]["scene"]["decorations"] or []
        if design:
            colors = frames[0]["scene"]["colors"]
            require(colors.keys() == collection.ROLES.keys() and
                    all(f["scene"]["colors"] == colors for f in frames), "inconsistent studio palette")
            ledger["collection"]["colors"] = colors
        for frame in frames:
            key = frame["id"]
            require((frame["scene"]["decorations"] or []) == ledger["decorations"], "different floor dressing")
            row = _stage_view(tmp, stage, request, selection, original[key], frame, ledger)
            if row:
                jobs[key] = row
            view = selection[key][0]
            if scene_reframe.needs_reframe(view, frozen=row is not None):
                view["reframe"] = scene_reframe.propose(view, floor, request, ledger, renderer, stage, req, semantic)
    require(wb.sha(read_file(path)) == manifest[page] and wb.sha(read_file(Path(req["obj"]))) == source_sha,
            "source changed during reconstruction")
    return ledger, jobs


def build(source, review_sha, semantic, renderer, out, prepared=None, prepared_sha=None,
          palette=None, catalog=None, catalog_sha=None):
    """Reconstruct every stored view for diagnosis or a previously frozen selection."""
    source, semantic, renderer, out = map(Path, (source, semantic, renderer, out))
    semantic, renderer = semantic.resolve(), renderer.resolve()
    require(bool(prepared) == bool(prepared_sha), "supply a complete selection")
    protected = [source] + ([prepared] if prepared else [])
    require(not out.exists() and not out.is_symlink() and out.parent.is_dir() and
            not any(p.resolve() in out.resolve().parents for p in protected), "new independent scene folder required")
    data = read_file(source/"report.json")
    require(wb.sha(data) == review_sha, "wrong joint report")
    report = parse(data)
    rows = wb.index(report["rows"])
    require(report["version"] == "joint-v1" and report["policy"] == wb.POLICY and
            all(r.isascii() and r.isalnum() for r in rows), "unsupported joint review")
    frozen = {row["id"]: row for row, job in control.jobs(prepared, prepared_sha)} if prepared else {}
    selected = {row["room"] for row in frozen.values()} if prepared else set(rows)
    requests, mapping, manifest = control._semantic_rows(source, report, [k for k in rows if k in selected])
    require(manifest["report.json"] == review_sha, "unbound joint report")
    binding = "diagnostic_manifest"
    style = ""
    if prepared:
        batch = parse(read_file(prepared/"batch.json"))
        style = batch["style"]
        binding = sheet_binding(requests, batch, manifest)
        require(batch["review_sha256"] == review_sha and mapping.keys() == frozen.keys()
                and batch.get("material_tool_sha256"), "incompatible selection")
        studio.check_meshes(requests, batch, manifest)
    require(palette or not (catalog or catalog_sha), "catalog requires a palette")
    design = None
    if palette:
        products = collection.load(catalog, catalog_sha)
        design = dict(palette=collection.choose(palette, style), products=products,
                      catalog_sha256=catalog_sha or wb.sha(wb.encode(products)))
    selections = {}
    for f in report["floors"]:
        if f["id"] not in requests:
            continue
        req = requests[f["id"]]
        req["shots"] = []
        for rid in f["rooms"]:
            if rid not in selected:
                continue
            row = rows[rid]
            joint_ok = finish_route.valid_room(row)
            if prepared:
                control.draw.eligible(row)
            for key, camera, planned in finish_route.views(row):
                if prepared and key not in frozen:
                    continue
                name = key+".png"
                _, size = wb.page_data(source/name, manifest[name])
                require(tuple(size) == material.SIZE and key not in selections, "wrong or duplicate source camera")
                shot = dict(id=key, camera=camera["camera"])
                req["shots"].append(shot)
                pair = None
                if prepared:
                    contract = parse(read_file(prepared/"contracts"/(key+".json")))
                    studio.validate_view(frozen[key], shot, contract, manifest)
                    pair = (frozen[key], contract)
                view = dict(shot, room=rid, floor=f["id"], planned=planned, joint_ok=joint_ok,
                            source=camera.get("source",rid), portal=camera.get("portal"),
                            unresolved_edges=row["unresolved_edges"],
                            source_whitebox_sha256=manifest[name])
                selections[key] = (view, camera["quality"]["targets"], pair)
    require(selections and (not prepared or selections.keys() == frozen.keys()), "missing scene camera")
    tools = [wb.sha(read_file(path)) for path in (semantic, renderer)]
    ledgers, jobs = [], {}
    with tempfile.TemporaryDirectory(dir=out.parent) as root:
        stage = Path(root)/"scene"
        stage.mkdir(mode=0o700)
        for floor in report["floors"]:
            if floor["id"] in requests:
                ledger, generated = _floor(source, floor, requests[floor["id"]], manifest,
                                           selections, rows, semantic, renderer, stage, design)
                ledgers.append(ledger)
                jobs.update(generated)
        require(jobs.keys() == frozen.keys() and tools == [wb.sha(read_file(p)) for p in (semantic, renderer)]
                and read_file(source/"report.json") == data, "scene inputs changed")
        if prepared:
            control.jobs(prepared, prepared_sha)
        views = [v[0] for v in selections.values()]
        summary = dict(floors=len(ledgers), rooms=len(selected), views=len(views),
                       suppressed=sum(len(f["suppressed"]) for f in ledgers),
                       poses=sum(p["status"] == "apply" for f in ledgers for p in f["poses"]),
                       decorations=sum(len(f["decorations"]) for f in ledgers),
                       targets=sum(len(v["subjects"]) for v in views),
                       missing=sum(len(v["lost"]) for v in views),
                       obscured=sum(len(v["obscured"]) for v in views),
                       insufficient=sum(len(v["insufficient"]) for v in views),
                       needs_review=sum(bool(v["review"]) for v in views),
                       rooms_needing_review=len({v["room"] for v in views if v["review"]}),
                       verified_alternatives=sum(v.get("reframe", {}).get("status") == "verified_alternative"
                                                 for v in views),
                       ready=sum(v["ready"] for v in views))
        write(stage/"scene.json", dict(version=VERSION, review_sha256=review_sha, prepared_sha256=prepared_sha,
              semantic_tool_sha256=tools[0], tool_sha256=tools[1], floors=ledgers, views=views, summary=summary,
              page_binding=binding, diagnostic_only=not bool(prepared), imagegen_calls=0, acceptance_receipts=0))
        result = wb.sha(read_file(stage/"scene.json"))
        if prepared:
            write(stage/"studio.json", dict(version=studio.VERSION, review_sha256=review_sha,
                  prepared_sha256=prepared_sha, tool_sha256=tools[1], scene_sha256=result,
                  rows=[jobs[k] for k in frozen], mode="derived_scene_without_acceptance"))
            result = wb.sha(read_file(stage/"studio.json"))
            studio.jobs(stage, result)
        stage.rename(out)
    return result


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for arg in ("source", "review_sha", "semantic", "renderer", "out"):
        parser.add_argument(arg)
    collection.arguments(parser)
    print(build(**vars(parser.parse_args())))
