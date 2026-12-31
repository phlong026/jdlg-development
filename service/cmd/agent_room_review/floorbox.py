"""Replay measured rooms as shared scenes. No supplier or image-generation API."""
import argparse
import math
from pathlib import Path
import subprocess
import tempfile

from harness import parse, require, write
from order_review import read_file
import whitebox as wb
from floor_gallery import gallery

POLICY = wb.POLICY


def area(p):
    return abs(sum(a[0]*b[1]-b[0]*a[1] for a,b in zip(p,p[1:]+p[:1])))/2


def zone_iou(polygons, survey):
    """Scan the disjoint assigned patches against the independent polygon."""
    wb.simple(survey)
    inside = total = 0.
    bands = {}
    for p in polygons:
        wb.simple(p)
        for y in range(min(a[1] for a in p), max(a[1] for a in p)):
            bands.setdefault(y, []).extend(wb.intervals(p, y+.5))
    for y in range(min(a[1] for a in survey), max(a[1] for a in survey)):
        bands.setdefault(y, [])
    for y, x in bands.items():
        x.sort()
        require(all(a[1] <= b[0] for a,b in zip(x,x[1:])), "overlapping floor patches")
        z = wb.intervals(survey,y+.5)
        total += sum(r-l for l,r in x+z)
        inside += sum(max(0,min(r,v)-max(l,u)) for l,r in x for u,v in z)
    return inside/(total-inside)


def local_parts(rid, components):
    # A shared object has one physical mask but can have two face readings.
    parts = []
    for c in components:
        if c["index"] and rid in c["rooms"]:
            face = c.get("opposite",{}) if rid != c["rooms"][0] else {}
            parts.append(dict(c, **face))
    return parts


def mid(a, b):
    return [(x+y)/2 for x,y in zip(a,b)]


def confirm_identity(part, point, spans, scale):
    # Positive evidence of TWO distinct instances is required. No nearest-
    # neighbour substitution if the reference was missing, ambiguous or wrong.
    kind = point["kind"]
    if (kind not in ("door","window") or part["kind"] != kind or len(part["rooms"]) != 2
            or not point["survey"] or point["ok"]):
        return False
    local = [kind,*part["a"],*part["b"]]
    def hits(pos):
        return [i for i,c in enumerate(spans) if c[0]==kind and
                math.dist(pos,mid(c[1:3],c[3:5]))*scale <= POLICY["anchor_error_m"]]
    a,b = hits(point["point"]),hits(point["survey"])
    return len(a)==len(b)==1 and a!=b and wb.match_cuts([local],[spans[a[0]]],scale)==(1,1,1)


def same_link(link, comp, ref, scale):
    if link["kind"] != ref["kind"] or sorted(link["rooms"])!=sorted(ref["rooms"]):
        return False
    if link["passage"] != (link["kind"]!="window"):
        return False
    q = ref["point"]
    a,b = comp["a"],comp["b"]
    if ref["kind"]=="virtual":
        return math.hypot(*(max(0,min(x,y)-z,z-max(x,y))
                                              for x,y,z in zip(a,b,q)))*scale <= POLICY["anchor_error_m"]
    other = comp["opposite"]
    center = mid(mid(a,b),mid(other["a"],other["b"]))
    return math.dist(q,center)*scale <= POLICY["anchor_error_m"]


def check_links(floors, refs):
    # Multiple non-contiguous segments can describe one open interface.
    groups = {}
    for f in floors:
        components = wb.index(f["components"]) if f["components"] else {}
        for l in f["links"]:
            k = tuple(l["rooms"]) if l["kind"]=="virtual" else l["id"]
            groups.setdefault(k,[]).append((l,components[l["id"]],f["scale"]))
    matches, used, missed = [],set(),[]
    for ref in refs:
        hits = [k for k,g in groups.items() if k not in used and
                any(same_link(l,c,ref,s) for l,c,s in g)]
        if len(hits)==1:
            used.add(hits[0])
            g = groups[hits[0]]
            hit = [l["id"] for l,c,s in g if same_link(l,c,ref,s)]
            matches.append(dict(reference=ref,components=hit,
                                other_segments=[l["id"] for l,c,s in g if l["id"] not in hit]))
        else:
            missed.append(ref)
    extra = [[l["id"] for l,c,s in g] for k,g in groups.items() if k not in used]
    return dict(matches=matches,missed=missed,extra=extra)


def survey_packet(plans, raw, names, role):
    rows = wb.packet_rows(parse(raw),plans,names,"trace")["rows"]
    return dict(role=role,rooms=[{k:v for k,v in r.items() if k!="outline"} for r in rows])


def prepare(request, labels, source, tool, baseline, out):
    raw,names,_,_,plans,_,_ = wb.verified_inputs(request,labels,source,tool,baseline)
    out.mkdir(mode=0o700)
    for role in ("links","common","commoncheck"):
        sub = out/role
        sub.mkdir(mode=0o700)
        packet = survey_packet(plans,raw,names,role)
        for x in packet["rooms"]:
            f = sub/x["page"]
            if not f.exists():
                f.write_bytes(wb.page_data(source/"trace"/x["page"],x["sha"])[0])
        write(sub/"packet.json", packet)


def supplement(directory, plans, raw, names, role):
    data = read_file(directory/role/"packet.json")
    packet = survey_packet(plans, raw, names, role)
    require(parse(data)==packet, "wrong supplemental packet")
    answers = read_file(directory/role/"answers.json")
    ans = parse(answers)
    require(ans["role"]==role and ans["packet_sha256"]==wb.sha(data),"unbound supplement")
    pages = {r["page"]:r["sha"] for r in packet["rooms"]}
    sizes = {k:wb.page_data(directory/role/k,v)[1] for k,v in pages.items()}
    if role=="links":
        who = wb.index(packet["rooms"])
        for r in ans["links"]:
            a,b = r["rooms"]
            require(a!=b and who[a]["page"]==who[b]["page"] and r["kind"] in ("door","window","virtual")
                    and wb.point(r["point"],sizes[who[a]["page"]]) and r["note"], "invalid reference link")
        return ans,wb.sha(answers)
    indexed = wb.index(ans["pages"],"page")
    require(indexed.keys()==pages.keys(),"incomplete common areas")
    for k,r in indexed.items():
        p = r["polygon"]
        require(isinstance(p,list) and len(p)<=64 and all(wb.point(v,sizes[k]) for v in p)
                and all(x[0]==y[0] or x[1]==y[1] for x,y in zip(p,p[1:]+p[:1])) and r["note"],
                "invalid landing")
        if p:
            wb.simple(p)
    return indexed,wb.sha(answers)


def check_export(data, floor):
    # Compare every exported slab triangle to the repeated observations.
    s = floor["scale"]
    verts, found, group = [],{},None
    for line in data.decode("ascii").splitlines():
        if line.startswith("g "):
            group = line.split()[1]
            require(group not in found, "repeated mesh group")
            found[group] = []
        if line.startswith("v "):
            x,y,z = map(float,line.split()[1:])
            verts.append((x,-y,z))
        if line.startswith("f "):
            ids = [int(i) for i in line.split()[1:]]
            require(group and len(ids)==3 and all(1<=i<=len(verts) for i in ids),"invalid face")
            tri = [verts[i-1] for i in ids]
            found[group].append(tri)
            if group.startswith(("floor_","landing_","retained_")):
                require(all(q[2]==0 for q in tri),"non-level ground")
    for g,polys in [("floor",[c["polygon"] for c in floor["cells"]]),("landing",floor["landing"] or []),
                    ("retained",floor.get("retained",[]))]:
        tris = [t for k,v in found.items() for t in v if k.startswith(g+"_")]
        vertices = {(x,y) for p in polys for x,y in p}
        exported = {(round(x/s),round(y/s)) for t in tris for x,y,z in t}
        require(vertices==exported and all(area(t)>0 for t in tris)
                and len({tuple(sorted(t)) for t in tris})==len(tris)
                and math.isclose(sum(map(area,tris)),sum(map(area,polys))*s*s,rel_tol=1e-5,abs_tol=.0001),
                "slab export mismatch")
    for c in floor["components"]:
        if c["index"]:
            require(found.get(f'{c["kind"]}_{c["index"]}'), "component without geometry")


def measure_floor(out, model, size, scale):
    key = model["id"]
    f = {k:v for k,v in model.items() if k not in ("obj","overview","views","parts")}
    f.update(page=key+".png",size=size,scale=scale)
    f["obj"] = wb.asset(out,key+"-floor.obj",model["obj"],False)
    f["overview"] = wb.asset(out,key+"-floor.png",model["overview"])
    check_export(read_file(out/f["obj"]),f)
    f["overlap_m2"] = f["added_m2"] = f["disputed_m2"] = f["area_m2"] = 0.
    require(len(f["cells"])==len(f["owners"]), "missing assignment")
    for c,i in zip(f["cells"],f["owners"]):
        n = len(c["rooms"])
        a = area(c["polygon"])*scale**2
        f["area_m2"] += a
        f["overlap_m2"] += max(n-1,0)*a
        if not n:
            f["added_m2"] += a
        if i<0:
            f["disputed_m2"] += a
        else:
            require(i in c["rooms"]+c["fitted"],"unknown zone")
    f["landing_m2"] = sum(map(area,f["landing"] or []))*scale**2
    return f


def room_score(out, floor, model, view, entry, prev):
    room = entry["room"]
    rid = room["id"]
    require(rid==view["id"] and entry["review_key"]==view["review_key"]
            and prev["page"]==floor["page"] and prev["scale"]==floor["scale"],"changed room or scale")
    control, scale = room["control"], floor["scale"]
    require(control["polygon"]==prev["polygon"] and len(control["views"])==len(view["frames"])
            and len(prev["frames"])==len(view["frames"]) and control["mode"]==prev["mode"],"changed scope")
    row = dict(prev, overview=floor["overview"],obj=floor["obj"],previous=prev,frames=[],issues=[])
    del row["parts"],row["floor_mesh_m2"]
    zone = [c["polygon"] for c,i in zip(floor["cells"],floor["owners"]) if i>=0 and floor["rooms"][i]==rid]
    row["zone"] = zone
    row["zone_iou"] = zone_iou(zone,row["survey_polygon"])
    parts = local_parts(rid,floor["components"])
    anchors = control["views"][0]["camera"]["targets"]
    points = wb.assign(anchors,[p["survey"] for p in prev["points"]],parts,scale)
    row["points"] = points
    issues = row["issues"]
    openings = row["survey_openings"]
    cuts = [[c["kind"],*c["a"],*c["b"]] for c in parts if c["kind"] in ("door","window")]
    row["matched"],row["measured"],row["reference"] = wb.match_cuts(cuts,openings,scale)
    for p in points:
        p["instance_ok"] = p["ok"]
        if p["part"]:
            c = parts[p["part"]-1]
            p.update(part=c["index"], component=c["id"])
            if (sum(t["kind"]==p["kind"] for t in points)==1 and confirm_identity(c,p,openings,scale) and
                    any(l["id"]==c["id"] and (l["kind"]=="window" or l["passage"]) for l in floor["links"])):
                p["instance_ok"] = True
                issues.append(f'编号 {c["id"]} 的洞口与计划点相符。原复测点指向另一处同类洞口，固定基准仍记分歧。')
    same_scale = abs(scale/row["survey_scale"]-1)<=POLICY["scale_relative_error"]
    same_cuts = row["matched"]==row["measured"]==row["reference"]
    if not same_scale:
        issues.append("标尺偏差超限。")
    if not same_cuts:
        issues.append("门窗数量或端点有分歧，需查原图与局部构造。")
    if row["zone_iou"]<POLICY["outline_iou"]:
        issues.append("计入本房柜体并去除重复面积后，分区与独立复测的重合仍低于 90%。")
    elif row["iou"]<POLICY["outline_iou"]:
        issues.append("计入本房柜体并去重后，分区重合达到 90%。原轮廓分数保留。")
    if any(not p["instance_ok"] for p in points):
        issues.append("仍有目标缺少对应实物或未能与复测点对齐。")
    if any(c[0]=="unknown" for c in row["cuts"]):
        issues.append("有未确认的边界，图中留空不能据此认定可直接通行。")
    if any((l["kind"] in ("virtual","door") and not l["passage"]) and rid in l["rooms"] for l in floor["links"]):
        issues.append("关联开口存在遮挡，通行待核。")
    for i,(v,f) in enumerate(zip(control["views"],view["frames"]),1):
        require(len(f["pixels"])==len(model["parts"])+1,"surface count mismatch")
        tag = f"{rid}-V{i}"
        measured = wb.camera_row(out,tag+".png",v["camera"],f,points,scale)
        require(measured["extrinsics"]==prev["frames"][i-1]["extrinsics"],"different fixed camera")
        trial = wb.pitch_trial(out,tag+"-pitch.png",v["camera"],f,points,scale,measured)
        if trial:
            measured["alternate"] = trial
        if not measured["ok"]:
            issues.append(f"第 {i} 镜机位受阻或计划目标未充分入镜。")
        # Count only objects exclusive to other rooms. Shared openings are
        # visible from both sides and are not themselves evidence of depth.
        measured["other_pixels"] = {c["id"]:f["pixels"][c["index"]] for c in floor["components"]
            if rid not in c["rooms"] and c["index"] and f["pixels"][c["index"]]>0}
        row["frames"].append(measured)
    row["camera_ok"] = all(v["ok"] for v in row["frames"])
    row["trial_camera_ok"] = all(v.get("alternate",v)["ok"] for v in row["frames"])
    full = row["mode"] in ("single","joint")
    row["plan_ok"] = bool(same_scale and same_cuts and points and row["iou"]>=POLICY["outline_iou"]
                          and all(p["ok"] for p in points))
    row["ok"] = full and row["plan_ok"] and row["camera_ok"]
    row["zone_plan_ok"] = bool(same_scale and same_cuts and points and row["zone_iou"]>=POLICY["outline_iou"]
                               and all(p["ok"] for p in points))
    row["instance_plan_ok"] = bool(same_scale and same_cuts and points and row["zone_iou"]>=POLICY["outline_iou"]
                                   and all(p["instance_ok"] for p in points))
    row["instance_ok"] = full and row["instance_plan_ok"] and row["camera_ok"]
    if not full:
        issues.append("仅核对局部，不计整间。")
    if not row["boundary_ok"] and not any(c[0]=="unknown" for c in row["cuts"]):
        issues.append("两份原始读数对柜前或开放分界的划法不同，仍需核对。")
    if not issues:
        issues.append("固定检查项均达标。尚未验证标高、材质或装修效果。")
    return row


def previous_rows(previous, locked, out):
    manifest = parse(read_file(previous/"manifest.json"))
    def checked(name):
        require(Path(name).name==name,"invalid file")
        data = read_file(previous/name)
        require(wb.sha(data)==manifest[name],"changed prior file")
        return data
    report = parse(checked("report.json"))
    require(report["baseline"]==locked and report["policy"]==POLICY and
            report["version"]==POLICY["version"],"different prior report")
    rows = wb.index(report["rows"])
    (out/"previous").mkdir(mode=0o700)
    for r in rows.values():
        for i,f in enumerate(r["frames"],1):
            name = f["name"]
            require(name==f'{r["id"]}-V{i}.png',"invalid previous frame")
            (out/"previous"/name).write_bytes(checked(name))
            f["name"] = "previous/"+name
            f.pop("alternate",None)
    return rows


def run(request, labels, source, tool, baseline, previous, out, extra=None, common=False):
    raw,names,locked,tool_sha,plans,inputs,rows = wb.verified_inputs(request,labels,source,tool,baseline)
    pages, entries = {},{}
    for ent in plans:
        r = ent["room"]
        entries[r["id"]] = ent
        pages.setdefault(r["plan_id"],[]).append(r["id"])
    request_data = dict(delivery=parse(raw),rooms=rows)
    hashes, supplements = {},{}
    if extra:
        for role in (("links","common","commoncheck") if common else ("links",)):
            supplements[role],hashes[role] = supplement(extra,plans,raw,names,role)
    if common:
        require(extra is not None,"missing independent common areas")
        request_data["landings"] = [dict(id=k,page_sha256=entries[ids[0]]["room"]["page_sha256"],
                survey=supplements["common"][k+".png"]["polygon"],
                check=supplements["commoncheck"][k+".png"]["polygon"]) for k,ids in pages.items()]
    encoded = wb.encode(request_data)
    require(len(encoded)<=1<<20 and not out.exists() and not out.is_symlink(),"oversize batch or existing output")
    with tempfile.TemporaryDirectory(dir=out.parent) as tmp:
        folder = Path(tmp)/"bundle"
        folder.mkdir(mode=0o700)
        old = previous_rows(previous,locked,folder)
        require(old.keys()==entries.keys(),"prior room list changed")
        results, floors = {},[]
        with tempfile.TemporaryFile(dir=tmp) as stream:
            subprocess.run([str(tool.resolve()),"--floorbox"],input=encoded,stdout=stream,check=True,timeout=600)
            require(wb.sha(read_file(tool))==tool_sha,"renderer changed during run")
            stream.seek(0)
            for k,ids in pages.items():
                model = parse(stream.readline())
                require(model["id"]==k and model["rooms"]==sorted(ids),"incomplete or mixed floor")
                views = wb.index(model["views"])
                require(set(ids)==views.keys(),"wrong views")
                page = k+".png"
                original,size = wb.page_data(source/"trace"/page,entries[ids[0]]["room"]["page_sha256"])
                (folder/page).write_bytes(original)
                floor = measure_floor(folder,model,size,inputs["trace"][1][page])
                if common:
                    a,b = [supplements[role][page]["polygon"] for role in ("common","commoncheck")]
                    floor["landing_iou"] = wb.overlap(a,b) if a and b else None
                floors.append(floor)
                for rid in ids:
                    prev = old[rid]
                    a,b = [inputs[role][0][rid] for role in wb.ROLES]
                    require(prev["label"]==names[rid] and prev["cuts"]==a["cuts"] and prev["furniture"]==a["furniture"]
                            and prev["survey_polygon"]==b["polygon"] and prev["survey_openings"]==b["openings"]
                            and prev["survey_scale"]==inputs["survey"][1][page]
                            and [p["survey"] for p in prev["points"]]==b["points"]
                            and prev["iou"]==wb.overlap(prev["polygon"],b["polygon"]),"prior evidence mismatch")
                    results[rid] = room_score(folder,floor,model,views[rid],entries[rid],prev)
            require(not stream.read(1),"unexpected extra floor")
        report = dict(version="floorbox-v1",policy=POLICY,tool_sha256=tool_sha,baseline=locked,
                      supplements=hashes,floors=floors,rows=[results[r] for r in entries])
        if extra:
            report["topology"] = check_links(floors,supplements["links"]["links"])
            report["uncertain"] = supplements["links"]["uncertain"]
        report["fixed_delta"] = wb.difference(dict(baseline=locked,rows=list(old.values())),report)
        write(folder/"report.json",report)
        (folder/"index.html").write_text(gallery(report),encoding="utf-8")
        write(folder/"manifest.json",{str(f.relative_to(folder)):wb.sha(f.read_bytes())
                                     for f in sorted(folder.rglob("*")) if f.is_file()})
        folder.rename(out)
    return report


if __name__=="__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    modes = parser.add_subparsers(dest="mode",required=True)
    for func,fields in [(prepare,"request labels source tool baseline out"),
                        (run,"request labels source tool baseline previous out")]:
        sub = modes.add_parser(func.__name__)
        for field in fields.split():
            sub.add_argument(field,type=Path)
        if func==run:
            sub.add_argument("--extra",type=Path)
            sub.add_argument("--common",action="store_true")
        sub.set_defaults(func=func)
    args = vars(parser.parse_args())
    args.pop("mode")
    args.pop("func")(**args)
