"""No generation. Rebuild frozen controls, propose source-only changes, then score."""
import argparse
import base64
import math
from pathlib import Path
import subprocess
import tempfile

import construction as cs
import floorbox as fb
from harness import parse, require, write
from order_review import read_file
from studio_gallery import gallery
import whitebox as wb

POLICY = wb.POLICY
CHANGES = dict(zone="开放分区按两次读数与固定设施收边",internal="核对隔断两端，补建内部过门",
               reveal="按窗框线修正窗洞进深",glazing="两次识读及原图框线支持窗洞",round="按圆桌轮廓重建桌面")


def in_frame(q):
    return bool(q["targets"] and q["standing"] and q["visible"]==len(q["targets"]))


def full(row):
    return row["mode"] in ("single","joint") and row["semantic_plan_ok"]


def center(point, parts, reading, scale):
    """Identify semantic centre from the measured model, without audit coordinates."""
    if point["kind"]!="table" or not point["part"]:
        return None
    obj = next(c for c in parts if c["index"]==point["part"])
    candidates = [t for t in reading["tables"] if t["form"]=="composite"
                  and all(obj.get(k)==v for k,v in t["part"].items())]
    if len(candidates)==1:
        mid = fb.mid(obj["a"],obj["b"])
        if math.dist(mid,point["point"])*scale>POLICY["anchor_error_m"]:
            return list(mid)
    return None


def verify_targets(frame, points, q, original):
    items = [(p["part"],v["pixels"]) for p,v in zip(points,frame["targets"]) if v["expected"]]
    if not items or any(not i for i,_ in items):
        require(not q["targets"] and not q["pass"] and q["reasons"]==["unbound"],"missing target passed")
        return
    require([x[0] for x in items]==[t["index"] for t in q["targets"]],"different physical subjects")
    if original:
        require([x[1] for x in items]==[t["pixels"] for t in q["targets"]],"control mask changed")


def evaluate_geometry(row, floor, reading):
    parts = fb.local_parts(row["id"],floor["components"])
    scale, points = row["scale"],row["points"]
    # Re-assign the entire ordered list. Recentring cannot reassign another
    # table, or borrow its survey mark or raster.
    centers = [center(p,parts,reading,scale) for p in points]
    anchors = [dict(kind=p["kind"],point=pos or p["point"]) for p,pos in zip(points,centers)]
    trial = wb.assign(anchors,[p["survey"] for p in points],parts,scale)
    stable = all((parts[q["part"]-1]["index"] if q["part"] else 0)==p["part"]
                 for p,q in zip(points,trial))
    for p,q,pos in zip(points,trial,centers):
        p["semantic_ok"] = p["instance_ok"]
        if pos and stable:
            p.update(center=pos,center_error_m=q["error_m"],semantic_ok=q["ok"])
            row["explain"].append("复合桌按整件中心复核，保留原点误差和构件编号。")
    row["boundary_conflict"] = any(e["conflict"] for e in reading["edges"])
    row["semantic_plan_ok"] = bool(not row["boundary_conflict"] and points and all(p["semantic_ok"] for p in points)
        and row["matched"]==row["measured"]==row["reference"]
        and abs(scale/row["survey_scale"]-1)<=POLICY["scale_relative_error"]
        and row["zone_iou"]>=POLICY["outline_iou"])


def explain(row, floor):
    notes = row["explain"]
    for e in row["repairs"]:
        notes.append(CHANGES[e["action"]]+("。" if e["accepted"] else "，回滚并保留旧模型。"))
    if row["mode"]=="detail":
        notes.append("仅有局部镜头，需补齐围护和全景，不计整间。")
    if row["boundary_conflict"]:
        notes.append("两次构造识读与原窗体类型冲突，需对照立面。")
    if row["zone_iou"]<POLICY["outline_iou"]:
        notes.append("分区重合不足 90%，请确认相邻区域的分界和柜体归属。")
    if any(not p["semantic_ok"] for p in row["points"]):
        notes.append("目标与独立复测点未能全部对齐。")
    if row["matched"]!=row["measured"] or row["matched"]!=row["reference"]:
        notes.append("门窗数量或端点仍未对齐，需查洞口尺寸与立面。")
    unknown = [c for c in floor["components"] if c["kind"]=="unknown" and row["id"] in c["rooms"]]
    if unknown:
        notes.append("有未确认的围护，请提供立面或门窗表，确认玻璃、栏杆或实墙及高度。")
    row["unresolved_edges"] = [c["id"] for c in unknown]
    reasons = {r for v in row["photos"] for r in v["selected"]["reasons"]}
    if reasons:
        labels = dict(stance="站位净距",subject="裁切、遮挡或主体占屏",subject_size="主体大小",
                      blank="留白",unbound="主体绑定",lens_or_angle="相机角度")
        notes.append("机位仍需调整，待核项目有"+"、".join(labels[r] for r in sorted(reasons))+"。")
    else:
        notes.append("计划主体的入镜、裁切、遮挡及站位检查通过。")


def control(folder, old, model, result):
    """Reproduce the previous floor render with no changes before scoring it."""
    for view in model["views"]:
        rid = view["id"]
        prev = old[rid]
        photos = model["studio"]["photos"][rid]
        require(len(prev["frames"])==len(view["frames"])==len(photos),"missing controls")
        for i,(frame,raw,photo) in enumerate(zip(prev["frames"],view["frames"],photos),1):
            name = f"{rid}-V{i}.png"
            require(frame["name"]==name and frame["extrinsics"]==raw["camera"]
                    and read_file(folder.parent/"baseline"/name)==base64.b64decode(raw["png"],validate=True),
                    "different benchmark camera or pixels")
            frame["name"] = "previous/"+wb.asset(folder/"previous",name,raw["png"])
            frame.pop("alternate",None)
            for k in ("original","selected"):
                verify_targets(frame,prev["points"],photo[k],k=="original")
            del photo["png"]
        result[rid] = photos


def score(folder, floor, model, view, entry, prev, reading, controls):
    row = fb.room_score(folder,floor,model,view,entry,prev.pop("previous"))
    rid = row["id"]
    report = model["studio"]
    decisions = [x for x in (report["decisions"] or []) if x["room"]==rid]
    require([{k:e[k] for k in ("room","action","from","to")} for e in decisions]==reading["edits"],
            "missing rollback or edit")
    row.update(previous=prev,construction=reading,repairs=decisions,explain=[],
               adjusted_polygon=report["outlines"][rid],photos=report["photos"][rid],
               prev_quality=[x["original"] for x in controls],camera_only=controls)
    evaluate_geometry(row,floor,reading)
    require(len(controls)==len(row["frames"])==len(row["photos"]),"different shot count")
    for i,(frame,photo) in enumerate(zip(row["frames"],row["photos"]),1):
        for k in ("original","selected"):
            verify_targets(frame,row["points"],photo[k],k=="original")
        photo["name"] = wb.asset(folder,f"{rid}-V{i}-photo.png",photo.pop("png"))
    row["repaired_ok"] = full(row) and row["camera_ok"]
    row["selected_visible_ok"] = full(row) and all(x["selected"]["targets"] and
        x["selected"]["visible"]==len(x["selected"]["targets"]) and
        (x["selected"]["standing"] or not f["eye_blocked"] and x["camera"]==f["extrinsics"])
        for x,f in zip(row["photos"],row["frames"]))
    row["planned_ok"] = full(row) and all(in_frame(x["selected"]) for x in row["photos"])
    row["composed_ok"] = full(row) and all(x["selected"]["pass"] for x in row["photos"])
    row["prev_standing_ok"] = prev["instance_ok"] and all(in_frame(q) for q in row["prev_quality"])
    row["prev_composed_ok"] = prev["instance_ok"] and all(q["pass"] for q in row["prev_quality"])
    explain(row,floor)
    return row


def render(tool, tool_sha, data, pages, tmp, mode="--studio"):
    require(mode in ("--studio","--joint"),"invalid render mode")
    encoded = wb.encode(data)
    require(len(encoded)<=1<<20, "oversize model batch")
    with tempfile.TemporaryFile(dir=tmp) as stream:
        subprocess.run([str(tool.resolve()),mode],input=encoded,stdout=stream,check=True,timeout=900)
        require(wb.sha(read_file(tool))==tool_sha,"renderer changed")
        stream.seek(0)
        for key,ids in pages.items():
            model = parse(stream.readline())
            require(model["id"]==key and model["rooms"]==sorted(ids)
                    and wb.index(model["views"]).keys()==set(ids)
                    and model["studio"]["photos"].keys()==set(ids),"mixed rooms")
            yield model
        require(not stream.read(1),"unexpected floor")


def run(request, labels, source, tool, baseline, single, previous, readers, lock, out, extra=None, common=False):
    args = request,labels,source,tool,baseline
    raw,names,locked,tool_sha,plans,inputs,rows = wb.verified_inputs(*args)
    pairs,digests = cs.observations(source,locked,readers)
    require(parse(read_file(lock))==digests,"construction notes changed after freeze")
    require(not out.exists() and not out.is_symlink(),"new output directory required")
    entries, pages = {}, {}
    for ent in plans:
        room = ent["room"]
        entries[room["id"]] = ent
        pages.setdefault(room["plan_id"],[]).append(room["id"])
    # No plan audit or benchmark scores enter edits or camera search.
    page_hashes = {k:entries[ids[0]]["room"]["page_sha256"] for k,ids in pages.items()}
    readings = cs.analyze(tool,source,inputs["trace"],pairs,pages,page_hashes)
    edits = [c for item in readings.values() for c in item["edits"]]
    data = dict(delivery=parse(raw),rooms=rows)
    if common:
        require(extra is not None, "missing common areas")
        areas = [fb.supplement(extra,plans,raw,names,r)[0] for r in ("common","commoncheck")]
        data["landings"] = [dict(id=k,page_sha256=entries[ids[0]]["room"]["page_sha256"],
            survey=areas[0][k+".png"]["polygon"],check=areas[1][k+".png"]["polygon"]) for k,ids in pages.items()]
    with tempfile.TemporaryDirectory(dir=out.parent) as tmp:
        folder = Path(tmp)/"bundle"
        folder.mkdir(mode=0o700)
        (folder/"previous").mkdir(mode=0o700)
        # Include independent whole-floor remeasurement. Never accept a
        # caller-supplied prior score by itself.
        old = fb.run(*args,single,folder.parent/"baseline",extra,common)
        prior = parse(read_file(previous/"report.json"))
        require(dict(prior,tool_sha256=tool_sha)==old and old["tool_sha256"]==tool_sha,
                "prior floor results changed")
        old_rows, old_floors = wb.index(old["rows"]), wb.index(old["floors"])
        controls, scores, floors = {}, {}, []
        for model in render(tool,tool_sha,data,pages,tmp):
            control(folder,old_rows,model,controls)
        if edits:
            data["changes"] = edits
        for model in render(tool,tool_sha,data,pages,tmp):
            key = model["id"]
            page = key+".png"
            original,size = wb.page_data(source/"trace"/page,entries[pages[key][0]]["room"]["page_sha256"])
            (folder/page).write_bytes(original)
            scene = {k:v for k,v in model.items() if k!="studio"}
            floor = fb.measure_floor(folder,scene,size,inputs["trace"][1][page])
            floor["retained_m2"] = sum(map(fb.area,floor.get("retained",[])))*floor["scale"]**2
            if common:
                floor["landing_iou"] = old_floors[key]["landing_iou"]
            floors.append(floor)
            for view in model["views"]:
                rid = view["id"]
                scores[rid] = score(folder,floor,model,view,entries[rid],old_rows[rid],readings[rid],controls[rid])
        report = dict(version="studio-v1",policy=POLICY,tool_sha256=tool_sha,baseline=locked,construction=digests,
                      previous_sha256=wb.sha(wb.encode(prior)),supplements=old["supplements"],floors=floors,
                      rows=[scores[rid] for rid in entries])
        if extra:
            refs,digest = fb.supplement(extra,plans,raw,names,"links")
            require(old["supplements"]["links"]==digest,"changed topology references")
            report["topology"] = fb.check_links(floors,refs["links"])
            report["uncertain"] = refs["uncertain"]
        write(folder/"report.json",report)
        (folder/"index.html").write_text(gallery(report),encoding="utf-8")
        write(folder/"manifest.json",{str(f.relative_to(folder)):wb.sha(f.read_bytes())
                                     for f in sorted(folder.rglob("*")) if f.is_file()})
        folder.rename(out)
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    tasks = parser.add_subparsers(required=True,dest="task")
    for cmd,params in (("prepare","source baseline out"),("freeze","source baseline readers out"),
                       ("run","request labels source tool baseline single previous readers lock out")):
        sub = tasks.add_parser(cmd)
        for key in params.split():
            sub.add_argument(key,type=Path)
        if cmd=="run":
            sub.add_argument("--extra",type=Path)
            sub.add_argument("--common",action="store_true")
    opts = vars(parser.parse_args())
    cmd = opts.pop("task")
    if cmd=="prepare":
        cs.prepare(**opts)
    elif cmd=="freeze":
        _,digests = cs.observations(opts["source"],parse(read_file(opts["baseline"])),opts["readers"])
        write(opts["out"],digests)
    else:
        run(**opts)


if __name__=="__main__":
    main()
