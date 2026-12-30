"""Collect and cross-check independent construction observations, without evaluation labels."""
from pathlib import Path
import subprocess
import math

import whitebox as wb
from harness import parse, require, write
from order_review import read_file

ROLES = ("detail", "verify")


def tasks(row):
    result = []
    if any(v[0] in ("window","unknown") for v in row["cuts"]):
        result.append("envelope")
    if any(v[0]=="partition" for v in row["furniture"]):
        result.append("internal")
    if any(v[0]=="table" for v in row["furniture"]):
        result.append("table")
    if any(v[0]=="open" for v in row["cuts"]):
        result.append("zone")
    return result


def packet(source,role,locked):
    folder = source/"trace"
    data = read_file(folder/"answers.json")
    trace = parse(data)
    raw = read_file(folder/"packet.json")
    require(wb.sha(data)==locked["answers"]["trace"] and wb.sha(raw)==trace["packet_sha256"],
            "trace changed before semantic review")
    index = wb.index(trace["rows"])
    rows = [{k:r[k] for k in ("id","page","label","box","sha")} |
            {"tasks":tasks(index[r["id"]])} for r in parse(raw)["rows"]]
    return dict(role=role,rooms=rows)


def prepare(source,baseline,out):
    locked = parse(read_file(baseline))
    out.mkdir(mode=0o700)
    for role in ROLES:
        d=out/role
        d.mkdir(mode=0o700)
        req=packet(source,role,locked)
        for r in req["rooms"]:
            page=r["page"]
            require(Path(page).name==page, "unexpected sheet")
            if not (d/page).exists():
                (d/page).write_bytes(wb.page_data(source/"trace"/page,r["sha"])[0])
        write(d/"packet.json",req)


def validate(record, room, size):
    fields = {"envelope": {"window","corner_glass","guard","curtain_wall","unknown"},
              "internal": {"door","gap"}, "table": {"composite","plain","round"}}
    require(set(record)==set(fields)|{"id","note","zone"} and isinstance(record["note"],str)
            and len(record["note"])<=1000, "unexpected construction fields")
    for key in (*fields,"zone"):
        items = record[key]
        require(isinstance(items,list) and len(items)<=128 and (not items or key in room["tasks"]),
                "observation outside assignment")
        if key=="zone":
            require(all(wb.point(q,size) for q in items), "invalid zone")
            if items:
                wb.simple(items)
            continue
        for x in items:
            require(isinstance(x,list) and len(x)==(5 if key=="table" else 6) and x[0] in fields[key]
                    and wb.point(x[1:3],size) and wb.point(x[3:5],size), "invalid feature")
            if key=="table":
                require(x[1]<x[3] and x[2]<x[4], "invalid table")
            else:
                allowed = ("frame","unclear") if key=="internal" else ("frame","label","curtain","parallel","unclear")
                require(x[5] in allowed and (x[1]==x[3]) != (x[2]==x[4]), "invalid span")


def observations(source, locked, readers):
    pairs, digests = [], {}
    for role in ROLES:
        d = readers/role
        raw, data = read_file(d/"packet.json"), read_file(d/"answers.json")
        packet_in, ans = parse(raw), parse(data)
        require(packet_in==packet(source,role,locked) and ans["packet_sha256"]==wb.sha(raw)
                and ans["role"]==role,"stale semantic observations")
        rows, sizes = wb.index(ans["rows"]), {}
        require(rows.keys()==wb.index(packet_in["rooms"]).keys(),"incomplete semantic readings")
        for room in packet_in["rooms"]:
            page = room["page"]
            require(Path(page).name==page, "invalid sheet")
            if page not in sizes:
                sizes[page] = wb.page_data(d/page,room["sha"])[1]
            validate(rows[room["id"]], room, sizes[page])
        pairs.append(rows)
        digests[role] = wb.sha(data)
    return pairs,dict(trace=locked["answers"]["trace"],readings=digests)


def orthogonal(line):
    return (line[1]==line[3]) != (line[2]==line[4])


def axis(line):
    return int(line[1]==line[3])


def normal(line):
    return line[2-axis(line)]


def span(line):
    i = 1+axis(line)
    return sorted((line[i],line[i+2]))


def moved(line, position):
    new = line[:5]
    j = 2-axis(line)
    new[j] = new[j+2] = position
    return new


def supported(line, readings, scale, distance):
    lo,hi = span(line)
    matches = []
    for r in readings:
        if axis(r)!=axis(line) or abs(normal(r)-normal(line))*scale>distance:
            continue
        l,h = span(r)
        if min(hi,h)-max(lo,l)>=.8*(hi-lo):
            matches.append(r)
    return matches[0] if len(matches)==1 else None


def exterior(cut, first, second, tracks, scale):
    """A pair of parallel lines alone does not establish glazing or a guard."""
    if not orthogonal(cut):
        return None, None, "unresolved"
    a,b = [supported(cut,rows,scale,.35) for rows in (first,second)]
    if not a or not b or a[0]!=b[0] or a[0]=="unknown" or abs(normal(a)-normal(b))*scale>.08:
        return None, None, "unresolved"
    at = round((normal(a)+normal(b))/2)
    if any(max(abs(u-v) for u,v in zip(span(cut),span(x)))*scale>.10 for x in (a,b)):
        return None, None, "unresolved"
    if a[0]=="corner_glass":
        def has_return(line, items):
            return any(r[0]==line[0] and r[5] in ("frame","label") and axis(r)!=axis(line)
                       and min(math.dist(r[i:i+2],line[j:j+2]) for i in (1,3) for j in (1,3))*scale<=.08
                       for r in items)
        if not has_return(a,first) or not has_return(b,second):
            return None, None, "unresolved"
    strong = all(x[5] in ("frame","label") for x in (a,b))
    if not strong or sum(abs(t-at)*scale<=.13 for t in tracks)<2:
        return None, None, "unresolved"
    kind = a[0]
    if kind in ("window","corner_glass"):
        shift = abs(normal(cut)-at)*scale
        if cut[0]=="window" and shift>.12:
            return "reveal", moved(cut,at), kind
        if cut[0]=="unknown" and shift<=.08:
            return "glazing", ["window"]+cut[1:], kind
    return None, None, kind


def internal(line, other, fixtures, scale):
    pair = supported(line,other,scale,.06)
    if not pair or any(v[0]!="door" or v[5]!="frame" for v in (line,pair)):
        return None
    i,j = 1+axis(line),2-axis(line)
    at = round((normal(line)+normal(pair))/2)
    jambs = [f for f in fixtures if f[0]=="partition" and f[j]<=at<=f[j+2]]
    result = moved(line,at)
    for side in (0,1):
        candidates = [f[i+2-2*side] for f in jambs if all(
            abs(f[i+2-2*side]-span(v)[side])*scale<=.06 for v in (line,pair))]
        if len(candidates)!=1:
            return None
        result[i+side*2] = candidates[0]
    return result if result[i]<result[i+2] else None


def soft_edge(cut, first, second, fixtures, scale):
    def lines(poly):
        return [["open",*a,*b] for a,b in zip(poly,poly[1:]+poly[:1]) if (a[0]==b[0])!=(a[1]==b[1])]
    a,b = [supported(cut,lines(p),scale,1.) for p in (first,second)]
    if not a or not b or abs(normal(a)-normal(b))*scale>.05:
        return None
    at = round((normal(a)+normal(b))/2)
    if abs(normal(cut)-at)*scale<=.15:
        return None
    i,j = 1+axis(cut),2-axis(cut)
    lo,hi = span(cut)
    for f in fixtures:
        if f[0] not in ("island","counter","wardrobe","fridge","cabinet","partition"):
            continue
        if min(hi,f[i+2])<=max(lo,f[i]):
            continue
        # A full run of fitted furniture already contributes to the floor
        # assignment. Moving its front to its back would double-count it.
        if min(abs(f[k]-at) for k in (j,j+2))*scale<=.04 and not (
                min(f[j],f[j+2])-.05/scale <= normal(cut) <= max(f[j],f[j+2])+.05/scale):
            return moved(cut,at)
    return None


def table_shape(table, first, second, fixtures, scale):
    def matching(items):
        return [x for x in items if max(abs(u-v) for u,v in zip(x[1:5],table[1:5]))*scale<=.15]
    a,b = matching(first),matching(second)
    if len(a)!=1 or len(b)!=1 or a[0][0]!=b[0][0] or any(abs(u-v)*scale>.06 for u,v in zip(a[0][1:],b[0][1:])):
        return None
    if a[0][0]=="composite" and not any(f[0] in ("sink","counter") and all(
            table[i]<(f[i]+f[i+2])/2<table[i+2] for i in (1,2)) for f in fixtures):
        return None
    return a[0][0]


def part(line):
    return dict(kind=line[0],a=line[1:3],b=line[3:5],**({"back":line[5]} if len(line)==6 else {}))


def propose(trace, a, b, scale, scans):
    decisions, edges, tables = [], [], []
    def add(action, old, new):
        edit = dict(room=trace["id"],action=action,**{"from":part(old),"to":part(new)})
        if edit not in decisions:
            decisions.append(edit)
    fixtures = trace["furniture"]
    for cut in trace["cuts"]:
        if cut[0] in ("window","unknown"):
            tracks = scans[tuple(cut[1:])] if orthogonal(cut) else []
            action, new, kind = exterior(cut,a["envelope"],b["envelope"],tracks,scale)
            edges.append(dict(cut=cut,tracks=tracks,reading=kind,
                              conflict=cut[0]=="window" and kind in ("guard","curtain_wall")))
            if action:
                add(action,cut,new)
        elif cut[0]=="open" and orthogonal(cut):
            new = soft_edge(cut,a["zone"],b["zone"],fixtures,scale)
            if new:
                add("zone",cut,new)
    for x in a["internal"]:
        new = internal(x,b["internal"],fixtures,scale)
        if new and supported(new,a["internal"],scale,.06)==x:
            add("internal",["",0,0,0,0],new)
    for f in fixtures:
        if f[0]=="table":
            kind = table_shape(f,a["table"],b["table"],fixtures,scale)
            if kind=="round":
                add("round",f,["round"]+f[1:])
            if kind:
                tables.append(dict(form=kind,part=part(f)))
    return dict(edits=decisions,edges=edges,tables=tables,observations=[a,b])


def analyze(tool, source, readings, pairs, pages, page_hashes):
    trace, scales, _ = readings
    result = {}
    for key, ids in pages.items():
        page = key+".png"
        spans = sorted({tuple(c[1:]) for rid in ids for c in trace[rid]["cuts"] if c[0] in ("window","unknown") and orthogonal(c)})
        header = dict(sha=page_hashes[key],scale=scales[page],spans=spans)
        data = wb.page_data(source/"trace"/page,header["sha"])[0]
        run = subprocess.run([str(tool.resolve()),"--profiles"],input=wb.encode(header)+b"\n"+data,
                             capture_output=True,check=True,timeout=60)
        profiles = parse(run.stdout)
        require(len(profiles)==len(spans),"incomplete line scans")
        scans = {s:p["tracks"] for s,p in zip(spans,profiles)}
        for rid in ids:
            result[rid] = propose(trace[rid],pairs[0][rid],pairs[1][rid],scales[page],scans)
    return result
