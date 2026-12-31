"""Audit archived 3D views and search geometric alternatives without rendering.

All decisions are preflight-only. Keep the archival photographs, model and
approvals separate from an alternative proposal, including when it adds views.
"""
import argparse
from collections import Counter
from itertools import combinations, product
import math
from pathlib import Path

from harness import parse, require, write
from order_review import read_file
import construction
import context_readings
import finish_material as material
import finish_route
import finish_scene
import floorbox
import joint
import scene_recovery as recovery
import scene_reframe
import whitebox as wb


def recheck_zone(row):
    """Two independent local readings must also match the assigned patches."""
    out = dict(previous=row["zone_iou"], resolved=False)
    if row["zone_iou"] >= wb.POLICY["outline_iou"]:
        return out
    reads = row["context_evidence"].get("observations",[])
    if len(reads) != 2 or not all(r["id"]==row["id"] and r["zone"] for r in reads):
        return out
    a,b = [r["zone"] for r in reads]
    scores = [floorbox.zone_iou(row["zone"],v) for v in (a,b)]
    agreement = wb.overlap(a,b)
    ok = (min(scores+[agreement]) >= wb.POLICY["outline_iou"] and
          row["matched"]==row["measured"]==row["reference"] and not row["boundary_conflict"] and
          abs(row["scale"]/row["survey_scale"]-1) <= wb.POLICY["scale_relative_error"] and
          row["points"] and all(p["semantic_ok"] for p in row["points"]))
    return dict(out, readings=scores, agreement=agreement, resolved=bool(ok))


def _opposite(edge,parts,scale):
    # Each inside face points clockwise on paper. Parallel offset lines
    # alone are not enough. Require opposite orientation and no other match.
    a,b = edge["a"],edge["b"]
    if (a[0]==b[0]) == (a[1]==b[1]):
        return None
    k = int(a[0]==b[0])
    n = 1-k
    sign = (1 if b[k]>a[k] else -1)*(1 if k else -1)
    candidates = []
    for q in parts:
        x,y = q["a"],q["b"]
        if (q["kind"] not in ("unknown","door","window","wall","virtual") or
                set(q["rooms"]).intersection(edge["rooms"]) or x[n]!=y[n] or
                (b[k]-a[k])*(y[k]-x[k])>=0):
            continue
        gap = sign*(x[n]-a[n])*scale
        if .035 <= gap <= .35 and max(abs(x[k]-b[k]),abs(y[k]-a[k]))*scale <= .15:
            candidates.append(q)
    return candidates[0] if len(candidates)==1 else None


def _documented_window(floor,rid,line,item):
    # Only reuse an existing two-sided instance. Even a strong independent
    # reading does not insert a missing aperture into the measured floor.
    readings = item.get("readings",[])
    if (item.get("status")!="window" or len(readings)!=2 or len(item["tracks"])<2 or
            not all(x and x[0]=="window" and x[5] in ("sash","label") and
                    context_readings.same_segment(line,x,floor["scale"]) for x in readings)):
        return None
    matches = []
    for p in floor["components"]:
        if (p["kind"]!="window" or p["index"]<=0 or not p.get("opposite") or
                len(p["rooms"])!=2 or rid not in p["rooms"]):
            continue
        face = p if p["rooms"][0]==rid else p["opposite"]
        if (context_readings.same_segment(line,["window",*face["a"],*face["b"]],floor["scale"]) and
                any(q["id"]==p["id"] and q["kind"]=="window" and not q["passage"] and
                    q["rooms"]==p["rooms"] for q in floor.get("links",[]))):
            matches.append(p["id"])
    return matches[0] if len(matches)==1 else None


def boundaries(row,floor):
    parts = wb.index(floor["components"])
    scale = floor["scale"]
    result = []
    for key in row["unresolved_edges"]:
        part = parts[key]
        require(part["kind"]=="unknown" and row["id"] in part["rooms"],"wrong unresolved boundary")
        line = ["unknown", *part["a"], *part["b"]]
        options = [e for e in row["context_evidence"].get("edges",[])
                   if context_readings.same_segment(line,e["cut"],scale)]
        item = options[0] if len(options)==1 else {}
        reads = item.get("readings",[None,None])
        opposite = _opposite(part,parts.values(),scale)
        if opposite and _opposite(opposite,parts.values(),scale)!=part:
            opposite = None
        pair = opposite["id"] if opposite else None
        a,b = part["a"],part["b"]
        side = ("右" if b[1]>a[1] else "左") if a[0]==b[0] else ("上" if b[0]>a[0] else "下")
        length = round(math.dist(a,b)*scale,2)
        ids = " / ".join(sorted((key,pair))) if pair else key
        label = f"{ids}（图纸{side}侧，约 {length:.2f} 米）"
        reason = item.get("status","unresolved")
        if pair:
            ask = "请两侧共用一份剖面，标注分隔类型、厚度、完成高度和通行开口位置。"
        elif reason=="possible_corner":
            ask = "请提供转角窗详图或门窗表，标出本段窗宽、窗台高、过梁高和转角有无立柱。"
        elif reason=="needs_height":
            ask = "请补剖面，说明围护高度、厚度、固定方法和收口。"
        elif row.get("mode")=="detail":
            ask = "请补立面和支承节点，区分封窗、栏杆或矮墙，标出高度与设备后方的固定面。"
        else:
            ask = "请在立面或剖面中确认是否敞开，标出实墙、栏杆或玻璃的起止位置和高度。"
        confirmed = _documented_window(floor,row["id"],line,item)
        result.append(dict(id=key,a=a,b=b,side=side,length_m=length,opposite=pair,
                           readings=reads,tracks=item.get("tracks",[]),reason=reason,
                           resolved=bool(confirmed),bound_window=confirmed,question="" if confirmed else label+ask))
    return result


def covers(shots, expected):
    """Distinct full observations with shared physical landmarks. No pooled fragments."""
    if not shots or set(expected) != {t for s in shots for t in s["targets"]}:
        return False
    for a,b in combinations(shots,2):
        c,d = a["camera"],b["camera"]
        angle = math.remainder(recovery.heading(c)[0]-recovery.heading(d)[0],math.tau)
        if (math.dist(c["Eye"][:2],d["Eye"][:2]) < .18 and abs(c["Eye"][2]-d["Eye"][2]) < .18 and
                abs(math.degrees(angle)) < 12):
            return False
    seen = {0}
    for _ in shots:
        marks = {p for j in seen for p in shots[j]["landmarks"]}
        seen.update(j for j,s in enumerate(shots) if marks.intersection(s["landmarks"]))
    return len(shots)==len(seen)


def decision(original_clear,blockers):
    if blockers:
        return "blocked"
    return "original_clear" if original_clear else "alternative_clear"


def _archive(folder, view, floor, ledger, targets):
    key = view["id"]
    channels = dict(view["passes"], __scene_support=view["support"])
    require(set(channels)=={"__studio","__studio_instance","__studio_depth","__scene_support"},
            "missing archive channel")
    wb.page_data(folder/(key+".png"),view["whitebox_sha256"])
    for name, ref in channels.items():
        require(ref["file"]==key+name+".png","unbound channel")
        _,size = wb.page_data(folder/ref["file"],ref["sha256"])
        require(tuple(size)==material.SIZE,"wrong channel resolution")
    support,ids = [material._read_png(folder/channels[name]["file"]).convert("I")
                   for name in ("__scene_support","__studio_instance")]
    counts = Counter(ids.getdata())
    require(view["background"]==counts[0]/recovery.AREA,"different background")
    kinds = {c["index"]:c["kind"] for c in floor["components"] if c["index"]>0}
    faces = {int(i):v for i,v in view["surfaces"].items()}
    require(set(faces)<=set(kinds) and all(sum(faces.get(i,{}).get("parts",{}).values())==counts[i] for i in kinds),
            "changed surface inventory")
    previous = wb.index(view["subjects"],"index") if view["subjects"] else {}
    require(set(targets)==set(previous),"changed target set")
    for i in targets:
        scene_reframe.check_blockers(faces[i],i)
    evidence = finish_scene.visibility(support,ids,ledger["decorations"],targets)
    finish_scene.assess_subjects(evidence,faces,{i:v["original"] for i,v in previous.items()},kinds,recovery.AREA)
    require(all(view[k]==v for k,v in evidence.items()),"different subject or decoration evidence")
    flags = view["review"]
    require(("background" in flags)==(view["background"]>.30) and
            ("upstream_view" in flags)==(not view["planned"] or not view["joint_ok"]) and
            ("unresolved_edges" in flags)==bool(view["unresolved_edges"]),"different archive gating")
    if evidence["insufficient"] or not evidence["primary"] or evidence["obscured"]:
        require("subject_visibility" in flags,"missing visibility blocker")
    marks = sorted(p["index"] for p in floor["components"] if p["index"]>0 and view["room"] in p["rooms"]
                   and counts[p["index"]]*200>=recovery.AREA)
    return dict(id=key, camera=view["camera"], targets=targets, landmarks=marks, review=flags,
                kind="archived_alternative" if key.endswith("-alternative") else "archived",
                source=view["source"], portal=view["portal"], background=view["background"],
                subjects=evidence["subjects"],insufficient=evidence["insufficient"],
                support_sha256=view["support"]["sha256"],
                instance_sha256=channels["__studio_instance"]["sha256"])

def _options(report):
    return [dict(q,targets=report["targets"],kind="geometric",id="")
            for q in report["measured"] if q["pass"]]


def _repair(floor,ledger,mesh,row,targets,requested,tool):
    args = floor,ledger,mesh,row["id"]
    attempts = [recovery.search(*args,targets,requested,tool)]
    possible = [[q] for q in _options(attempts[0])]
    if not possible and 2 <= len(targets) <= 3:
        split = [recovery.search(*args,[t],requested,tool) for t in targets]
        attempts.extend(split)
        possible.extend(list(combo) for combo in product(*map(_options,split)) if covers(combo,targets))
    return attempts,possible


def _questions(row,edges,attempts,blockers,parts):
    questions = [e["question"] for e in edges if not e["resolved"]]
    if "detail_only" in blockers:
        laundry = any(p["kind"] in ("washer","dryer") for p in row["points"])
        extra = "核实洗烘设备背后支承、排水位置和安装净距。" if laundry else "标出可站立区域和固定设施位置。"
        questions.append("请补全景与进出通道的资料，"+extra)
    if "unbound_subject" in blockers:
        missed = [p["kind"] for p in row["points"] if not p["semantic_ok"]]
        label = "窗洞" if "window" in missed else "目标构件"
        questions.append(f"请标出{label}的定位尺寸和所属墙段，核对门窗表与平面图的数量差。")
    if "zone_mismatch" in blockers:
        questions.append("请标出分区边线和嵌入柜体的归属，给出两个端点的定位尺寸。")
    if "search_limit" in blockers:
        questions.append(f"请将超出单次搜索上限的构件分为每组至多 {recovery.MAX_SUBJECTS} 件，标出各组共用参照物后复验。")
    if "camera_coverage" in blockers and attempts:
        hidden = set()
        for task in attempts:
            for probe in task["measured"]:
                for i,obstacles in probe["blockers"].items():
                    if int(i) not in probe["insufficient"]:
                        continue
                    hidden.update(int(j) for j in obstacles if int(j) in parts)
        targets = sorted({parts[i]["id"] for a in attempts for i in a["targets"]})
        dividers = {p["id"] for i,p in parts.items() if p["kind"]=="partition" and
                    row["id"] in p["rooms"] and (i in hidden or row["context_evidence"].get("continuous"))}
        if dividers:
            questions.append("请补"+"、".join(sorted(dividers))+"的分隔详图，注明实墙或玻璃、净高、门扇与可通行缺口，"
                             "以复验"+"、".join(targets)+"的可见范围。")
        else:
            questions.append("请提供可站立区域及通道净宽，核对"+"、".join(targets)+"的安装位置与可用拍摄方向。")
    if blockers and not questions:
        questions.append("请补标注分隔与通行位置的平面及立面，核对可站立区域和目标构件。")
    return questions


def _room(row,floor,ledger,mesh,views,folder,source,manifest,scene_sha,tool):
    def read_view(key,shot,planned,valid,targets,requested):
        rid = row["id"]
        view = views[key]
        require((view["room"],view["floor"],view["joint_ok"],view["planned"],view["camera"],
                 view["source"],view["portal"],view["unresolved_edges"])==
                (rid,floor["id"],valid,planned,shot["camera"],shot.get("source",rid),shot.get("portal"),
                 row["unresolved_edges"]),"changed camera or room")
        require(view["source_whitebox_sha256"]==manifest[key+".png"],"wrong source camera")
        wb.page_data(source/(key+".png"),view["source_whitebox_sha256"])
        record = _archive(folder,view,floor,ledger,targets)
        improved = None
        proposal = view.get("reframe",{})
        if proposal.get("status")=="verified_alternative":
            alt = proposal["view"]
            require(alt["id"]==key+"-alternative" and not alt["ready"] and proposal["diagnostic_only"] and
                    all(alt[k]==view[k] for k in ("floor","room","planned","joint_ok","source","portal",
                                                  "unresolved_edges")) and
                    alt["camera"] in scene_reframe.candidates(view,floor,ledger) and
                    recovery.allowed(alt["camera"],requested),
                    "unbound alternate")
            improved = _archive(folder,alt,floor,ledger,targets)
            require(not set(alt["review"])-{"upstream_view","unresolved_edges"},"invalid archived alternative")
        return record,improved

    return assess_room(row,floor,ledger,mesh,scene_sha,tool,boundaries(row,floor),read_view)


def assess_room(row,floor,ledger,mesh,scene_sha,tool,edges,read_view):
    rid = row["id"]
    valid = finish_route.valid_room(row)
    zone = recheck_zone(row)
    parts = {p["index"]:p for p in floor["components"] if p["index"]>0}
    records, alternatives, attempts, blockers = [],[],[],[]
    options = []
    unresolved = [e["id"] for e in edges if not e["resolved"]]
    if unresolved:
        blockers.append("unresolved_edges")
    if not row["context_ok"] or row["boundary_conflict"]:
        blockers.append("construction_conflict")
    if row["mode"] not in ("single","joint"):
        blockers.append("detail_only")
    if not row["semantic_plan_ok"] and not zone["resolved"]:
        if row["zone_iou"]<wb.POLICY["outline_iou"]:
            blockers.append("zone_mismatch")
        if row["matched"]!=row["measured"] or row["matched"]!=row["reference"] or any(
                not p["semantic_ok"] for p in row["points"]):
            blockers.append("unbound_subject")
        if not any(k in blockers for k in ("unbound_subject","zone_mismatch")):
            blockers.append("plan_conflict")
    metadata = {key:(shot,planned) for key,shot,planned in finish_route.views(row)}
    for i,group in enumerate(row["joint"],1):
        for j in range(max(1,len(group["shots"]))):
            key = f"{rid}-V{i}-"+("J"+str(j+1) if group["shots"] else "photo")
            shot,planned = metadata[key]
            if planned:
                joint.check_source(floor,rid,shot)
            targets = [t["index"] for t in shot["quality"]["targets"]]
            if group["reason"]=="unbound":
                require(not group["shots"] and not group["expected"] and not targets and
                        not shot["quality"]["pass"] and shot["quality"]["reasons"]==["unbound"],
                        "invalid unbound group")
            else:
                require(targets and all(t in group["expected"] and rid in parts[t]["rooms"] for t in targets),
                        "subject outside original group")
            record,improved = read_view(key,shot,planned,valid,targets,row["frames"][i-1]["extrinsics"])
            record.setdefault("standing",shot["quality"]["standing"])
            record.update(planned=planned,
                          component_ids=[parts[i]["id"] for i in targets])
            records.append(record)
            if not targets:
                blockers.append("unbound_subject")
                options.append([])
                continue
            flagged = set(record["review"])-{"upstream_view","unresolved_edges"}
            acceptable = planned and record["standing"] and not flagged
            choices = [[record]] if acceptable else []
            if improved is not None:
                alternatives.append(improved)
                if planned:
                    choices.append([improved])
            if not choices and not flagged-{"background","subject_visibility","standing"} and record["source"]==rid:
                if len(targets)>recovery.MAX_SUBJECTS:
                    blockers.append("search_limit")
                    options.append([])
                    continue
                searches,choices = _repair(floor,ledger,mesh,row,targets,row["frames"][i-1]["extrinsics"],tool)
                if not choices:
                    blockers.extend(reason for task in searches for reason in task.get("review",[]))
                    blockers.extend(reason for task in searches for q in task["measured"]
                                    for reason in q.get("review",[]))
                choices = [[dict(frame,id=f"{key}-G{m+1}",source=rid,portal=None,
                                 component_ids=[parts[t]["id"] for t in frame["targets"]])
                            for m,frame in enumerate(bundle)] for bundle in choices]
                attempts.extend(searches)
            elif not choices:
                blockers.extend(sorted(flagged))
            options.append(choices)
    original_clear = valid and all(not v["review"] for v in records)
    expected = sorted({t for g in row["joint"] for t in g["expected"] or []})
    selected = []
    if all(options) and math.prod(map(len,options))<=4096:
        for choice in product(*options):
            proposed = [s for bundle in choice for s in bundle]
            if covers(proposed, expected):
                selected=proposed
                break
    if not selected:
        blockers.append("camera_coverage")
    if not valid and not blockers and not (attempts or zone["resolved"]):
        blockers.append("upstream_view")
    blockers = sorted(set(blockers))
    status = decision(original_clear,blockers)
    return dict(id=rid,label=row["label"],floor=floor["id"],scene_sha256=scene_sha,
                page_sha256=ledger["page_sha256"],original_clear=original_clear,
                rechecked_clear=not blockers,status=status,blockers=blockers,
                questions=_questions(row,edges,attempts,blockers,parts),edges=edges,
                views=records,alternatives=alternatives,selected=selected,searches=attempts,
                evidence=dict(zone=zone,joint_ok=valid,mode=row["mode"],required=expected,
                    continuous_dividers=row["context_evidence"].get("continuous",[])))


def recheck(joint_dir,scene_dir,scene_sha,geometry_tool):
    source,folder,tool = map(Path,(joint_dir,scene_dir,geometry_tool))
    raw = read_file(folder/"scene.json")
    require(wb.sha(raw)==scene_sha,"scene digest mismatch")
    scene = parse(raw)
    require(scene["version"]==finish_scene.VERSION and scene["diagnostic_only"] and
            not scene["prepared_sha256"],"full archive required")
    report = read_file(source/"report.json")
    manifest = parse(read_file(source/"manifest.json"))
    review_sha = wb.sha(report)
    require(review_sha==scene["review_sha256"]==manifest["report.json"],"different review digest")
    data = parse(report)
    require(data["version"]=="joint-v1" and data["policy"]==wb.POLICY,"different review policy")
    roles = [data["context"][k] for k in context_readings.ROLES]
    require(all(len({r[k] for r in roles})==len(roles) for k in ("packet","answers")),
            "duplicate independent readings")
    rows,views,ledgers = wb.index(data["rows"]),wb.index(scene["views"]),wb.index(scene["floors"])
    require(all(k.isascii() and k.isalnum() for k in rows) and
            wb.index(data["floors"]).keys()==ledgers.keys(),"different archive coverage")
    tool_sha = wb.sha(read_file(tool))
    results = []
    for floor in data["floors"]:
        fid = floor["id"]
        ledger = ledgers[fid]
        require(fid.isascii() and fid.isalnum() and floor["page"]==fid+".png" and
                floor["obj"]==fid+"-floor.obj","unexpected floor key")
        mesh = read_file(source/floor["obj"])
        require(wb.sha(mesh)==manifest[floor["obj"]]==ledger["source_sha256"] and
                manifest[floor["page"]]==ledger["page_sha256"] and
                wb.page_data(source/floor["page"],ledger["page_sha256"])[1]==floor["size"],"unbound floor")
        for rid in floor["rooms"]:
            row = rows[rid]
            require(row["page"]==floor["page"] and row["scale"]==floor["scale"],"changed floor binding")
            results.append(_room(row,floor,ledger,mesh,views,folder,source,manifest,scene_sha,tool))
    checked = [v for r in results for v in r["views"]]
    require(wb.index(results).keys()==rows.keys() and wb.index(checked).keys()==views.keys(),
            "incomplete archive coverage")
    require(wb.sha(read_file(tool))==tool_sha and read_file(folder/"scene.json")==raw and
            read_file(source/"report.json")==report,"changed recheck inputs")
    pending = [e for r in results for e in r["edges"] if not e["resolved"]]
    clear = sum(r["rechecked_clear"] for r in results)
    summary = dict(rooms=len(results),views=len(checked),targets=sum(len(v["targets"]) for v in checked),
                   insufficient=sum(len(v["insufficient"]) for v in checked),
                   original_clear=sum(r["original_clear"] for r in results),rechecked_clear=clear,
                   still_blocked=len(results)-clear,verified_alternatives=sum(len(r["alternatives"]) for r in results),
                   unresolved_edges=len(pending),joint_ok=sum(r["evidence"]["joint_ok"] for r in results),
                   new_geometry_shots=sum(s.get("kind")=="geometric" for r in results for s in r["selected"]),
                   needs_review=sum(bool(v["review"]) for v in checked))
    return dict(version="scene-recheck-v1",scene_sha256=scene_sha,review_sha256=review_sha,
                geometry_tool_sha256=tool_sha,summary=summary,rooms=results,diagnostic_only=True,
                imagegen_calls=0,renders=0,acceptance_receipts=0)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for key in ("joint_dir","scene_dir","scene_sha","out"):
        parser.add_argument(key)
    parser.add_argument("--geometry-tool",required=True,type=Path)
    args = parser.parse_args()
    out = Path(args.out)
    require(not out.exists() and not out.is_symlink() and out.parent.is_dir() and
            all(Path(p).resolve() not in out.resolve().parents for p in (args.joint_dir,args.scene_dir)),
            "choose a new output outside the archives")
    result = recheck(args.joint_dir,args.scene_dir,args.scene_sha,args.geometry_tool)
    write(out,result)
    print(wb.sha(read_file(out)))


if __name__=="__main__":
    main()
