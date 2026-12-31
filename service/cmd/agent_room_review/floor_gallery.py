"""Offline whole-floor and fixed-camera comparisons from the same plan readings."""
import base64
import hashlib
from html import escape

from whitebox_gallery import (_DIRECTIONS, _KINDS, _SCRIPT, _STYLE, _check_names,
                              _figure, _number, _plan)


# Colours are paired with labels and dashed lines for non-physical boundaries.
_LAYERS = {
    "wall": ("墙体", "#224a53", ""),
    "partition_edge": ("隔断与柱", "#715044", "6 2"),
    "cabinet_edge": ("柜前线", "#ae5505", "7 2"),
    "virtual": ("虚拟分区", "#087962", "7 5"),
    "unknown": ("未确认", "#bc351e", "2 4"),
    "door": ("门洞", "#7045b0", ""),
    "window": ("窗", "#076ac6", ""),
}
_FITTED = {"cabinet", "wardrobe", "counter"}


def _validate(floor, rooms):
    key = floor["id"]
    if (not floor["rooms"] or floor["page"] != key + ".png"
            or floor["overview"] != key + "-floor.png" or floor["obj"] != key + "-floor.obj"):
        raise ValueError("incorrect floor assets")
    for rid in floor["rooms"]:
        row = rooms[rid]
        _check_names(dict(row, overview="", obj=""))
        prev = row["previous"]
        if (row["page"] != floor["page"] or row["size"] != floor["size"]
                or prev["id"] != rid or len(prev["frames"]) != len(row["frames"])
                or any(row[k] and row[k] != floor[k] for k in ("overview", "obj"))):
            raise ValueError("incorrect floor or room pairing")
        for n, frame in enumerate(prev["frames"], 1):
            if frame["name"] != f"previous/{rid}-V{n}.png":
                raise ValueError("incorrect baseline frame")


def _layer(c):
    if c["kind"] in _FITTED:
        return "cabinet_edge"
    if c["kind"] in ("partition", "column"):
        return "partition_edge"
    return c["kind"]


def _drawing(floor, rooms):
    w, h = map(_number, floor["size"])
    lines, labels = [], []
    for poly in floor.get("landing") or []:
        pts = " ".join(f"{_number(x)},{_number(y)}" for x,y in poly)
        lines.append(f'<polygon class="zone" points="{pts}" fill="#267499" fill-opacity=".18"><title>两份读图共同确认的公共地面</title></polygon>')
    for poly in floor.get("retained",[]):
        pts = " ".join(f"{_number(x)},{_number(y)}" for x,y in poly)
        lines.append(f'<polygon class="zone" points="{pts}" fill="#b41c79" fill-opacity=".24"><title>保留地面，归属与站位待核</title></polygon>')
    points = [p for rid in floor["rooms"] for p in rooms[rid]["polygon"]]
    parts = [c for c in floor["components"] if _layer(c) in _LAYERS]
    for c in parts:
        points.extend([c["a"], c["b"]])
        if c.get("opposite"):
            points.extend([c["opposite"]["a"], c["opposite"]["b"]])
    xs, ys = zip(*[tuple(map(_number, p)) for p in points or [(0, 0), (w, h)]])
    span = max(max(xs) - min(xs), max(ys) - min(ys))
    pad = max(1, .055 * span)
    x, y = max(0, min(xs) - pad), max(0, min(ys) - pad)
    width, height = min(w, max(xs) + pad) - x, min(h, max(ys) + pad) - y
    if min(width, height) <= 0:
        raise ValueError("invalid floor drawing bounds")
    for c in sorted(parts, key=lambda v: list(_LAYERS).index(_layer(v))):
        a, b = c["a"]
        d, e = c["b"]
        layer = _layer(c)
        name, colour, dash = _LAYERS[layer]
        box = c["kind"] in _FITTED or (layer == "partition_edge" and c.get("back"))
        if box:
            name = {"partition": "隔断", "column": "柱"}.get(c["kind"], "柜体占地")
            shape = (f'<rect x="{min(a,d)}" y="{min(b,e)}" width="{abs(d-a)}" height="{abs(e-b)}" '
                     f'fill="{colour}" fill-opacity=".16" stroke-width="1"/>')
        else:
            pattern = f' stroke-dasharray="{dash}"' if dash else ""
            shape = f'<line x1="{a}" y1="{b}" x2="{d}" y2="{e}" stroke-width="3"{pattern}/>'
            if c.get("opposite"):
                u, v = c["opposite"]["a"]
                i, j = c["opposite"]["b"]
                shape += f'<line x1="{u}" y1="{v}" x2="{i}" y2="{j}" stroke-width="2"{pattern}/>'
        ident = escape(c["id"])
        title = f'{ident} · {name} · ' + " / ".join(escape(rooms[r]["label"]) for r in c["rooms"])
        lines.append(f'<g class="part-{layer}" stroke="{colour}"><title>{title}</title>{shape}</g>')
        if layer in ("door", "window") or (len(c["rooms"]) > 1 and layer == "virtual"):
            short = escape(c["id"].split("-", 1)[-1])
            labels.append(f'<text class="part-{layer}" x="{(a+d)/2}" y="{(b+e)/2}" fill="{colour}" '
                          f'dy=".34em"><title>{title}</title>{short}</text>')
    return (f'<svg viewBox="{x} {y} {width} {height}" role="img" aria-label="整层原图与构件">'
            f'<image href="{floor["page"]}" width="{w}" height="{h}" preserveAspectRatio="none"/>'
            f'{"".join(lines)}<g class="numbers" font-size="{span*.018}" stroke-width="{span*.005}" '
            f'text-anchor="middle" stroke="white" paint-order="stroke" font-weight="650">{"".join(labels)}</g></svg>')


def _connections(floor, rooms):
    # Disjoint spans of one interface may have separate component numbers.
    grouped = {}
    for link in floor["links"] or []:
        pair = tuple(sorted(link["rooms"]))
        status = "（通行待核）" if link["kind"]!="window" and link.get("passage") is False else ""
        grouped.setdefault((link["kind"], pair), []).append(escape(link["id"])+status)
    items = []
    for (kind, pair), ids in sorted(grouped.items()):
        names = " — ".join(f'<a href="#{rid}">{escape(rooms[rid]["label"])} ({rid.split("R")[-1]})</a>'
                           for rid in pair)
        title, colour, _ = _LAYERS[kind]
        items.append(f'<span class="connection"><b style="color:{colour}">{title}</b> {names} '
                     f'<small>{" / ".join(ids)}</small></span>')
    return "".join(items) or "暂未找到能从两侧核实的门窗或虚拟分区。"


def _floor(floor, rooms, n):
    key = floor["id"]
    labels = {rooms[r]["label"].partition("·")[0] for r in floor["rooms"] if "·" in rooms[r]["label"]}
    name = escape(next(iter(labels))) + " · " if len(labels) == 1 else ""
    fig = _figure("原图与构件", _drawing(floor, rooms),
                  f'<a target="_blank" rel="noopener" href="{floor["page"]}">查看整张原图 ↗</a>')
    fig += _figure("整层轴测", f'<img src="{floor["overview"]}" alt="整层轴测白模">',
                   f'<a download href="{floor["obj"]}">下载整层 OBJ ↓</a>')
    legend = "".join(f'<span><i style="color:{c};border-top-style:{"dashed" if d else "solid"}"></i>{t}</span>'
                     for t, c, d in _LAYERS.values())
    warning = ""
    if floor.get("warnings"):
        log = "".join(f"<li>{escape(s)}</li>" for s in floor["warnings"])
        warning = f'<details><summary>查看 {len(floor["warnings"])} 条几何处理记录</summary><ul>{log}</ul></details>'
    landing = ""
    if floor.get("landing"):
        landing = f'<span>蓝色公共地面 <b>{_number(floor["landing_m2"]):.2f} m²</b></span>'
    if floor.get("retained"):
        landing += f'<span>粉色待定地面 <b>{_number(floor["retained_m2"]):.2f} m²</b></span>'
    return f"""<article id="{key}" class="floor">
<header><span class="num">{n:02}</span><h2>{name}整层白模</h2><small>{key}</small>
<strong>{len(floor["rooms"])} 间 · {len(floor["components"])} 个构件记录</strong></header>
<div class="grid">{fig}</div>
<div class="legend">{legend}<span>橙色填充为柜体占地</span></div>
<div class="metrics"><span>原轮廓重复面积 <b>{_number(floor["overlap_m2"]):.2f} m²</b></span>
<span>计入柜体后扩展 <b>{_number(floor["added_m2"]):.2f} m²</b></span>
{landing}<span>留空处的围护与通行性待核。</span></div>
<div class="links">{_connections(floor, rooms)}</div>{warning}</article>"""


def _local_plan(row):
    # Reuse the original view and measurement overlay. The fill has no borders
    # so slab subdivision lines do not resemble walls on the source sheet.
    plan = _plan(dict(row, cuts=[]))
    fill = []
    for cell in row.get("zone") or []:
        coords = " ".join(f"{_number(x)},{_number(y)}" for x, y in cell)
        fill.append(f'<polygon points="{coords}" fill="#087962" fill-opacity=".15"/>')
    return plan.replace("</svg>", '<g class="zone">' + "".join(fill) + "</g></svg>")


def _shot(frame, title):
    planned = [t for t in frame["targets"] if t["expected"]]
    seen = sum(t["seen"] for t in planned)
    state = "机位受阻" if frame["eye_blocked"] else f'入镜 {seen}/{len(planned)}'
    targets = "".join(f'<li>{escape(_KINDS.get(t["kind"], t["kind"]))} · {int(t["pixels"])} 像素 · '
                      f'{"入镜" if t["seen"] else "未达阈值"}</li>' for t in planned)
    caption = (f'朝{_DIRECTIONS[frame["facing"]]} · {_number(frame["fov"]):g}° · {state}'
               f'<details><summary>计划目标</summary><ul>{targets}</ul></details>')
    return _figure(title, f'<img src="{frame["name"]}" alt="{title}">', caption)


def _passed(row):
    return row["mode"] in ("single", "joint") and row["ok"]


def _room(r, n):
    rid, prev = r["id"], r["previous"]
    state = {"hold": "待补资料", "detail": "局部核对"}.get(r["mode"], "达标" if _passed(r) else "待核")
    style = "good" if _passed(r) else "review"
    prior = "达标" if _passed(prev) else "待核"
    if r["mode"] in ("single", "joint"):
        state = f"固定基准　{prior} → {state}"
    figs = [_figure("原图局部", _local_plan(r), f'<a href="#{rid.partition("R")[0]}">回看整层 ↑</a>')]
    for i, (old, new) in enumerate(zip(prev["frames"], r["frames"]), 1):
        figs += [_shot(old, f"单间 · 镜 {i}"), _shot(new, f"整层 · 镜 {i}")]
    for i, f in enumerate(r["frames"], 1):
        alt = f.get("alternate")
        if alt:
            figs.append(_figure(f'试算 · 镜 {i}', f'<img src="{alt["name"]}" alt="下俯试算">',
                                f'下俯 {int(alt["down"])}° · 单独参考'))
    scores = ""
    if r["iou"] is not None:
        zone = f'{_number(r["zone_iou"]):.1%}' if r["zone_iou"] is not None else "待核"
        inst = "达标" if r["instance_ok"] else "待核"
        if r["mode"] == "detail":
            inst = "仅局部"
        scores = f"""<div class="metrics">
<span>原轮廓交并比 <b>{_number(r["iou"]):.1%}</b></span><span>含柜体的分区交并比 <b>{zone}</b></span>
<span>门窗匹配 / 建模 / 复测 <b>{int(r["matched"])} / {int(r["measured"])} / {int(r["reference"])}</b></span>
<span>原机位 <b>{"达标" if r["camera_ok"] else "待核"}</b></span>
<span>分区与构件附加诊断 <b>{inst}</b></span></div>"""
    notes = "".join(f"<li>{escape(t)}</li>" for t in r["issues"])
    evidence = "".join(f"<li>{escape(t)}</li>" for t in r["notes"])
    cols = 4 if len(figs) in (4, 7, 8) else 3
    return f"""<article id="{rid}" class="room"><header><span class="num">{n:02}</span>
<h2>{escape(r["label"])}</h2><small>{rid}</small><strong class="{style}">{state}</strong></header>
<div class="grid shots" style="--cols:{cols}">{"".join(figs)}</div>
<div class="legend"><span><i style="color:#087665"></i>原轮廓</span>
<span><i style="color:#bd4e36;border-top-style:dashed"></i>独立复测</span><span>浅绿为含柜体的分区</span>
<span>扇形为镜头视角　● 规划目标　○ 复测点</span></div>{scores}
<ul class="notes">{notes}</ul>
<details><summary>查看原始核对记录</summary><ul>{evidence}</ul></details></article>"""


_CSS = _STYLE + """
.tools{gap:4px 20px}
.tools select{margin-right:auto}
.tools details{position:relative;margin:0}
.tools summary{padding:12px 0}
.checks{position:absolute;z-index:2;right:0;top:100%;width:240px;max-height:65vh;overflow:auto;padding:6px 16px 10px;
 background:white;border:1px solid var(--line);box-shadow:0 8px 16px #14352b1a}
article strong{padding:5px 10px;background:#e4ede7}
article .review{background:#f8ebd8}
.floor .grid{grid-template-columns:repeat(2,minmax(0,1fr))}
.floor button{max-height:52vh}
svg rect{vector-effect:non-scaling-stroke}
.shots{grid-auto-flow:row;grid-template-columns:repeat(var(--cols),minmax(0,1fr))}
.links{display:flex;flex-wrap:wrap;gap:5px 20px;font-size:14px;margin-top:13px}
.connection{overflow-wrap:anywhere}
.connection b{margin-right:5px}
.connection small{font-weight:500;letter-spacing:0}
.room>details{font-size:14px;margin-top:14px}
.room>details summary{color:var(--green)}
.room>details ul{margin-top:6px}
dialog section{overflow:auto;cursor:zoom-in}
dialog section.large{cursor:zoom-out}
dialog section.large>*{height:200%;width:200%;max-width:none}
@media screen and (max-width:1040px){
.shots{grid-template-columns:repeat(2,minmax(0,1fr))}
.tools{gap:2px 14px}
}
@media screen and (max-width:740px){
.floor .grid,.shots{grid-template-columns:1fr}
.tools select{max-width:none;width:100%}
.tools{font-size:13px;gap:0 8px;justify-content:space-between;padding-bottom:0}
.tools summary{padding:12px 0}
article strong{font-size:12px}
article{scroll-margin-top:115px}
article header{gap:6px}
.floor button{max-height:none}
.links{font-size:13px}
dialog section.large>*{width:290%}
}
@media print{
@page{size:A4 landscape;margin:10mm}
*{-webkit-print-color-adjust:exact;print-color-adjust:exact}
.intro,nav,dialog{display:none!important}
article,article:not(:first-of-type){padding:4mm 0 0}
article header{margin-bottom:4mm} article small{display:inline}
article header h2{font-size:17pt}
.floor figure button{height:94mm;max-height:none;aspect-ratio:auto}
.grid{grid-auto-flow:row!important}
.floor .grid{grid-template-columns:repeat(2,minmax(0,1fr))!important}
.shots{grid-template-columns:repeat(var(--cols),minmax(0,1fr))!important;gap:3mm}
.shots:has(figure:nth-child(5)) figure button{height:48mm;aspect-ratio:auto}
article header,.legend,.links,.metrics,.notes{margin-top:3mm}
.metrics{padding:6px 10px}
.links,.legend,.notes,.metrics,figcaption{font-size:9.5pt;line-height:1.45}
.links{gap:3px 16px}
.links a{display:inline!important;color:inherit;text-decoration:none}
figcaption{margin-top:4px}
figcaption b{font-size:10pt}
}
"""
_JS = _SCRIPT + """
const section = dialog.querySelector("section");
dialog.onclose = () => section.classList.remove("large");
section.onclick = () => section.classList.toggle("large");
document.querySelector("main").addEventListener("click", () => {
  document.querySelector(".tools details").open = false;
});
"""


def gallery(report):
    """Return one printed sheet per floor and room with local media only."""
    rows, floors = report["rows"], report["floors"]
    rooms = {r["id"]: r for r in rows}
    if len(floors) != len({f["id"] for f in floors}):
        raise ValueError("duplicate floor")
    if len(rooms) != len(rows) or sorted(rooms) != sorted(rid for f in floors for rid in f["rooms"]):
        raise ValueError("floor membership mismatch")
    for floor in floors:
        _validate(floor, rooms)
    passed = sum(_passed(r) for r in rows)
    prior = sum(_passed(r["previous"]) for r in rows)
    diagnostic = sum(r["mode"] in ("single","joint") and r["instance_ok"] for r in rows)
    pages = "".join(_floor(f, rooms, i) for i, f in enumerate(floors, 1))
    pages += "".join(_room(r, i) for i, r in enumerate(rows, 1))
    menu = "".join(f'<option value="{f["id"]}">整层 · {f["id"]}</option>' for f in floors)
    menu += "".join(f'<option value="{r["id"]}">{i:02} · {escape(r["label"])}　{r["id"]}</option>'
                    for i, r in enumerate(rows, 1))
    simple = [("image", "原图"), ("numbers", "编号"), ("zone", "分区填充")]
    layers = [("part-" + k, v[0]) for k, v in _LAYERS.items()] + [
        ("outline", "原轮廓"), ("survey", "复测轮廓"), ("view", "镜头"), ("points", "目标")]
    hide = ",".join(f'body:has(#show-{k}:not(:checked)) {"svg image" if k == "image" else "."+k}'
                    for k, _ in simple + layers) + "{display:none}"

    def checks(items):
        return "".join(f'<label><input type="checkbox" id="show-{k}" checked>{t}</label>' for k, t in items)

    digest = base64.b64encode(hashlib.sha256(_JS.encode()).digest()).decode()
    return f"""<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src 'self' file:; style-src 'unsafe-inline'; script-src 'sha256-{digest}'; base-uri 'none'; form-action 'none'">
<title>整层白模与原机位对照 · 甲第 Agent</title><style>{_CSS}{hide}</style></head>
<body><div class="wrap intro"><div class="kicker">甲第 Agent　 /　 工作流二　 ·　 空间复核</div>
<header><h1>整层白模与原机位对照</h1>
<div class="summary"><span><b>{len(floors)}</b>层</span><span><b>{len(rows)}</b>间</span>
<span>固定基准 <b>{prior} → {passed}</b> 间</span><span>分区与构件附加诊断 <b>{diagnostic}</b> 间</span></div></header>
<p>先按整层核对构件和相邻空间，再逐间对比单间白模与整层白模在同一机位的视野。含柜体的分区、构件编号诊断与下俯试算另列，均不改写固定基准。示意高度不作施工依据。点击图像放大。</p></div>
<nav><div class="wrap tools"><select aria-label="定位图纸或房间"><option value="">定位图纸或房间</option>{menu}</select>
{checks(simple)}<details><summary>图层</summary><div class="checks">{checks(layers)}</div></details></div></nav>
<main class="wrap">{pages}</main>
<dialog aria-label="放大查看"><header><b></b><button type="button">关闭</button></header><section></section></dialog>
<script>{_JS}</script></body></html>"""
