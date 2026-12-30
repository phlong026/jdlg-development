"""Replay the frozen room tasks on one floor mesh, never calling a generation service."""
import argparse
from copy import deepcopy
from pathlib import Path
import tempfile

import context_readings as cr
import floorbox as fb
from harness import parse, require, write
from joint_gallery import gallery
from order_review import read_file
import studio
import whitebox as wb


def check_source(floor, rid, shot):
    source = shot["source"]
    if source==rid:
        return
    if source in ("landing","retained"):
        require(floor.get(source) and any(c["kind"]=="virtual" and c["id"]==shot["portal"]
                and c["rooms"]==[rid] for c in floor["components"]), "unverified floor access")
        return
    require(any(link["id"]==shot["portal"] and link["passage"] and link["kind"] in ("door","virtual")
                and set(link["rooms"])=={rid,source} for link in floor["links"]), "different passage")


def verify_shot(shot, group, rid):
    q, cam = shot["quality"], shot["camera"]
    portal = shot.get("portal")
    require((shot["source"]==rid and not portal) or
            (shot["source"]!=rid and portal and portal in group["openings"]), "unverified opening")
    require(q["pass"] and q["standing"] and not q["reasons"] and q["targets"] and
            1.1<=cam["Eye"][2]<=1.65 and 56<=cam["FOV"]<=96 and abs(q["pitch_deg"])<=20.00001
            and abs(q["yaw_delta_deg"])<=60.00001 and 0<=q["blank"]<=.30, "invalid pose")
    ids = set()
    for t in q["targets"]:
        require(t["index"] not in ids and t["index"] in group["expected"] and t["pass"] and t["visible"]
                and t["fraction"]==t["pixels"]/(wb.POLICY["width"]*wb.POLICY["height"])
                and .0015<=t["fraction"]<=1 and .88<=t["in_frame"]<=1 and t["unoccluded"]>=.60,
                "unverified physical subject")
        ids.add(t["index"])
    require(max(t["fraction"] for t in q["targets"])>=.02,"no primary subject")
    return ids


def audit(row):
    require(len(row["frames"])==len(row["joint"]), "different view count")
    shots = []
    for frame,group in zip(row["frames"],row["joint"]):
        require(len(frame["targets"])==len(row["points"]), "different subject count")
        ids = [p["part"] for p,t in zip(row["points"],frame["targets"]) if t["expected"]]
        if not ids or not all(ids):
            require(not group["pass"] and not group["shots"] and not group["expected"] and
                    group["reason"]=="unbound", "missing subject passed")
            continue
        require(ids==group["expected"] and len(ids)==len(set(ids)), "changed task")
        covered = set()
        require(len(group["shots"])<=3,"too many views")
        for shot in group["shots"]:
            covered.update(verify_shot(shot,group,row["id"]))
            shots.append(shot)
        require(not group["pass"] or covered==set(ids),"incomplete coverage")
    if not shots or not all(g["pass"] for g in row["joint"]):
        return False
    # Check connectivity over all original views, not just each split.
    seen = {0}
    marks = [set(s.get("landmarks",[])) for s in shots]
    for _ in shots:
        shared = set().union(*(marks[i] for i in seen))
        seen.update(i for i,m in enumerate(marks) if m & shared)
    require(len(seen)==len(shots),"no common reference")
    return studio.full(row)


def notes(row):
    info = row["context_evidence"]
    if all(g["pass"] for g in row["joint"]) and row["joint"]:
        row["explain"].pop()  # replace the local-only camera diagnosis
        row["explain"].append("各组已覆盖原计划主体，站位、占屏、裁切和遮挡均达标。")
    reasons = {g["reason"] for g in row["joint"]}
    for reason,note in (
        ("split","拆分后各镜共用同一整层模型和可见参照物，逐件验算原计划主体。"),
        ("cross","从相邻可达空间经已核开口取景，主体仍按原房间的构件编号验算。"),
        ("detail_pair","跨空间补镜只验证局部关系，未补齐整间全景。"),
        ("disconnected","镜头间缺少足够的共同可见构件。"),
        ("incomplete","在现有站位与开口范围内，暂未找到可完整覆盖主体的方案。"),
        ("search_limit","已达候选搜索上限，需进一步核查。"),
        ("split_limit","主体数量超过分镜搜索上限，保留待核。")):
        if reason in reasons:
            row["explain"].append(note)
    if info.get("zone_check"):
        row["explain"].append("复读分区重合度 %.1f%%，保留独立复测基准。"%(100*info["zone_check"]["iou"]))
    if info.get("continuous"):
        row["explain"].append("两份读图均记录连续隔断，未假定透明或可穿越。")
    if any(x["status"] in ("possible_corner","corner_frame","parallel_return") for x in info.get("edges",[])) and row["unresolved_edges"]:
        row["explain"].append("转角线型相似，缺少一致的窗扇或标注证据，保留候选。")


def attach(folder, previous, manifest, prior, row, evidence, groups):
    rid = row["id"]
    row["previous"] = {k:v for k,v in prior.items() if k not in ("previous","camera_only","construction")}
    row.update(context_evidence=evidence,joint=groups)
    if evidence.get("conflicts"):
        row["explain"].insert(0,"两份读数均指向非窗构造，需补充立面和高度，暂停采用原窗假设。")
    if evidence.get("missing"):
        row["explain"].insert(0,"连续隔断与白模不符，暂停采用当前遮挡结果。")
    if evidence.get("source_conflict"):
        row["explain"].insert(0,"借用的相邻空间仍有构造冲突，需核实通道。")
    row["context_ok"] = not any(evidence.get(k) for k in ("missing","conflicts","source_conflict"))
    row["joint_ok"] = audit(row) and row["context_ok"]
    for i,photo in enumerate(row["previous"]["photos"],1):
        name = f"{rid}-V{i}-photo.png"
        data = read_file(previous/name)
        require(photo["name"]==name and wb.sha(data)==manifest[name],"previous photo changed")
        (folder/"previous"/name).write_bytes(data)
        photo["name"] = "previous/"+name
    for i,group in enumerate(groups,1):
        for j,shot in enumerate(group["shots"],1):
            shot["name"] = wb.asset(folder,f"{rid}-V{i}-J{j}.png",shot.pop("png"))
    notes(row)


def run(request,labels,source,tool,baseline,floor,previous,readers,lock,out,extra=None,common=False):
    require(not out.exists() and not out.is_symlink(),"new output directory required")
    raw,names,locked,tool_sha,plans,inputs,rows = wb.verified_inputs(request,labels,source,tool,baseline)
    old = parse(read_file(floor/"report.json"))
    contents = read_file(previous/"report.json")
    prior = parse(contents)
    manifest = parse(read_file(previous/"manifest.json"))
    require(prior["version"]=="studio-v1" and prior["baseline"]==locked and prior["policy"]==wb.POLICY
            and prior["previous_sha256"]==wb.sha(wb.encode(old)) and manifest["report.json"]==wb.sha(contents),
            "different prior benchmark")
    pairs,hashes = cr.paired(readers,prior)
    digest = cr.receipt(previous,hashes)
    require(digest==parse(read_file(lock)),"changed detail evidence")
    source_rows, prior_rows = wb.index(old["rows"]),wb.index(prior["rows"])
    old_floors = wb.index(old["floors"])
    entries,pages,evidence,readings = {},{},{},{}
    for item,entry in zip(rows,plans):
        room = entry["room"]
        rid = room["id"]
        entries[rid] = entry
        pages.setdefault(room["plan_id"],[]).append(rid)
        reading = deepcopy(prior_rows[rid]["construction"])
        detail = {}
        if rid in pairs[0]:
            detail = cr.classify(prior_rows[rid],pairs[0][rid],pairs[1][rid])
            if detail["apron"]:
                item["apron"] = detail["apron"]
            reading["edits"] = cr.merge_edits(reading["edits"],detail)
        evidence[rid],readings[rid] = detail,reading
    require(list(entries)==list(prior_rows) and entries.keys()==source_rows.keys(),"changed room set")
    data = dict(delivery=parse(raw),rooms=rows)
    changes = [change for r in readings.values() for change in r["edits"]]
    if changes:
        data["changes"] = changes
    roles = (["links"] if extra else []) + (["common","commoncheck"] if common else [])
    require(set(roles)==prior["supplements"].keys() and (not common or extra), "missing floor references")
    refs = {}
    for role in roles:
        refs[role],receipt = fb.supplement(extra,plans,raw,names,role)
        require(receipt==prior["supplements"][role],"changed floor references")
    if common:
        data["landings"] = [dict(id=k,page_sha256=entries[ids[0]]["room"]["page_sha256"],
            survey=refs["common"][k+".png"]["polygon"],check=refs["commoncheck"][k+".png"]["polygon"])
            for k,ids in pages.items()]
    with tempfile.TemporaryDirectory(dir=out.parent) as tmp:
        folder = Path(tmp)/"bundle"
        folder.mkdir(mode=0o700)
        (folder/"previous").mkdir(mode=0o700)
        floors,scores = [],{}
        for model in studio.render(tool,tool_sha,data,pages,tmp,"--joint"):
            key = model["id"]
            page = key+".png"
            original,size = wb.page_data(source/"trace"/page,entries[pages[key][0]]["room"]["page_sha256"])
            (folder/page).write_bytes(original)
            scene = {k:v for k,v in model.items() if k!="studio"}
            current = fb.measure_floor(folder,scene,size,inputs["trace"][1][page])
            current["retained_m2"] = sum(map(fb.area,current.get("retained",[])))*current["scale"]**2
            if common:
                current["landing_iou"] = old_floors[key]["landing_iou"]
            floors.append(current)
            groups = model["studio"]["joint"]
            require(groups.keys()==set(pages[key]),"different joint rooms")
            vetoed = set()
            for rid in pages[key]:
                info = evidence[rid]
                if info.get("continuous"):
                    parts = fb.local_parts(rid,current["components"])
                    info["missing"] = cr.missing_dividers(info["continuous"],parts,current["scale"])
                if info.get("missing") or info.get("conflicts"):
                    vetoed.add(rid)
            for view in model["views"]:
                rid = view["id"]
                for g in groups[rid]:
                    for shot in g["shots"]:
                        check_source(current,rid,shot)
                sources = {s["source"] for g in groups[rid] for s in g["shots"] if s["source"]!=rid}
                if sources & vetoed:
                    evidence[rid]["source_conflict"] = sorted(sources & vetoed)
                prev = prior_rows[rid]
                row = studio.score(folder,current,model,view,entries[rid],source_rows[rid],readings[rid],prev["camera_only"])
                attach(folder,previous,manifest,prev,row,evidence[rid],groups[rid])
                scores[rid] = row
        report = dict(version="joint-v1",policy=wb.POLICY,baseline=locked,tool_sha256=tool_sha,
                      previous_sha256=digest["previous"],context=hashes,supplements=prior["supplements"],
                      floors=floors,rows=[scores[rid] for rid in entries])
        if extra:
            report["topology"] = fb.check_links(floors,refs["links"]["links"])
            report["uncertain"] = refs["links"]["uncertain"]
        write(folder/"report.json",report)
        (folder/"index.html").write_text(gallery(report),encoding="utf-8")
        write(folder/"manifest.json",{str(f.relative_to(folder)):wb.sha(f.read_bytes())
                                     for f in sorted(folder.rglob("*")) if f.is_file()})
        folder.rename(out)
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    tasks = parser.add_subparsers(required=True,dest="task")
    for cmd,params in (("prepare","previous source pdf out"),("freeze","previous source pdf readers out"),
                       ("run","request labels source tool baseline floor previous readers lock out")):
        sub = tasks.add_parser(cmd)
        for key in params.split():
            sub.add_argument(key,type=Path)
        if cmd=="run":
            sub.add_argument("--extra",type=Path)
            sub.add_argument("--common",action="store_true")
    opts = vars(parser.parse_args())
    {"prepare":cr.prepare,"freeze":cr.freeze,"run":run}[opts.pop("task")](**opts)


if __name__=="__main__":
    main()
