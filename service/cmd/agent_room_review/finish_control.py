"""Freeze semantic finish contracts for reviewed whitebox shots and run native ImageGen."""
import argparse
from copy import deepcopy
import json
from pathlib import Path
import subprocess
import tempfile

from harness import parse, require, write
import codex_image
import finish_material as material
import finish_surface as surfaces
import joint
from order_review import read_file
import whitebox as wb
import whitebox_draw as draw


MIN_VISIBLE = 0.001
CATEGORIES = {
    "wall": "solid_envelope", "window": "exterior_window", "door": "doorway",
    "virtual": "interior_open_boundary", "open_boundary": "interior_open_boundary",
    "partition": "interior_partition", "column": "structure",
    "cabinet": "built_in", "wardrobe": "built_in", "counter": "built_in", "island": "built_in",
    "fridge": "appliance", "washer": "appliance", "dryer": "appliance",
    "sink": "fixture", "cooktop": "fixture", "basin": "fixture", "toilet": "fixture", "shower": "fixture",
    "table": "furniture", "chair": "furniture", "desk": "furniture", "bed": "furniture",
    "bench": "furniture", "sofa": "furniture", "elliptical": "furniture", "treadmill": "furniture",
    "unknown": "unresolved",
}
SALIENT = ("bed", "sofa", "wardrobe", "bench", "desk", "table", "chair", "island",
           "fridge", "washer", "dryer", "sink", "cooktop", "basin", "toilet", "shower",
           "cabinet", "counter", "elliptical", "treadmill")


def _finish_table():
    return {
        "floor_common_oak": ("浅橡木地板，天然木纹，暖中性色", "floor"),
        "floor_bedroom_oak": ("浅橡木地板，天然木纹，暖中性色", "floor"),
        "floor_wet_stone": ("浅米色哑光防滑大板砖，细窄整齐砖缝", "floor"),
        "ceiling_ivory": ("暖象牙白平顶，无额外吊顶和灯槽", "ceiling"),
        "wall_ivory": ("暖象牙白细腻哑光矿物涂料，墙顶同色", "wall"),
        "wall_wet_stone": ("浅米色大板哑光石材墙砖，细窄整齐砖缝", "wall"),
        "partition_ivory": ("暖象牙白哑光隔墙，与墙面同材质", "partition"),
        "partition_oak": ("浅橡木竖向细格栅隔断，配细窄香槟色金属收边", "partition"),
        "open_interior": ("室内连续空间或开放边界，沿用相邻室内墙地顶；不得出现窗框、玻璃、窗台、窗帘、天空、树影或室外景物", "open"),
        "window_champagne": ("细窄深香槟色金属窗框、透明玻璃；仅此类构件允许表现外窗和柔焦树影", "window"),
        "door_oak": ("浅橡木门套和门框，按白模开口状态表现，不新增门扇或玻璃隔断", "door"),
        "cabinet_oak": ("天然浅橡木清漆平板柜门，细窄分缝，统一简洁拉手或无明装拉手", "cabinet"),
        "counter_quartz_oak": ("米白石英石台面，下柜为天然浅橡木清漆", "counter"),
        "island_quartz_oak": ("米白石英石台面，浅橡木柜体，体积和位置按白模", "island"),
        "fridge_integrated_oak": ("浅橡木嵌入式高柜面板；每个独立冰箱构件分别保留，不增加或合并单元", "fridge"),
        "sink_champagne": ("拉丝香槟金金属水槽和同色龙头", "sink"),
        "cooktop_black_glass": ("黑色玻璃灶面，简洁金属包边", "cooktop"),
        "basin_vessel_oak": ("白色矩形薄边台上盆，悬浮浅橡木双抽柜，拉丝香槟金单柄龙头", "basin"),
        "toilet_ceramic": ("白色陶瓷坐便器，外形和朝向按白模", "toilet"),
        "shower_champagne": ("拉丝香槟金花洒、阀件和软管，固定在白模所示位置", "shower"),
        "table_round_oak": ("圆形浅橡木餐桌，天然木纹，简洁桌腿", "table"),
        "chair_oak_linen": ("浅橡木框架餐椅，米色布艺坐垫和靠背", "chair"),
        "desk_oak": ("天然浅橡木书桌，简洁桌面和桌腿", "desk"),
        "bed_linen_blue": ("奶油白棉麻床品，柔和雾蓝盖毯，床头和床体按白模", "bed"),
        "bench_oak_linen": ("浅橡木长凳，米色布艺软垫", "bench"),
        "sofa_beige_linen": ("米色棉麻布艺沙发，浅橡木细节", "sofa"),
        "washer_white": ("白色或浅香槟色滚筒洗衣机，圆形前开门，独立单元", "washer"),
        "dryer_white": ("白色或浅香槟色滚筒烘干机，圆形前开门，独立单元", "dryer"),
        "fitness_charcoal": ("深灰哑光健身器材，细窄金属点缀，按白模轮廓", "elliptical"),
        "unknown_neutral": ("中性哑光表面，保持白模轮廓，不猜测用途或新增构造", "unknown"),
        "generic_oak": ("浅橡木与米白材质，按白模轮廓", "generic"),
    }


def _finish_for(kind, wet=False, bedroom=False):
    if kind == "wall":
        return "wall_wet_stone" if wet else "wall_ivory"
    if kind == "partition":
        return "partition_oak" if wet else "partition_ivory"
    if kind in ("column",):
        return "wall_wet_stone" if wet else "wall_ivory"
    if kind == "virtual" or kind == "open_boundary":
        return "open_interior"
    return {
        "window": "window_champagne", "door": "door_oak",
        "cabinet": "cabinet_oak", "wardrobe": "cabinet_oak", "counter": "counter_quartz_oak",
        "island": "island_quartz_oak", "fridge": "fridge_integrated_oak",
        "sink": "sink_champagne", "cooktop": "cooktop_black_glass",
        "basin": "basin_vessel_oak", "toilet": "toilet_ceramic", "shower": "shower_champagne",
        "table": "table_round_oak", "chair": "chair_oak_linen", "desk": "desk_oak",
        "bed": "bed_linen_blue", "bench": "bench_oak_linen", "sofa": "sofa_beige_linen",
        "washer": "washer_white", "dryer": "dryer_white",
        "elliptical": "fitness_charcoal", "treadmill": "fitness_charcoal",
        "unknown": "unknown_neutral",
    }.get(kind, "generic_oak")


def _floor_finish(wet, bedroom):
    if wet:
        return "floor_wet_stone"
    if bedroom:
        return "floor_bedroom_oak"
    return "floor_common_oak"


def _floor_context(components, rid):
    kinds = {c["kind"] for c in components if rid in c.get("rooms", [])}
    return bool(kinds & {"basin", "toilet", "shower"}), "bed" in kinds


def _clean_components(components):
    return [{k: c[k] for k in ("id", "kind", "rooms", "index", "a", "b", "back") if k in c} for c in components]


def physical_finishes(components):
    """A shared physical object keeps its owner finish in every camera."""
    wet = {rid for c in components if c["kind"] in ("basin", "toilet", "shower")
           for rid in c.get("rooms", [])}
    table = _finish_table()
    lookup = {}
    for c in components:
        kind = c["kind"]
        finish_id = _finish_for(kind, bool(wet.intersection(c.get("rooms", []))))
        lookup[c["id"]] = dict(finish_id=finish_id, finish=table[finish_id][0], kind=kind,
                               category=CATEGORIES.get(kind, "other"))
    return lookup


def _semantic_rows(source, report, selected):
    manifest = parse(read_file(source/"manifest.json"))
    rows = wb.index(report["rows"])
    floors = {rid: f for f in report["floors"] for rid in f["rooms"]}
    requests, shot_floor = {}, {}
    for rid in selected:
        row = rows[rid]
        floor = floors[rid]
        fid = floor["id"]
        if fid not in requests:
            name = fid+"-floor.obj"
            require(fid.isascii() and fid.isalnum() and floor["obj"] == name and
                    manifest.get(name) == wb.sha(read_file(source/name)), "floor mesh changed")
            requests[fid] = dict(obj=str((source/name).resolve()), scale=floor["scale"],
                                 components=_clean_components(floor["components"]), shots=[])
        for i, group in enumerate(row["joint"], 1):
            for j, shot in enumerate(group["shots"], 1):
                key = f"{rid}-V{i}-J{j}"
                joint.check_source(floor, rid, shot)
                requests[fid]["shots"].append(dict(id=key, camera=shot["camera"]))
                shot_floor[key] = (fid, rid)
    result = {}
    for fid, req in requests.items():
        result[fid] = req
    return result, shot_floor, manifest


def _run_semantics(tool, requests, mask_dir=None):
    out = {}
    for fid, req in requests.items():
        if not req["shots"]:
            continue
        cmd = [str(tool)]
        if mask_dir is not None:
            cmd.extend(["-mask-dir", str(mask_dir)])
        proc = subprocess.run(cmd, input=wb.encode(req), capture_output=True, timeout=120)
        require(proc.returncode == 0, "semantic geometry failed: " + proc.stderr.decode(errors="replace")[:300])
        rows = parse(proc.stdout)
        require([r["id"] for r in rows] == [s["id"] for s in req["shots"]], "semantic shot coverage")
        out.update({r["id"]: r for r in rows})
    return out


def _box_text(box):
    if not box:
        return "画面外或不可见"
    x0, y0, x1, y1 = box
    return f"画面区域 x={x0:.0f}–{x1:.0f}% y={y0:.0f}–{y1:.0f}%"


def _contract_text(c):
    lines = ["【建筑构件语义控制单｜程序冻结，必须逐项遵守】"]
    windows = [x for x in c["components"] if x["kind"] == "window"]
    doors = [x for x in c["components"] if x["kind"] == "door"]
    boundaries = c["boundaries"]
    lines.append("A. 开口性质：")
    lines.append("  - 可绘制为外窗的构件只有：" + ("、".join(x["id"] for x in windows) if windows else "无") + "。")
    if not windows:
        lines.append("  - 本镜外窗列表为空：整张图不得出现任何外窗、窗框、窗台、窗帘、天空或窗外树影。")
    lines.append("  - 可绘制为门洞的构件只有：" + ("、".join(x["id"] for x in doors) if doors else "无") + "。")
    if boundaries:
        lines.append("  - 以下全部是室内开放边界/室内通口，绝不能画成外窗、玻璃、窗框、窗台、窗帘、天空或树影：")
        for b in boundaries:
            lines.append(f"    {b['id']}（{b['kind']}，{_box_text(b.get('box'))}）")
    else:
        lines.append("  - 本镜没有需要表现的室内开放边界。")
    lines.append("  - 白模中任何亮白区域，若未列入外窗清单，一律按室内开放边界、相邻室内空间或中性室内表面处理，不得出现天空、树木或室外景物。")
    lines.append("  - 下列画面区域是构件或边界的投影包围范围，可能包含遮挡它的其他构件；区域框不等于整块实体可见，实体轮廓以白模实际入镜部分为准。")
    lines.append("B. 可见构件与装修台账（编号是同一物理构件的跨镜头身份）：")
    lines.append(f"  - 地面：{c['floor_finish']}｜{c['floor_description']}")
    lines.append("  - 顶面：ceiling_ivory｜" + _finish_table()["ceiling_ivory"][0])
    for x in c["components"]:
        lines.append(f"  - {x['id']}｜{x['kind']}｜{x['category']}｜{x['finish_id']}｜{surfaces.visible_finish(x)}｜"
                     f"{_box_text(x.get('box'))}｜{'必需主体' if x['required'] else '可见构件'}")
        if x.get("surface"):
            lines.append("    实际可见部位 " + "、".join(x["surface"]["parts"]) +
                         ("，仅可保留片段，禁止补成完整物体。" if x["scope"] == "fragment" else "。"))
    lines.append("C. 数量与禁止项：")
    counts = "、".join(f"{k}={v}" for k, v in c["counts"].items())
    lines.append("  - 白模可见的门窗、固定物、家具和家电数量：" + (counts or "均为0") + "。")
    if c.get("identifiable_counts"):
        lines.append("  - 数量包含被裁切的物理编号，不能按此数量补画完整构件。可辨认数量上限为" +
                     "、".join(f"{k}={v}" for k, v in c["identifiable_counts"].items() if c["counts"][k]) + "。")
    lines.append("  - 除清单和少量不遮住结构、不改变空间关系的日常小软装外，不得新增任何固定物、家具、家电、门、窗、柜体或大型物件。")
    lines.append("  - 不得补画画外物件，不得把画外房间的床、柜或设备移入本镜；不得把相邻空间误认为室外。")
    lines.append("D. 多镜头装修一致性：")
    if c["consistency"]["shared_component_ids"]:
        lines.append("  - 本房间后续/其他镜头共享的物理构件：" + "、".join(c["consistency"]["shared_component_ids"]) + "。")
    if c["consistency"]["shared_kinds"]:
        lines.append("  - 同房间跨镜头同类别构件必须使用同一 finish_id：" + "、".join(c["consistency"]["shared_kinds"]) + "。")
    lines.append("  - 若附带了本房间已验收的另一机位效果图，只可参考其中同一物理编号的材料、颜色、款式和工艺，不可复制它的视角、构图、遮挡或画外内容。")
    lines.append("E. 输出：只深化白模已有表面；保留投影、画幅、消失点、遮挡顺序和局部入镜状态。")
    return "\n".join(lines)


def _visibility_geometry(raw, box):
    edge = bool(box and (min(box[:2]) <= 2 or max(box[2:]) >= 98))
    occluded = raw.get("occluded_fraction", 0.0)
    require(type(occluded) in (int, float) and 0 <= occluded <= 1, "invalid occlusion fraction")
    return dict(partial=edge, touches_frame=bool(raw.get("touches_frame", edge)),
                occluded_fraction=float(occluded))


def detail_inventory(visible, targets):
    """Apply the same visible-area cutoff to inspection and frozen jobs."""
    needed = {t["index"] for t in targets}
    return [v for v in visible if v["kind"] != "wall" and
            (v["fraction"] >= MIN_VISIBLE or v["index"] in needed)]


def _build_contract(row, shot, raw, design, style, sequence):
    by_index = {c["index"]: c for c in design["all_components"] if c["index"] > 0}
    by_id = wb.index(design["all_components"])
    required_ids = set()
    for p in shot["quality"]["targets"]:
        c = by_index.get(p["index"])
        require(c is not None, "unknown required physical subject")
        required_ids.add(c["id"])
    visible = []
    for v in detail_inventory(raw["visible"], shot["quality"]["targets"]):
        c = by_index.get(v["index"])
        require(c is not None, "unknown visible component")
        f = design["components"].get(c["id"], {})
        geometry = _visibility_geometry(v, v.get("box"))
        visible.append(dict(id=c["id"], kind=c["kind"], category=CATEGORIES.get(c["kind"], "other"),
                            finish_id=f.get("finish_id", _finish_for(c["kind"], design["wet"], design["bedroom"])),
                            finish=f.get("finish", _finish_table()[_finish_for(c["kind"], design["wet"], design["bedroom"])][0]),
                            fraction=v["fraction"], box=v.get("box"), required=c["id"] in required_ids,
                            **geometry, **surfaces.observation(v, c, by_id)))
    seen = {x["id"] for x in visible}
    for cid in required_ids - seen:
        c = next(c for c in design["all_components"] if c["id"] == cid)
        f = design["components"][cid]
        visible.append(dict(id=cid, kind=c["kind"], category=CATEGORIES.get(c["kind"], "other"),
                            finish_id=f["finish_id"], finish=f["finish"], fraction=0.0, box=None,
                            required=True, partial=True, touches_frame=False, occluded_fraction=0.0,
                            scope="unobservable"))
    boundaries = []
    for b in raw["boundaries"]:
        if row["id"] not in b.get("rooms", []):
            continue
        box = b.get("box")
        if not box or (box[2]-box[0])*(box[3]-box[1]) < 25:
            continue
        boundaries.append(dict(id=b["id"], kind=b["kind"], rooms=b["rooms"], box=box))
    counts = {k: 0 for k in SALIENT + ("window", "door")}
    identifiable_counts = counts.copy()
    for x in visible:
        if x["kind"] in counts:
            counts[x["kind"]] += 1
            if x["scope"] == "identifiable":
                identifiable_counts[x["kind"]] += 1
    finish_ledger = {design["floor_finish"]: _finish_table()[design["floor_finish"]][0],
                     "ceiling_ivory": _finish_table()["ceiling_ivory"][0]}
    for x in visible:
        finish_ledger[x["finish_id"]] = x["finish"]
    for b in boundaries:
        finish_ledger["open_interior"] = _finish_table()["open_interior"][0]
    return dict(version="finish-contract-v2", room=row["id"], label=row["label"], shot=row["id"],
                sequence=sequence, style=style, camera=shot["camera"], required_ids=sorted(required_ids),
                identifiable_counts=identifiable_counts,
                components=visible, boundaries=boundaries, counts=counts, finish_ledger=finish_ledger,
                floor_finish=design["floor_finish"], floor_description=design["floor_description"],
                consistency=dict(shared_component_ids=[], shared_kinds=[], room_shot_count=1),
                constraints=["只允许使用 window 构件表现外窗", "virtual/open_boundary 只表现室内开放空间",
                             "禁止新增清单外的固定物、家具和家电", "同一物理编号跨镜头保持同一 finish_id"])


def _material_request(req, floor, rows):
    table = physical_finishes(req["components"])
    regions = [dict(polygon=rows[rid]["polygon"],
                    finish_id=_floor_finish(*_floor_context(req["components"], rid)))
               for rid in sorted(floor["rooms"])]
    # Use one neutral fallback for corridors and unresolved floor areas.
    return dict(req, floor_regions=regions,
                components=[dict(c, finish_id=table[c["id"]]["finish_id"]) for c in req["components"]],
                shots=[dict(s, floor_finish="floor_common_oak") for s in req["shots"]])


def freeze(source, rooms, count, style, out, semantic_tool, material_tool=None):
    draw.scope(rooms, count)
    require(isinstance(style, str) and 0 < len(style.strip()) <= 1500, "supply one shared style")
    require(not out.exists() and not out.is_symlink(), "new output directory required")
    source = Path(source)
    semantic_tool = Path(semantic_tool).resolve()
    require(semantic_tool.is_file(), "semantic geometry tool required")
    manifest = parse(read_file(source/"manifest.json"))
    data = read_file(source/"report.json")
    report = parse(data)
    require(report["version"] == "joint-v1" and report["policy"] == wb.POLICY and
            manifest["report.json"] == wb.sha(data), "different whitebox review")
    rows = wb.index(report["rows"])
    floors = {rid: f for f in report["floors"] for rid in f["rooms"]}
    require(set(rooms) <= rows.keys(), "unknown room")
    requests, shot_meta, _ = _semantic_rows(source, report, rooms)
    raw = _run_semantics(semantic_tool, requests)
    designs, contracts, entries = {}, {}, []
    for rid in rooms:
        row = rows[rid]
        draw.eligible(row)
        require(joint.audit(row), "unverified composition")
        floor = floors[rid]
        allc = _clean_components(floor["components"])
        wet, bedroom = _floor_context(allc, rid)
        finish_components = physical_finishes(allc)
        floor_finish = _floor_finish(wet, bedroom)
        designs[rid] = dict(version="finish-design-v1", room=rid, label=row["label"], wet=wet,
                            bedroom=bedroom, floor_finish=floor_finish,
                            floor_description=_finish_table()[floor_finish][0],
                            components=finish_components, all_components=allc)
        group_contracts = []
        sequence = 0
        for i, group in enumerate(row["joint"], 1):
            for j, shot in enumerate(group["shots"], 1):
                sequence += 1
                key = f"{rid}-V{i}-J{j}"
                base, subjects, parts = draw.guidance(row, shot, style)
                base = base.replace("有窗时窗外可见柔焦树影。",
                                    "只有语义控制单明确列为外窗的构件才允许表现柔焦树影；其余亮白区域不得出现天空、树木或室外景物。")
                contract = _build_contract(row, shot, raw[key], designs[rid], style, sequence)
                require(all(surfaces.reprojected(t, raw[key]["visible"]) for t in shot["quality"]["targets"]),
                        "required subject needs another view: " + key)
                group_contracts.append((key, shot, base, subjects, parts, contract))
        visible_by_shot = [{x["id"] for x in g[5]["components"]} for g in group_contracts]
        shared_ids = sorted({x for s in visible_by_shot for x in s if sum(x in t for t in visible_by_shot) > 1})
        kind_by_shot = [{x["kind"] for x in g[5]["components"]} for g in group_contracts]
        shared_kinds = sorted({k for s in kind_by_shot for k in s if sum(k in t for t in kind_by_shot) > 1})
        for key, shot, base, subjects, parts, contract in group_contracts:
            contract["consistency"] = dict(shared_component_ids=shared_ids, shared_kinds=shared_kinds,
                                           room_shot_count=len(group_contracts))
            contract["prompt"] = base + "\n\n" + _contract_text(contract)
            if material_tool:
                contract["prompt"] += ("\n第二张附件为同一三维场景的材质底图，第三张为允许增强的白色区域。"
                                       "仅为这些区域提供表面细节，保持底图构造与全屋材质。"
                                       "其他区域将由程序锁定，禁止把掩膜画入成图。同一构件跨镜头共用三维表面的材质。")
            contracts[key] = contract
            entries.append((rid, key, shot, subjects, parts, contract))
    require(len(entries) == count, "unexpected number of requested drawings")
    with tempfile.TemporaryDirectory(dir=out.parent) as tmp:
        stage = Path(tmp)/"controlled"
        stage.mkdir(mode=0o700)
        (stage/"designs").mkdir(mode=0o700)
        (stage/"contracts").mkdir(mode=0o700)
        (stage/"masks").mkdir(mode=0o700)
        require(_run_semantics(semantic_tool, requests, stage/"masks") == raw, "semantic projections changed")
        rendered = {}
        if material_tool:
            for floor in report["floors"]:
                if floor["id"] in requests:
                    req = _material_request(requests[floor["id"]], floor, rows)
                    rendered.update(material.render(material_tool, req, stage, raw, contracts))
        for rid, design in designs.items():
            write(stage/"designs"/(rid+".json"), design)
        batch_rows = []
        for rid, key, shot, subjects, parts, contract in entries:
            name = key+".png"
            require(name == shot["name"], "wrong camera asset")
            image, size = wb.page_data(source/name, manifest[name])
            require(size == [wb.POLICY["width"], wb.POLICY["height"]], "wrong camera resolution")
            (stage/name).write_bytes(image)
            write(stage/"contracts"/(key+".json"), contract)
            job = dict(id=key, prompt=contract["prompt"], whitebox=name,
                       whitebox_sha256=wb.sha(image),
                       contract_sha256=wb.sha(read_file(stage/"contracts"/(key+".json"))))
            if material_tool:
                job["material_passes"] = rendered[key]["passes"]
                job["references"] = [job["material_passes"][k] for k in ("base", "detail")]
                job["material_summary"] = {k: v for k, v in rendered[key].items() if k != "passes"}
            write(stage/(key+".json"), job)
            job_sha = wb.sha(read_file(stage/(key+".json")))
            mask_hashes = {c["id"]: wb.sha(read_file(stage/"masks"/(key+"__"+c["id"]+".png")))
                           for c in raw[key]["visible"]}
            batch_rows.append(dict(id=key, room=rid, label=contract["label"], subjects=subjects, parts=parts,
                                   mask_sha256=mask_hashes,
                                   camera=shot["camera"], source=shot["source"], portal=shot.get("portal"),
                                   whitebox_sha256=job["whitebox_sha256"], job_sha256=job_sha,
                                   contract_sha256=job["contract_sha256"], sequence=contract["sequence"]))
        pages = {fid: manifest[fid+".png"] for fid in requests if fid+".png" in manifest}
        write(stage/"batch.json", dict(version="finish-control-v1", review_sha256=wb.sha(data),
                                       plan_pages=pages,
                                       material_tool_sha256=wb.sha(read_file(Path(material_tool))) if material_tool else None,
                                       meshes={fid: manifest[fid+"-floor.obj"] for fid in requests},
                                       semantic_tool_sha256=wb.sha(read_file(semantic_tool)),
                                       count=count, style=style, rows=batch_rows))
        stage.rename(out)
    return wb.sha(read_file(out/"batch.json"))


def verify_masks(folder, row):
    if "mask_sha256" not in row:
        return
    masks = folder/"masks"
    require(masks.is_dir() and not masks.is_symlink(), "invalid mask folder")
    prefix = row["id"]+"__"
    bound = {f.stem[len(prefix):]: wb.sha(read_file(f)) for f in masks.glob(prefix+"*.png")}
    require(bound == row["mask_sha256"], "frozen view mask inventory changed")


def jobs(folder, digest):
    raw = read_file(folder/"batch.json")
    require(wb.sha(raw) == digest, "batch changed")
    batch = parse(raw)
    rows = batch["rows"]
    require(batch["version"] == "finish-control-v1" and batch["count"] == len(wb.index(rows)), "bad batch")
    result = []
    for row in rows:
        key = row["id"]
        require(key.isascii() and key.replace("-", "").isalnum() and row["room"].isascii()
                and row["room"].isalnum() and key.startswith(row["room"]+"-V"), "invalid shot id")
        data = read_file(folder/(key+".json"))
        job = parse(data)
        require(job["id"] == key and job["whitebox"] == key+".png" and
                wb.sha(data) == row["job_sha256"] and
                wb.sha(read_file(folder/job["whitebox"])) == job["whitebox_sha256"] == row["whitebox_sha256"] and
                wb.sha(read_file(folder/"contracts"/(key+".json"))) == job["contract_sha256"] == row["contract_sha256"],
                "shot, reference or contract changed")
        verify_masks(folder, row)
        if "material_passes" in job:
            material.verify(folder, job)
        result.append((row, job))
    return result


def _prior_references(folder, rows, row):
    same = sorted((r for r in rows if r["room"] == row["room"] and r["sequence"] < row["sequence"]),
                  key=lambda r: r["sequence"])
    if not same:
        return []
    prior = same[-1]
    accepted = folder/(prior["id"]+"-accepted.json")
    require(accepted.is_file() and not accepted.is_symlink(), "prior shot must be accepted before this shot")
    data = parse(read_file(accepted))
    name = data.get("file")
    require(isinstance(name, str) and Path(name).name == name and data.get("sha256") and
            wb.sha(read_file(folder/name)) == data["sha256"], "prior accepted image changed")
    return [dict(file=name, sha256=data["sha256"])]


def native(folder, digest, shot):
    frozen = jobs(folder, digest)
    requests = [(row, job) for row, job in frozen if row["id"] == shot]
    require(len(requests) == 1, "shot not in approved batch")
    row, job = requests[0]
    if "material_passes" in job:
        require(job["material_summary"]["eligible_pixels"] > 0, "no eligible material interiors")
        enhanced_path = folder/(shot+"-enhanced.png")
        require(not enhanced_path.exists() and not enhanced_path.is_symlink(), "already enhanced")
        receipt = codex_image.generate(folder, row, job, references=job["references"])
        result = material.compose(folder, job, receipt)
        with enhanced_path.open("xb") as stream:
            result.save(stream, format="PNG")
        return dict(candidate_receipt=receipt, enhanced=enhanced_path.name,
                    enhanced_sha256=wb.sha(read_file(enhanced_path)))
    refs = _prior_references(folder, parse(read_file(folder/"batch.json"))["rows"], row)
    return codex_image.generate(folder, row, job, references=refs)


def followup_plan(folder, digest, shot):
    import finish_followup as ff
    frozen = [(row, job) for row, job in jobs(folder, digest) if row["id"] == shot]
    require(len(frozen) == 1, "shot not in controlled batch")
    row, _ = frozen[0]
    contract = parse(read_file(folder/"contracts"/(shot+".json")))
    require(wb.sha(read_file(folder/"contracts"/(shot+".json"))) == row["contract_sha256"], "contract changed")
    resolved_path = folder/(shot+"-resolved-audit.json")
    require(resolved_path.is_file() and not resolved_path.is_symlink(), "resolved audit required")
    resolution = parse(read_file(resolved_path))
    require(resolution.get("shot") == shot and
            resolution.get("contract_sha256") == row["contract_sha256"] and
            resolution.get("whitebox_sha256") == row["whitebox_sha256"], "resolved audit uses another batch")
    image_name = resolution.get("image")
    base_name = resolution.get("base_audit")
    require(isinstance(image_name, str) and Path(image_name).name == image_name and
            isinstance(base_name, str) and Path(base_name).name == base_name, "invalid audit references")
    require(wb.sha(read_file(folder/image_name)) == resolution.get("image_sha256"), "resolved image changed")
    require(wb.sha(read_file(folder/base_name)) == resolution.get("base_audit_sha256"), "base audit changed")
    masks = {}
    mask_hashes = {}
    for item in contract["components"]:
        cid = item["id"]
        mask = folder/"masks"/(shot+"__"+cid+".png")
        if mask.is_file() and not mask.is_symlink():
            masks[cid] = str(mask.relative_to(folder))
            mask_hashes[cid] = wb.sha(read_file(mask))
    plan = ff.build_plan(row, contract, resolution, masks=masks, mask_hashes=mask_hashes,
                         resolved_audit_sha256=wb.sha(read_file(resolved_path)))
    target = folder/(shot+"-followup-plan.json")
    require(not target.exists() and not target.is_symlink(), "followup plan already exists")
    write(target, plan)
    return plan


def capture_plan(folder, digest, shot, component, report, obj, tool, out=None,
                 standing_rooms=None):
    """Render and locally review one planned supplementary whitebox shot."""
    import finish_capture as fc
    frozen = [(row, job) for row, job in jobs(folder, digest) if row["id"] == shot]
    require(len(frozen) == 1, "shot not in controlled batch")
    row, _ = frozen[0]
    plan_path = folder/(shot+"-followup-plan.json")
    plan = parse(read_file(plan_path))
    require(plan.get("version") == "evidence-followup-v1" and plan.get("shot") == shot and
            plan.get("contract_sha256") == row["contract_sha256"],
            "followup plan uses another shot or contract")
    resolved_path = folder/(shot+"-resolved-audit.json")
    require(resolved_path.is_file() and not resolved_path.is_symlink() and
            plan.get("resolved_audit_sha256") == wb.sha(read_file(resolved_path)),
            "followup plan no longer matches the resolved audit")
    image_name = plan.get("image")
    require(isinstance(image_name, str) and Path(image_name).name == image_name and
            wb.sha(read_file(folder/image_name)) == plan.get("image_sha256"),
            "original effect image changed after followup planning")
    contract = parse(read_file(folder/"contracts"/(shot+".json")))
    require(contract.get("shot") in (row["room"], shot) and
            contract.get("room") == row["room"],
            "contract does not match controlled shot")
    matches = [item for item in plan.get("items", []) if item.get("component_id") == component]
    require(len(matches) == 1, "planned capture component not found")
    item = matches[0]
    require((item.get("capture_request") or {}).get("type") == "additional_whitebox_shot",
            "component does not have an additional whitebox capture request")
    require(component.isascii() and
            all(ch.isalnum() or ch in "_-" for ch in component),
            "unsafe component identifier")
    out = Path(out) if out is not None else folder/"supplemental"/component
    review = fc.execute_capture(
        item, contract, parse(read_file(folder/"batch.json")), report, obj, tool, out,
        standing_rooms=standing_rooms, shot_id=shot)
    return out, review


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="cmd", required=True)
    frozen = commands.add_parser("freeze")
    frozen.add_argument("source", type=Path)
    frozen.add_argument("out", type=Path)
    frozen.add_argument("--rooms", nargs="+", required=True)
    frozen.add_argument("--count", type=int, required=True)
    frozen.add_argument("--style", required=True)
    frozen.add_argument("--semantic-tool", type=Path, required=True)
    frozen.add_argument("--material-tool", type=Path, help="render a locked 3D base and material channels")
    codex = commands.add_parser("codex")
    codex.add_argument("folder", type=Path)
    codex.add_argument("digest")
    codex.add_argument("--execute-shot", required=True)
    audit = commands.add_parser("audit")
    audit.add_argument("folder", type=Path)
    audit.add_argument("digest")
    audit.add_argument("--shot", required=True)
    audit.add_argument("--projection", type=Path, required=True)
    audit.add_argument("--image", type=Path)
    audit.add_argument("--label", default="initial")
    audit.add_argument("--codex-bin", default="codex")
    resolved = commands.add_parser("resolve")
    resolved.add_argument("folder", type=Path)
    resolved.add_argument("digest")
    resolved.add_argument("--shot", required=True)
    resolved.add_argument("--projection", type=Path, required=True)
    resolved.add_argument("--crop-tool", type=Path)
    resolved.add_argument("--codex-bin", default="codex")
    followup = commands.add_parser("followup")
    followup.add_argument("folder", type=Path)
    followup.add_argument("digest")
    followup.add_argument("--shot", required=True)
    capture = commands.add_parser("capture")
    capture.add_argument("folder", type=Path)
    capture.add_argument("digest")
    capture.add_argument("--shot", required=True)
    capture.add_argument("--component", required=True)
    capture.add_argument("--report", type=Path, required=True)
    capture.add_argument("--obj", type=Path, required=True)
    capture.add_argument("--tool", type=Path, required=True)
    capture.add_argument("--out", type=Path)
    capture.add_argument("--standing-room", dest="standing_rooms", action="append")
    correct = commands.add_parser("correct")
    correct.add_argument("folder", type=Path)
    correct.add_argument("digest")
    correct.add_argument("--shot", required=True)
    correct.add_argument("--projection", type=Path, required=True)
    correct.add_argument("--codex-bin", default="codex")
    local_correct = commands.add_parser("local-correct")
    local_correct.add_argument("folder", type=Path)
    local_correct.add_argument("digest")
    local_correct.add_argument("--shot", required=True)
    local_correct.add_argument("--component", required=True)
    local_correct.add_argument("--authorization", required=True)
    local_correct.add_argument("--confirm", required=True)
    local_confirm = commands.add_parser("local-confirm")
    local_confirm.add_argument("folder", type=Path)
    local_confirm.add_argument("digest")
    local_confirm.add_argument("--shot", required=True)
    local_confirm.add_argument("--component", required=True)
    status = commands.add_parser("status")
    status.add_argument("folder", type=Path)
    status.add_argument("digest")
    args = parser.parse_args()
    if args.cmd == "freeze":
        print(freeze(args.source, args.rooms, args.count, args.style, args.out, args.semantic_tool,
                     material_tool=args.material_tool))
    elif args.cmd == "codex":
        print(wb.encode(native(args.folder, args.digest, args.execute_shot)).decode())
    else:
        import finish_audit
        if args.cmd == "audit":
            print(wb.encode(finish_audit.audit_shot(args.folder, args.digest, args.shot, args.projection,
                                                   image=args.image, label=args.label, codex_bin=args.codex_bin)).decode())
        elif args.cmd == "resolve":
            import finish_resolve
            print(wb.encode(finish_resolve.resolve(args.folder, args.digest, args.shot, args.projection,
                                                   crop_tool=args.crop_tool, codex_bin=args.codex_bin)).decode())
        elif args.cmd == "followup":
            print(wb.encode(followup_plan(args.folder, args.digest, args.shot)).decode())
        elif args.cmd == "capture":
            out, review = capture_plan(
                args.folder, args.digest, args.shot, args.component, args.report, args.obj,
                args.tool, out=args.out, standing_rooms=args.standing_rooms)
            print(json.dumps(dict(output=str(out), review=review), ensure_ascii=False, indent=2))
        elif args.cmd == "correct":
            print(wb.encode(finish_audit.correct_shot(args.folder, args.digest, args.shot, args.projection,
                                                      codex_bin=args.codex_bin)).decode())
        elif args.cmd == "local-correct":
            import finish_local_correct
            print(wb.encode(finish_local_correct.correct(
                args.folder, args.digest, args.shot, args.component,
                args.authorization, args.confirm)).decode())
        elif args.cmd == "local-confirm":
            import finish_local_correct
            print(wb.encode(finish_local_correct.confirmation(
                args.folder, args.digest, args.shot, args.component)).decode())
        elif args.cmd == "status":
            print(json.dumps(finish_audit.status(args.folder, args.digest), ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
