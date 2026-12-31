"""Freeze a paired plan survey, then measure the real triangles and visible IDs offline."""
import argparse
import base64
import hashlib
import json
import math
from pathlib import Path
import struct
import subprocess
import tempfile
from harness import parse, require, write
from order_review import read_file

POLICY = parse(read_file(Path(__file__).with_name("whitebox-v1.json")))
ROLES = ("trace", "survey")


def sha(data):
    return hashlib.sha256(data).hexdigest()


def encode(obj):
    return json.dumps(obj, ensure_ascii=False, separators=(",", ":"), allow_nan=False).encode()


def index(rows, key="id"):
    out = {r[key]: r for r in rows}
    require(len(rows) == len(out) > 0, "missing or repeated identifier")
    return out


def call(tool, flag, raw):
    require(len(raw) <= 1 << 20, "request exceeds 1 MiB")
    return subprocess.run([str(tool.resolve()), flag], input=raw, capture_output=True,
                          timeout=300, check=True).stdout


def packet_rows(delivery, plans, labels, role):
    by_id = index([r["room"] for r in plans])
    rows = []
    for item in delivery["payload"]:
        rid = item["id"]
        r = by_id[rid]
        label = labels[rid]
        require(sha(label.encode()) == r["label_sha256"], "room label mismatch")
        extra = {}
        if role == "trace":
            extra["outline"] = r["control"]["polygon"]
        else:
            views = r["control"]["views"]
            extra["kinds"] = [p["kind"] for p in (views[0]["camera"] if views else item["camera"])["targets"]]
        rows.append(dict(id=rid, label=label, page=r["plan_id"]+".png", sha=r["page_sha256"],
                         box=item["box"], **extra))
    return dict(role=role, rows=rows)


def page_data(path, digest):
    data = read_file(path)
    require(sha(data) == digest and len(data) >= 24 and data[:8] == b"\x89PNG\r\n\x1a\n"
            and data[12:16] == b"IHDR", "source page changed")
    size = struct.unpack(">II", data[16:24])
    require(0 < min(size) and max(size) <= 100000, "page size")
    return data, list(size)


def prepare(request, label_file, pages, tool, out):
    raw = read_file(request)
    plans = parse(call(tool, "--delivery", raw))
    labels = parse(read_file(label_file))
    out.mkdir(mode=0o700)
    for role in ROLES:
        packet = packet_rows(parse(raw), plans, labels, role)
        target = out / role
        target.mkdir(mode=0o700)
        for page, digest in {r["page"]: r["sha"] for r in packet["rows"]}.items():
            require(Path(page).name == page, "invalid page")
            (target / page).write_bytes(page_data(pages / page, digest)[0])
        write(target / "packet.json", packet)
    write(out / "scope.json", dict(version=POLICY["version"], policy=sha(encode(POLICY)),
                                   delivery=sha(raw), plans=sha(encode(plans))))


def point(q, size):
    return isinstance(q, list) and len(q) == 2 and all(type(x) is int and 0 <= x < n for x, n in zip(q, size))


def readings(folder, role, raw, plans, labels, answers=None):
    data = read_file(folder / "packet.json")
    packet = parse(data)
    require(packet == packet_rows(parse(raw), plans, labels, role), "stale room list or geometry")
    ans = parse(answers if answers is not None else read_file(folder / "answers.json"))
    require(ans["role"] == role and ans["packet_sha256"] == sha(data), "wrong survey binding")
    pages = index(ans["pages"], "page")
    rows = index(ans["rows"])
    require(list(rows) == [q["id"] for q in packet["rows"]], "incomplete readings")
    scales, sizes = {}, {}
    for q in packet["rows"]:
        page, rid = q["page"], q["id"]
        require(Path(page).name == page, "invalid page")
        if page not in sizes:
            _, sizes[page] = page_data(folder / page, q["sha"])
            a, b, mm = pages[page]["span"]
            require(all(type(n) is int for n in [a,b,mm]) and 0 <= a < b < sizes[page][0]
                    and 0 < mm <= 1000000, "dimension span")
            scales[page] = mm / (b-a) / 1000
        obs, size = rows[rid], sizes[page]
        require(isinstance(obs["note"], str) and 4 <= len(obs["note"]) <= 1024, "missing evidence")
        if role == "survey":
            require(len(obs["points"]) == len(q["kinds"]) and
                    all(p is None or point(p, size) for p in obs["points"]), "anchor order")
            require(all(point(p, size) for p in obs["polygon"]), "outside survey")
        for k in (["cuts", "furniture"] if role == "trace" else ["openings"]):
            require(len(obs[k]) <= 128, "too many parts")
            for part in obs[k]:
                require(len(part) == (6 if k == "furniture" else 5) and point(part[1:3], size)
                        and point(part[3:5], size) and part[1:3] != part[3:5], "invalid component")
                if k != "furniture":
                    require(part[0] in ("door", "window", "open", "unknown"), "invalid cut")
    require(set(pages) == set(sizes), "extra sheets")
    return rows, scales, sizes


def freeze(request, labels, source, tool, out):
    raw = read_file(request)
    plans = parse(call(tool, "--delivery", raw))
    scope = parse(read_file(source / "scope.json"))
    require(scope == dict(version=POLICY["version"], policy=sha(encode(POLICY)),
                          delivery=sha(raw), plans=sha(encode(plans))), "scope changed after preparation")
    names = parse(read_file(labels))
    for role in ROLES:
        readings(source / role, role, raw, plans, names)
    hashes = {role: sha(read_file(source / role / "answers.json")) for role in ROLES}
    write(out, dict(scope=scope, answers=hashes, labels=sha(encode(names))))


def intervals(poly, y):
    # Mid-row area integration, retaining all concave scan intervals.
    xs = sorted(a[0]+(b[0]-a[0])*(y-a[1])/(b[1]-a[1])
                for a,b in zip(poly, poly[1:]+poly[:1]) if (a[1] <= y < b[1] or b[1] <= y < a[1]))
    return list(zip(xs[::2],xs[1::2]))


def simple(p):
    require(3 <= len(p) <= 128 and len(set(map(tuple,p))) == len(p), "invalid footprint")
    def turn(a,b,c):
        return (b[0]-a[0])*(c[1]-a[1])-(b[1]-a[1])*(c[0]-a[0])
    edges = list(zip(p,p[1:]+p[:1]))
    for i,(a,b) in enumerate(edges):
        for j,(c,d) in enumerate(edges[:i]):
            if i-j in (1,len(p)-1):
                continue
            if all(max(min(a[k],b[k]),min(c[k],d[k])) <= min(max(a[k],b[k]),max(c[k],d[k])) for k in (0,1)):
                require(turn(a,b,c)*turn(a,b,d) > 0 or turn(c,d,a)*turn(c,d,b) > 0,"crossed footprint")


def overlap(a,b):
    simple(a)
    simple(b)
    total, common = 0., 0.
    for y in range(min(p[1] for p in a+b), max(p[1] for p in a+b)):
        x, z = intervals(a,y+.5), intervals(b,y+.5)
        total += sum(r-l for l,r in x+z)
        common += sum(max(0,min(r,v)-max(l,u)) for l,r in x for u,v in z)
    require(total > common, "empty footprint")
    return common / (total-common)


def match_cuts(first, second, scale, kinds=("door","window")):
    # A single surveyed opening must not credit multiple model openings.
    a,b = [[t for t in rows if t[0] in kinds] for rows in (first,second)]
    def fits(x,y):
        return x[0] == y[0] and min(max(math.dist(x[1:3],p),math.dist(x[3:5],q)) for p,q in
            [(y[1:3],y[3:5]),(y[3:5],y[1:3])])*scale <= POLICY["opening_endpoint_error_m"]
    links = [[j for j,y in enumerate(b) if fits(x,y)] for x in a]
    owners = {}
    def pair(i, tried):
        for j in links[i]:
            if j not in tried:
                tried.add(j)
                if j not in owners or pair(owners[j], tried):
                    owners[j] = i
                    return True
        return False
    return sum(pair(i,set()) for i in range(len(a))),len(a),len(b)


def reading_row(entry, trace, scale):
    def part(x):
        v = dict(kind=x[0], a=x[1:3], b=x[3:5])
        if len(x)==6:
            v["back"] = x[5]
        return v
    return dict(id=entry["room"]["id"], review_key=entry["review_key"], scale=scale,
                cuts=list(map(part,trace["cuts"])), furniture=list(map(part,trace["furniture"])))


def assign(anchors, surveyed, parts, scale):
    # Bind by physical instance before seeing any camera's visibility. Never let
    # a second image or a second target borrow a better-scoring copy.
    def gap(p, obj):
        a, b = obj["a"], obj["b"]
        return scale*math.hypot(*(max(0,min(x,y)-z,z-max(x,y)) for x,y,z in zip(a,b,p)))
    require(len(surveyed)==len(anchors), "survey missing targets")
    points, used = [], set()
    for t, obs in zip(anchors, surveyed):
        pos = t["point"]
        candidates = sorted((gap(pos,obj), math.dist(pos,[(a+b)/2 for a,b in zip(obj["a"],obj["b"])]), j)
                            for j,obj in enumerate(parts,1) if obj["kind"] == t["kind"] and j not in used)
        obj_id = 0
        if candidates and candidates[0][0] <= POLICY["anchor_error_m"]:
            if len(candidates)==1 or candidates[0][:2] != candidates[1][:2]:
                obj_id = candidates[0][-1]
                used.add(obj_id)
        error = math.dist(pos,obs)*scale if obs is not None else None
        ok = bool(obj_id and error is not None and error <= POLICY["anchor_error_m"]
                  and gap(obs,parts[obj_id-1]) <= POLICY["anchor_error_m"])
        points.append(dict(kind=t["kind"],point=pos,survey=obs,ok=ok,part=obj_id,error_m=error))
    return points


def asset(folder, name, text, image=True):
    require(Path(name).name == name, "invalid local asset")
    data = base64.b64decode(text, validate=True)
    if image:
        require(data[:8] == b"\x89PNG\r\n\x1a\n" and struct.unpack(">II",data[16:24]) ==
                (POLICY["width"], POLICY["height"]), "invalid projection")
    else:
        require(data.startswith(b"# metres") and b"g floor_1\n" in data, "missing floor")
    with (folder / name).open("xb") as dst:
        dst.write(data)
    return name


def boundary_agrees(cuts, evidence, scale):
    # Report open boundaries separately from v1, which froze door/window
    # matching only. A gap for fitted cabinetry is not evidence of a passage.
    if any(x[0]=="unknown" for x in cuts+evidence):
        return False
    n, a, b = match_cuts(cuts, evidence, scale, ("open",))
    return n == a == b


def check_camera(camera, pose, scale, count, pitch):
    x,y = [n*scale for n in camera["origin"]]
    dx,dy = dict(a=(0,-1),b=(1,0),c=(0,1),d=(-1,0))[camera["facing"]]
    z = POLICY["eye_height_m"]
    require(len(camera["targets"])==count and count and pose["FOV"]==camera["fov"] and pose["OrthoWidth"]==0
            and math.dist(pose["Eye"],[x,y,z]) < 1e-7
            and math.dist(pose["Look"],[x+dx,y+dy,z-math.tan(math.radians(pitch))])<1e-7,
            "unexpected projection or target count")


def camera_row(out, name, camera, result, points, scale, pitch=0):
    check_camera(camera,result["camera"],scale,len(points),pitch)
    targets = []
    pixels = result["pixels"]
    total = POLICY["width"]*POLICY["height"]
    require(sum(pixels)==total and min(pixels)>=0, "invalid surface mask")
    for t, p in zip(camera["targets"], points):
        require(p["kind"]==t["kind"] and p["point"]==t["point"],"target changed across views")
        n = pixels[p["part"]] if p["part"] else 0
        targets.append(dict(kind=p["kind"],expected=t["visibility"]=="visible",pixels=n,
                            seen=n>=total*POLICY["min_frame_fraction"],required=t["required"]))
    expected = [t for t in targets if t["expected"]]
    ok = bool(expected and not result["eye_blocked"] and all(t["seen"] for t in expected))
    return dict(name=asset(out,name,result["png"]) if name else "",origin=camera["origin"],facing=camera["facing"],
                fov=camera["fov"],extrinsics=result["camera"],targets=targets,eye_blocked=result["eye_blocked"],ok=ok)


def pitch_trial(out, name, camera, frame, points, scale, original):
    def visible(v):
        return {j for j,x in enumerate(v["targets"]) if x["expected"] and x["seen"]}
    def merit(v):
        counts = [x["pixels"] for x in v["targets"] if x["expected"]]
        return len(visible(v)), min(counts, default=0)
    before = visible(original)
    best = None
    for result in frame.get("candidates",[]):
        pitch = result["down"]
        require(pitch in (15,30,45) and len(result["pixels"])==len(frame["pixels"]), "invalid candidate")
        v = camera_row(out, "", camera, result, points, scale, pitch)
        if v["eye_blocked"] or not visible(v).issuperset(before):
            continue
        if visible(v)==before and merit(v)[1] < max(1, 2*merit(original)[1]):
            continue
        if not best or merit(v)>merit(best[0]):
            v["down"] = pitch
            best = (v,result["png"])
    if best:
        v,data = best
        v["name"] = asset(out,name,data)
        return v
    return None


def floor_check(data, polygon, scale):
    # Cross-check the actual exported OBJ floor face area and plan vertices.
    area = 0.
    points = set()
    vertices = []
    for line in data.decode("ascii").splitlines():
        if line.startswith("g ") and line!="g floor_1":
            break
        if line.startswith("v "):
            x,y,z = map(float, line.split()[1:])
            require(z==0, "floor elevation")
            points.add((round(x/scale),round(-y/scale)))
            vertices.append((x,-y))
        if line.startswith("f "):
            a,b,c = [vertices[int(v)-1] for v in line.split()[1:]]
            area += abs((b[0]-a[0])*(c[1]-a[1])-(c[0]-a[0])*(b[1]-a[1]))/2
    want = abs(sum(a[0]*b[1]-a[1]*b[0] for a,b in zip(polygon, polygon[1:]+polygon[:1])))*scale**2/2
    require(points.issubset(set(map(tuple,polygon))) and area>0 and math.isclose(area,want,rel_tol=1e-5,abs_tol=.0001),
            "exported floor differs from model")
    return area


def score(out, entry, model, inputs, names):
    room = entry["room"]
    rid, page = room["id"],room["plan_id"]+".png"
    require(model["id"]==rid and entry["review_key"]==model["review_key"], "stale mesh")
    data, scale, sizes = inputs["trace"]
    audit, second, _ = inputs["survey"]
    a,b = data[rid],audit[rid]
    control = room["control"]
    mode, views = control["mode"],control["views"]
    row = dict(id=rid,label=names[rid],mode=mode,page=page,size=sizes[page],polygon=control["polygon"],
               cuts=a["cuts"],survey_polygon=b["polygon"],furniture=a["furniture"],survey_openings=b["openings"],
               scale=scale[page],survey_scale=second[page],points=[],frames=[],overview="",obj="",
               iou=None,plan_ok=False,camera_ok=False,ok=False,notes=[])
    notes = row["notes"]
    if mode=="hold":
        notes.append("计划待补资料，未建立可用镜头。")
        return row
    require(views and len(views)==len(model["frames"]), "missing camera")
    for v in views:
        ref=v["reference"]
        require([ref["width"],ref["height"]]==sizes[page] and v["polygon"]==row["polygon"], "image basis mismatch")
    row["overview"] = asset(out,rid+".png",model["overview"])
    row["obj"] = asset(out,rid+".obj",model["obj"],False)
    row["floor_mesh_m2"] = floor_check((out/row["obj"]).read_bytes(),row["polygon"],scale[page])
    row["parts"] = model["parts"]
    row["iou"] = overlap(row["polygon"],b["polygon"])
    row["matched"],row["measured"],row["reference"] = match_cuts(a["cuts"],b["openings"],scale[page])
    row["points"] = assign(views[0]["camera"]["targets"],b["points"],model["parts"],scale[page])
    if abs(scale[page]/second[page]-1)>POLICY["scale_relative_error"]:
        notes.append("两份图纸比例读数不一致。")
    if row["iou"]<POLICY["outline_iou"]:
        notes.append("房间轮廓重叠不足，需确认分区边界。")
    if row["matched"]!=row["measured"] or row["matched"]!=row["reference"]:
        notes.append("门窗种类、数量或端点未完全对齐。")
    mismatches = [str(i+1) for i,t in enumerate(row["points"]) if not t["ok"]]
    if mismatches:
        notes.append("目标 "+ "、".join(mismatches)+" 未绑定实物或与独立测点不符。")
    row["plan_ok"] = bool(not notes and row["points"])
    for i,(view,frame) in enumerate(zip(views,model["frames"]),1):
        require(len(frame["pixels"])==len(model["parts"])+1,"lost part")
        name = rid+"-V"+str(i)
        v = camera_row(out,name+".png",view["camera"],frame,row["points"],scale[page])
        alt = pitch_trial(out,name+"-pitch.png",view["camera"],frame,row["points"],scale[page],v)
        if alt:
            v["alternate"]=alt
        row["frames"].append(v)
        if v["eye_blocked"]:
            notes.append(f"镜头 {i} 机位落在实体中。")
        hidden = [str(j+1) for j,t in enumerate(v["targets"]) if t["expected"] and not t["seen"]]
        if hidden:
            notes.append(f"镜头 {i} 的计划目标 "+ "、".join(hidden)+" 未达到画面可见阈值。")
    row["camera_ok"] = all(v["ok"] for v in row["frames"])
    row["trial_camera_ok"] = all(v.get("alternate",v)["ok"] for v in row["frames"])
    row["ok"] = row["plan_ok"] and row["camera_ok"] and mode in ("single","joint")
    row["boundary_ok"] = boundary_agrees(a["cuts"], b["openings"], scale[page])
    if not row["boundary_ok"]:
        notes.append("另查开放边界存在分歧或资料缺口，包含柜体前沿和虚拟分区，不视为封闭空间已核实。")
    if mode=="detail":
        notes.append("仅核对局部设备。围护、支承等构造待补证。")
    if any(t[0]=="unknown" for t in a["cuts"]):
        notes.append("未确认的边界留空，未认定实际无墙。")
    notes.extend([a["note"],b["note"]])
    return row


def verified_inputs(request, labels, source, tool, baseline):
    raw = read_file(request)
    names = parse(read_file(labels))
    locked = parse(read_file(baseline))
    tool_sha = sha(read_file(tool))
    plans = parse(call(tool,"--delivery",raw))
    require(locked["scope"]==dict(version=POLICY["version"],policy=sha(encode(POLICY)),
            delivery=sha(raw),plans=sha(encode(plans))) and locked["labels"]==sha(encode(names)),
            "different benchmark, source, or camera plan")
    inputs = {}
    for role in ROLES:
        answers = read_file(source/role/"answers.json")
        require(sha(answers)==locked["answers"][role],"changed readings")
        inputs[role] = readings(source/role,role,raw,plans,names,answers)
    trace,scales,_ = inputs["trace"]
    rows = [reading_row(e,trace[e["room"]["id"]],scales[e["room"]["plan_id"]+".png"]) for e in plans]
    return raw, names, locked, tool_sha, plans, inputs, rows


def run(request, labels, source, tool, baseline, out):
    from whitebox_gallery import gallery
    raw, names, locked, tool_sha, plans, inputs, rows = verified_inputs(request, labels, source, tool, baseline)
    require(not out.exists() and not out.is_symlink(),"new output directory required")
    with tempfile.TemporaryDirectory(dir=out.parent) as tmp:
        folder = Path(tmp)/"bundle"
        folder.mkdir(mode=0o700)
        # Keep image payloads off the heap between rooms. A failed subprocess
        # never publishes partial output, even if it produced some valid rows.
        encoded = encode(dict(delivery=parse(raw), rooms=rows))
        require(len(encoded)<=1<<20, "model payload too large")
        results = []
        with tempfile.TemporaryFile(dir=tmp) as stream:
            subprocess.run([str(tool.resolve()),"--whitebox"],input=encoded,stdout=stream,check=True,timeout=600)
            require(sha(read_file(tool))==tool_sha,"renderer changed during run")
            stream.seek(0)
            for entry in plans:
                r = entry["room"]
                page=r["plan_id"]+".png"
                if not (folder/page).exists():
                    (folder/page).write_bytes(page_data(source/"trace"/page,r["page_sha256"])[0])
                results.append(score(folder,entry,parse(stream.readline()),inputs,names))
            require(not stream.read(1),"unexpected model")
        report=dict(version=POLICY["version"],policy=POLICY,tool_sha256=tool_sha,baseline=locked,rows=results)
        write(folder/"report.json",report)
        (folder/"index.html").write_text(gallery(report),encoding="utf-8")
        write(folder/"manifest.json",{f.name:sha(f.read_bytes()) for f in sorted(folder.iterdir())})
        folder.rename(out)
    return report


def difference(old, new):
    require(old["baseline"]==new["baseline"], "different scope or independent readings")
    a,b = index(old["rows"]),index(new["rows"])
    require(a.keys()==b.keys(),"incomplete replay")
    summary = {}
    for key in ("plan_ok","camera_ok","ok"):
        previous,current = ({k for k,r in values.items() if r[key]} for values in (a,b))
        summary[key]=dict(before=len(previous),after=len(current),
                          gained=sorted(current-previous),lost=sorted(previous-current))
    return summary


def compare(previous, current, out):
    def report(folder):
        manifest = parse(read_file(folder/"manifest.json"))
        data = read_file(folder/"report.json")
        require(sha(data)==manifest["report.json"], "report changed")
        return parse(data)
    write(out,difference(report(previous),report(current)))


if __name__=="__main__":
    parser=argparse.ArgumentParser(description=__doc__)
    modes=parser.add_subparsers(dest="mode",required=True)
    for func,fields in [(prepare,"request labels pages tool out"), (freeze,"request labels source tool out"),
                        (run,"request labels source tool baseline out"), (compare,"previous current out")]:
        sub=modes.add_parser(func.__name__)
        for field in fields.split():
            sub.add_argument(field,type=Path)
        sub.set_defaults(func=func)
    args=vars(parser.parse_args())
    args.pop("mode")
    execute=args.pop("func")
    execute(**args)
