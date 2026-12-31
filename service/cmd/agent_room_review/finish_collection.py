"""Floor-wide furniture selection. No network, no vendor asset downloads."""
import math
from pathlib import Path

from harness import parse, require
from order_review import read_file
import whitebox as wb
import finish_surface

# Published product envelopes (width, depth, height in mm). Geometry is
# original unless the operator supplies and attests a local asset.
REFERENCES = [
    ("dining_chair", "IKEA BERGMUND", "993.880.83", [520,590,960],
     "https://www.ikea.com/gb/en/p/bergmund-chair-oak-effect-hallarp-beige-s99388083/"),
    ("round_table", "Muuto Midst", "MITAB140R0703", [1400,1400,735],
     "https://professionals.muuto.com/product/Midst-Table--MITAB140R/MITAB140R0703/"),
    ("bed", "IKEA MALM", "302.631.08", [1960,2090,1000],
     "https://www.ikea.com/ma/en/p/malm-bed-frame-high-white-stained-oak-veneer-30263108/"),
    ("ottoman", "IKEA SANDARED", "703.853.15", [450,450,330],
     "https://www.ikea.com/au/en/p/sandared-pouffe-beige-70385315/"),
    ("fridge", "IKEA METOD", "902.135.68", [600,600,2000],
     "https://www.ikea.com/gb/en/p/metod-high-cabinet-f-built-in-appliances-white-90213568/"),
]

DETAIL = {
    "dining_chair": "弧背软包座椅，木腿榫接和极窄金属脚套，保留各自斜向角度",
    "lounge_chair": "包裹式扶手休闲椅，低矮旋转底盘带细金属环",
    "ottoman": "独立小软包脚凳，底缘细金属线",
    "round_table": "圆桌中央单柱和底部托环，薄倒角实木桌面",
    "rectangular_table": "长方桌、木作榫接和窄边",
    "desk": "书桌薄倒角、桌下榫接和极细镶边，桌腿正对参考落点",
    "fridge": "每块高面板各自有独立竖向暗拉槽、金属收边、踢脚和门缝，保留全部拉槽",
    "sofa": "软包沙发双靠垫与木质下框",
    "bench": "长凳软包面与木作连接",
    "bed": "双片软包床头，窄金属中缝，浅米色搭毯覆盖被尾，褶皱向两侧自然垂落",
}

SCHEMES = {
    "oak_mist": ("白橡木","浅木","浅橡","雾蓝","oak"),
    "walnut_sage": ("胡桃","鼠尾草","walnut"),
}
# Nominal fixture envelopes from whitebox.fixture. The renderer also checks
# the actual oriented mesh on all three axes before replacing a single face.
HEIGHT_MM = dict(dining_chair=880, lounge_chair=880, sofa=880, bench=460, ottoman=460,
                 round_table=780, rectangular_table=780, desk=780, bed=1120, fridge=1940)
TITLES = {"oak_mist":"白橡、暖米石和细腻雾蓝织物", "walnut_sage":"烟熏胡桃、暖灰石和鼠尾草织物"}
ROLES = dict(wall="墙",floor="地板",panel="柜门",table="桌面",bed="床架",frame="木腿",
             fluted="格栅",stone="石材",quartz="石英石",ceramic="瓷",metal="金属",
             textile="亚麻",accent="织物点色",charcoal="暗槽")


def arguments(parser):
    parser.add_argument("--palette", choices=["auto", *SCHEMES])
    parser.add_argument("--catalog", type=Path)
    parser.add_argument("--catalog-sha")


def choose(name, style):
    if not name:
        return ""
    found = set()
    brief = style.lower().translate({ord(ch):"\n" for ch in "，,。；;！!？?"})
    for text in brief.splitlines():
        tokens = set("".join(c if c.isascii() and c.isalpha() else " " for c in text).split())
        matches = {k for k, words in SCHEMES.items() if any(
            (w in tokens if w.isascii() else w in text) for w in words)}
        if matches:
            # Only infer from positive clauses. An unrelated fixture or camera
            # instruction in another clause cannot select or reject a scheme.
            negative = ("不要", "不用", "不选", "不考虑", "不喜欢", "不采用", "不接受", "不使用", "不含",
                        "不想", "避免", "禁止", "去掉", "拒绝", "排除", "弃用", "勿用", "别用")
            require(not any(w in text for w in negative)
                    and tokens.isdisjoint({"no", "not", "non", "without", "avoid", "exclude"}),
                    "ambiguous finish exclusions")
            found.update(matches)
    if name == "auto":
        require(len(found) == 1, "need a single explicit finish palette")
        return next(iter(found))
    require(name in SCHEMES and (not found or found == {name}), "incompatible style and palette")
    return name


def _obj(data, dims):
    """Read one triangulated Z-up product in mm. Never follow mtllib or textures."""
    points, faces = [], []
    material = ""
    for line in data.decode("utf-8-sig").splitlines():
        fields = line.partition("#")[0].split()
        if not fields or fields[0] in ("g", "o", "s", "mtllib", "vt", "vn"):
            continue
        tag, *args = fields
        if tag == "v":
            p = [float(x) for x in args]
            require(len(p) == 3 and all(math.isfinite(x) for x in p) and len(points) < 3*8192,
                    "invalid product vertex")
            points.append(p)
        elif tag == "usemtl":
            require(len(args) == 1, "missing finish role")
            material = args[0]
        elif tag == "f":
            require(material and len(args) == 3 and len(faces) < 8192, "triangulated product with roles required")
            indices = [int(x.partition("/")[0]) for x in args]
            require(len(set(indices)) == 3 and all(1 <= i <= len(points) for i in indices), "invalid face index")
            faces.append((indices, material))
        else:
            raise ValueError("unsupported product OBJ statement")
    require(points and faces, "empty product mesh")
    for axis, length in enumerate(dims):
        lo = min(p[axis] for p in points)
        span = max(p[axis] for p in points) - lo
        require(abs(span-length) <= .02*length, "mesh dimensions disagree with product")
        for p in points:
            p[axis] = (p[axis]-lo)/span
    return [dict(a=points[a-1], b=points[b-1], c=points[c-1], material=m) for (a,b,c),m in faces]


def load(path=None, expected=None):
    require(bool(path) == bool(expected), "supply both catalog path and digest")
    if not path:
        return [dict(profile=p, brand=b, sku=k, dimensions_mm=d, source_url=u)
                for p,b,k,d,u in REFERENCES]
    path = Path(path)
    require(path.stat().st_size <= 1 << 20, "oversized catalog")
    raw = read_file(path)
    require(wb.sha(raw) == expected and len(raw) <= 1 << 20, "catalog changed or oversized")
    products = parse(raw)
    require(type(products) is list and 0 < len(products) <= 256, "invalid catalog entries")
    seen = set()
    for item in products:
        require(type(item) is dict, "invalid catalog entry")
        fields = {"brand", "sku", "dimensions_mm", "profile", "source_url"}
        if "mesh" in item:
            fields.update(("mesh","sha256","rights"))
        require(set(item) == fields and all(
            isinstance(item[f], str) and 0 < len(item[f].strip()) <= 512
            for f in fields-{"dimensions_mm"}) and item["profile"] in DETAIL, "invalid product record")
        dims = item["dimensions_mm"]
        key = item["brand"], item["sku"]
        require(key not in seen and isinstance(dims, list) and len(dims) == 3 and
                all(type(n) is int and 0 < n <= 20000 for n in dims), "invalid product dimensions or duplicate")
        seen.add(key)
        if "mesh" in item:
            require(item["rights"] in ("local-use", "imagegen-reference"), "undeclared mesh rights")
            leaf = item["mesh"]
            require(leaf == Path(leaf).name and "\\" not in leaf and leaf.endswith((".json",".obj")),
                    "local mesh file required")
            mesh = path.parent/leaf
            require(mesh.stat().st_size <= 2 << 20, "oversized product mesh")
            data = read_file(mesh)
            require(wb.sha(data) == item["sha256"], "mesh changed")
            faces = _obj(data, dims) if leaf.endswith(".obj") else parse(data)
            require(isinstance(faces,list) and 4 <= len(faces) <= 8192, "invalid mesh size")
            item["triangles"] = faces
    return products


def _profile(c, pose, rows):
    name = c["kind"]
    if pose.get("asset"):
        return pose["asset"]
    if name == "chair":
        return "dining_chair"
    if name == "table":
        shape = {key: c[key] for key in ("kind","a","b","back") if key in c}
        is_round = any(r.get("accepted") and r["action"] == "round" and r["from"] == shape
                       for room in c.get("rooms", ()) for r in rows[room].get("repairs") or [])
        return "round_table" if is_round else "rectangular_table"
    return name


def _nearest(products, profile, footprint):
    # A reference only suggests a footprint. A replacement mesh must fit in 3D.
    choices = []
    for item in products:
        if item["profile"] != profile:
            continue
        spans = footprint + [HEIGHT_MM[profile]] if "triangles" in item else footprint
        error = max(abs(span-n)/n for span,n in zip(spans,item["dimensions_mm"]))
        if error <= (.02 if "triangles" in item else .10):
            choices.append((int("triangles" not in item), error, item["brand"], item["sku"], item))
    return min(choices)[-1] if choices else None


def schedule(floor, rows, transforms, products):
    poses = {p["index"]: p for p in transforms}
    records, payload = [], []
    for c in floor["components"]:
        index = c["index"]
        if index <= 0:
            continue
        pose = poses.get(index, {})
        profile = _profile(c, pose, rows)
        if profile not in DETAIL:
            continue
        spans = [round(1000*(pose.get(key) or abs(c["b"][a]-c["a"][a])*floor["scale"]))
                 for a,key in enumerate(("width","depth"))]
        if c.get("back") in ("b","d"):
            spans.reverse()
        require(min(spans) > 0, "incomplete furniture footprint")
        selected = _nearest(products, profile, spans)
        binding = dict(index=index, profile=profile)
        if selected and "triangles" in selected:
            binding.update(triangles=selected["triangles"], dimensions_mm=selected["dimensions_mm"])
        payload.append(binding)
        ref = {k:v for k,v in selected.items() if k != "triangles"} if selected else None
        records.append(dict(id=c["id"], index=index, profile=profile, footprint_mm=spans,
                            reference=ref, source="declared_mesh" if "triangles" in binding else "procedural"))
    return records, payload


def can_send(records):
    return all(a["source"] == "procedural" or
               (a["source"] == "declared_mesh" and (a.get("reference") or {}).get("rights") == "imagegen-reference")
               for a in records)


def partial_asset(face, kind=None):
    visible = sum(face["parts"].values())
    alone = face.get("isolated_pixels", 0)
    return (face.get("near_clipped") or face["in_frame"] < .88 or not 0 < visible <= alone
            or (kind in finish_surface.PANELS and face["parts"].get("front", 0) < .10*visible)
            or visible < .60*alone)


def for_view(visible, records):
    ids = {v["id"] for v in visible if v["scope"] == "identifiable"}
    return [p for p in records if p["id"] in ids]


def finish(item, asset):
    """Untrusted product text and global shape defaults stay out of the prompt."""
    if asset:
        if asset["source"] == "procedural":
            return DETAIL[asset["profile"]] + "，只保留当前可见部分"
        return "沿用图中定款家具的轮廓、连接和原有材质分区，禁止替换造型"
    return {
        "door": "保留实有木门套和开口，禁止增加门扇或玻璃",
        "window": "保留金属窗框、玻璃、开口与分格",
        "cabinet": "按现有柜门分缝、暗槽和木纹",
        "wardrobe": "按现有柜门、板缝和立面分区",
        "counter": "保持石英石台面和木饰面地柜",
        "island": "石英石台面，柜体原位",
        "basin": "保留白瓷台盆、木柜和金属龙头",
        "sink": "保留拉丝金属水槽和龙头",
        "shower": "保留金属花洒、阀件和软管",
        "toilet": "保持白色陶瓷和原有朝向",
        "cooktop": "保留黑色玻璃和金属收边",
    }.get(item["kind"], "保持三维参考中的材质分区、形体和朝向")


def cues(collection):
    colors = collection["colors"]
    require(colors.keys() == ROLES.keys(), "unbound finish scheme")
    lines = ["全屋材质以第二张图为准，"+TITLES[collection["palette"]]+"。墙最亮，地板偏灰，柜门浅于桌面，"
             "细木腿更深。不要统一染黄。保持白色洁具、地面石材和金属的反射差异。",
             "色样只供参考，不画色卡或文字。"+"、".join(name+colors[key] for key,name in ROLES.items())]
    lines.append("严格保持原图四边的裁切与远处邻室设备，未出现的物品不补画。不要商标。")
    return lines
