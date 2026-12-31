"""Evidence packets for unresolved interfaces, with source-verified PDF details."""
from pathlib import Path
import subprocess
import tempfile

from harness import parse, require, write
from order_review import read_file
import whitebox as wb
import construction as cs

ROLES = ("outline","section")


def offsets(row):
    result = []
    for cut in row["cuts"]:
        if cut[0]!="open" or not cs.orthogonal(cut):
            continue
        i,j = 1+cs.axis(cut),2-cs.axis(cut)
        lo,hi = cs.span(cut)
        for f in row["furniture"]:
            if f[0] not in ("cabinet","wardrobe","counter") or min(hi,f[i+2])<=max(lo,f[i]):
                continue
            gap = max(f[j]-cut[j],cut[j]-f[j+2],0)*row["scale"]
            if .03<gap<=.12:
                result.append((cut,f))
    return result


def tasks(previous):
    rows = wb.index(previous["rows"])
    for floor in previous["floors"]:
        for rid in floor["rooms"]:
            r = rows[rid]
            items = [p for p in floor["components"] if rid in p["rooms"]]
            tags = []
            if any(p["kind"]=="unknown" for p in items):
                tags.append("envelope")
            if offsets(r):
                tags.append("zone")
            if any(p["kind"]=="partition" and not p.get("back") for p in items):
                tags.append("divider")
            if any(p["kind"]=="virtual" and any(cs.supported(["open",*p["a"],*p["b"]],
                    [["open",*a,*b] for a,b in zip(poly,poly[1:]+poly[:1])],r["scale"],.04)
                    for poly in floor.get("retained",[])) for p in items):
                tags.append("apron")
            if tags:
                yield r,tags


def prepare(previous, source, pdf, out):
    report = parse(read_file(previous/"report.json"))
    trace = wb.index(parse(read_file(source/"trace"/"packet.json"))["rows"])
    out.mkdir(mode=0o700)
    packet, images = [], {}
    with tempfile.TemporaryDirectory(dir=out) as tmp:
        for r,tags in tasks(report):
            rid, page = r["id"],r["page"]
            req = trace[rid]
            require(rid.isascii() and rid.isalnum() and req["page"]==page and Path(page).name==page,
                    "invalid page or room")
            number = str(int(Path(page).stem.split("P")[-1]))
            def render(stem,factor,clip=()):
                dest = Path(tmp)/stem
                subprocess.run(["pdftoppm","-singlefile","-png","-scale-to",str(max(r["size"])*factor),
                                "-f",number,"-l",number,*clip,str(pdf.resolve()),str(dest)],check=True,timeout=60)
                return read_file(dest.with_suffix(".png"))
            if page not in images:
                data = render("raw",1)
                require(wb.sha(data)==req["sha"] and data==read_file(source/"trace"/page),"unbound PDF")
                images[page] = data
            w,h = r["size"]
            xs,ys = zip(*r["adjusted_polygon"])
            pad = round(1.2/r["scale"])
            x,y = max(0,min(xs)-pad),max(0,min(ys)-pad)
            dx,dy = min(w,max(xs)+pad)-x,min(h,max(ys)+pad)-y
            factor = 3
            require(dx>0 and dy>0 and max(w,h)<=4096,"invalid image scale")
            detail = render(rid,factor,["-x",str(x*factor),"-y",str(y*factor),
                                        "-W",str(dx*factor),"-H",str(dy*factor)])
            images[rid+".png"] = detail
            packet.append(dict(id=rid,label=req["label"],page=page,sha=req["sha"],tasks=tags,
                               size=r["size"],origin=[x,y],factor=factor,crop_sha=wb.sha(detail)))
    for role in ROLES:
        d = out/role
        d.mkdir(mode=0o700)
        for name,data in images.items():
            (d/name).write_bytes(data)
        write(d/"packet.json",dict(role=role,rows=packet))


def validate(row, tags, size):
    require(set(row)=={"id","note","zone","divider","apron","envelope"} and
            isinstance(row["note"],str) and 1<=len(row["note"])<=1500,"bad observation fields")
    for tag in ("envelope","divider","zone","apron"):
        data = row[tag]
        require(isinstance(data,list) and len(data)<=128 and (not data or tag in tags),"unrequested evidence")
        if tag in ("zone","apron"):
            if data:
                require(all(wb.point(p,size) for p in data) and
                        all(cs.orthogonal(["",*a,*b]) for a,b in zip(data,data[1:]+data[:1])),
                        "non-orthogonal or off-page readout")
                wb.simple(data)
            continue
        for item in data:
            require(isinstance(item,list) and len(item)==(6 if tag=="envelope" else 5)
                    and wb.point(item[1:3],size) and wb.point(item[3:5],size) and cs.orthogonal(item),
                    "invalid detail line")
            if tag=="envelope":
                require(item[0] in ("window","corner_window","guard","parapet","screen","unknown") and
                        item[5] in ("sash","curtain_return","rail_post","label","parallel","unclear"),
                        "unknown envelope evidence")
            else:
                require(item[0] in ("solid","screen","cabinet","continuous","unknown"),"unknown divider")


def paired(readers, report):
    expected = {row["id"]:(row,tags) for row,tags in tasks(report)}
    inputs, hashes = [], {}
    for role in ROLES:
        folder = readers/role
        raw,data = read_file(folder/"packet.json"),read_file(folder/"answers.json")
        packet,answer = parse(raw),parse(data)
        require(packet["role"]==role==answer["role"] and answer["packet_sha256"]==wb.sha(raw),
                "stale or swapped reader")
        req = {x["id"]:x for x in packet["rows"]}
        obs = {x["id"]:x for x in answer["rows"]}
        require(len(packet["rows"])==len(answer["rows"])==len(expected) and
                req.keys()==expected.keys()==obs.keys(),"missing or duplicate rooms")
        for rid,(row,tags) in expected.items():
            item = req[rid]
            page = row["page"]
            require(rid.isascii() and rid.isalnum() and Path(page).name==page and
                    item["tasks"]==tags and item["size"]==row["size"] and item["page"]==page
                    and item["label"]==row["label"] and item["factor"]==3,"changed detail task")
            require(wb.page_data(folder/page,item["sha"])[1]==row["size"],"page mismatch")
            wb.page_data(folder/(rid+".png"),item["crop_sha"])
            validate(obs[rid],tags,row["size"])
        inputs.append(obs)
        hashes[role] = dict(answers=wb.sha(data),packet=wb.sha(raw))
    return inputs, hashes


def receipt(previous, hashes):
    return dict(previous=wb.sha(read_file(previous/"report.json")),
                assets=wb.sha(read_file(previous/"manifest.json")),readers=hashes)


def freeze(previous,source,pdf,readers,out):
    report = parse(read_file(previous/"report.json"))
    _,hashes = paired(readers,report)
    # Recreate the packet from the bound original, not the submitted crops.
    with tempfile.TemporaryDirectory(dir=out.parent) as tmp:
        copy = Path(tmp)/"check"
        prepare(previous,source,pdf,copy)
        for role in ROLES:
            require(wb.sha(read_file(copy/role/"packet.json"))==hashes[role]["packet"],
                    "re-rendered PDF detail changed")
    write(out,receipt(previous,hashes))


def same_segment(line, other, scale):
    return cs.axis(line)==cs.axis(other) and abs(cs.normal(line)-cs.normal(other))*scale<=.05 and all(
        abs(a-b)*scale<=.10 for a,b in zip(cs.span(line),cs.span(other)))


def track_corner(edge,other,scale):
    # A return must share the inner endpoint and have the same track spacing.
    a,b = edge["cut"],other["cut"]
    if cs.axis(a)==cs.axis(b) or min(max(abs(u-v) for u,v in zip(a[i:i+2],b[j:j+2]))
                                   for i in (1,3) for j in (1,3))*scale>.05:
        return False
    def profile(e):
        return sorted(abs(v-cs.normal(e["cut"]))*scale for v in e["tracks"])
    x,y = profile(edge),profile(other)
    return (min(len(x),len(y))>=3 and max(x[0],y[0])<.035 and
            all(abs(u-v)<=.035 for u,v in zip(x[:3],y[:3])))


def classify(row, a, b):
    scale = row["scale"]
    result = dict(apron=None,edges=[],continuous=[],edits=[],zone_check=None,observations=[a,b])
    if a["apron"] and b["apron"] and wb.overlap(a["apron"],b["apron"])>0:
        result["apron"] = dict(first=a["apron"],second=b["apron"])
    if a["zone"] and b["zone"]:
        result["zone_check"] = dict(iou=wb.overlap(a["zone"],b["zone"]),offsets=offsets(row))
    for x in a["divider"]:
        if x[0] not in ("solid","continuous","screen"):
            continue
        matches = [y for y in b["divider"] if y[0]==x[0] and same_segment(x,y,scale)]
        if len(matches)==1:
            result["continuous"].append(x)
    faces = [e for e in row["construction"]["edges"] if e["cut"][0]=="unknown" and cs.orthogonal(e["cut"])]
    for e in faces:
        cut = e["cut"]
        x,y = (cs.supported(cut,r["envelope"],scale,.06) for r in (a,b))
        returns = [i for i,q in enumerate(faces) if track_corner(e,q,scale)]
        status = "unresolved"
        if x and y and same_segment(x,y,scale):
            # A curtain at one end can suggest a window without proving that
            # the perpendicular arm is also glazed. Do not close that edge.
            if returns and any(v[0]=="corner_window" for v in (x,y)):
                status = "possible_corner"
            elif x[0]==y[0] and x[0] in ("guard","screen","parapet") and all(
                    v[5] in ("rail_post","label") for v in (x,y)):
                status = "needs_height"
            elif returns:
                status = "parallel_return"
            if (x[0]==y[0] and x[0] in ("window","corner_window") and same_segment(cut,x,scale)
                    and same_segment(cut,y,scale) and len(e["tracks"])>=2 and all(
                        v[5] in ("sash","label") for v in (x,y))):
                status = "window" if x[0]=="window" else "corner_frame"
        result["edges"].append(dict(cut=cut,status=status,returns=returns,readings=[x,y],tracks=e["tracks"]))
    for e in result["edges"]:
        solid = e["status"]=="window" or (e["status"]=="corner_frame" and any(
                result["edges"][i]["status"]=="corner_frame" for i in e["returns"]))
        if solid:
            cut = e["cut"]
            result["edits"].append(dict(room=row["id"],action="glazing",to=cs.part(["window"]+cut[1:]),
                                        **{"from":cs.part(cut)}))
    return result


def merge_edits(previous, evidence):
    """New structural evidence can veto a glazed opening from an earlier pass."""
    conflicts, edits = [], []
    for edge in evidence["edges"]:
        if edge["status"]=="needs_height":
            conflicts.append(cs.part(edge["cut"]))
    evidence["conflicts"] = conflicts
    for change in previous+evidence["edits"]:
        if change["from"] not in conflicts and change not in edits:
            edits.append(change)
    return edits


def missing_dividers(lines, parts, scale):
    # Partition strips can be stored as a centre line or as a fixture footprint.
    axes = []
    for p in parts:
        if p["kind"] not in ("partition","wall"):
            continue
        x,y = p["a"]
        u,v = p["b"]
        if abs(x-u)>abs(y-v):
            y = v = (y+v)/2
        else:
            x = u = (x+u)/2
        axes.append([p["kind"],x,y,u,v])
    return [line for line in lines if not any(same_segment(line,axis,scale) for axis in axes)]
