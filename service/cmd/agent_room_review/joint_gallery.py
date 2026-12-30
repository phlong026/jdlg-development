"""Offline contact sheets for planned views and verified multi-shot coverage."""
import base64
import hashlib
from html import escape

from floor_gallery import _JS, _LAYERS, _floor, _local_plan
from studio_gallery import _STYLE, _fan, _iou, _shot, _state
from whitebox_gallery import _KINDS, _check_names, _figure, _number


_REASON = dict(detail_pair="局部补镜",preserved="本房原计划", cross="跨空间取景", split="联合分镜",
               incomplete="未完整覆盖", unbound="主体绑定待核", search_limit="已达搜索上限",
               split_limit="已达分镜上限", disconnected="缺少共同参照")


def _validate(floor, rooms):
    key = floor["id"]
    if (not floor["rooms"] or floor["page"] != key+".png" or floor["obj"] != key+"-floor.obj"
            or floor["overview"] != key+"-floor.png"):
        raise ValueError("wrong floor assets")
    for rid in floor["rooms"]:
        row = rooms[rid]
        _check_names(dict(row, overview="", obj=""))
        prev = row["previous"]
        if (row["page"] != floor["page"] or row["size"] != floor["size"] or prev["id"] != rid
                or any(row[k] and row[k] != floor[k] for k in ("overview","obj"))
                or not len(row["frames"]) == len(row["joint"]) == len(row["photos"]) == len(prev["photos"])
                or _number(row["scale"]) <= 0):
            raise ValueError("incorrect room comparison")
        for n, view in enumerate(row["joint"],1):
            name = f"{rid}-V{n}-photo.png"
            if (row["photos"][n-1]["name"] != name or prev["photos"][n-1]["name"] != "previous/"+name
                    or len(view["shots"]) > 3):
                raise ValueError("incorrect source view")
            covered = set()
            for j, shot in enumerate(view["shots"],1):
                if shot["name"] != f"{rid}-V{n}-J{j}.png":
                    raise ValueError("incorrect result asset")
                src, portal = shot["source"], shot.get("portal")
                if src != rid:
                    part = next((c for c in floor["components"] if c["id"] == portal), None)
                    if (not part or rid not in part["rooms"] or part["kind"] not in ("door","virtual")
                            or src not in (*part["rooms"],"landing","retained")):
                        raise ValueError("unrelated standing source")
                elif portal:
                    raise ValueError("unexpected opening")
                covered.update(t["index"] for t in shot["quality"]["targets"])
            if view["pass"] and (not covered or covered != set(view["expected"])):
                raise ValueError("incomplete subject coverage")


def _plan(r, floor, old, shots):
    # Expand the drawing, never the measured footprint. A borrowed station
    # and the far face of its opening can both lie outside the room crop.
    svg = _local_plan(dict(r,frames=[]))
    scale = _number(r["scale"])
    points = list(r["polygon"]) + r.get("survey_polygon",[])
    xs, ys = zip(*points)
    span = max(max(xs)-min(xs),max(ys)-min(ys))
    symbols, openings = [], []
    for j, camera in enumerate([old]+[s["camera"] for s in shots]):
        radius = span*(.29 if not j else .24)
        symbols.append(_fan(camera,scale,radius,j==0))
        x,y = [v/scale for v in camera["Eye"][:2]]
        points.extend(((x-radius,y-radius),(x+radius,y+radius)))
        if j and len(shots)>1:
            symbols.append(f'<text class="new" x="{x}" y="{y}" text-anchor="middle" dy="-.45em" '
                           f'font-size="{span*.058}" font-weight="700" stroke="white" stroke-width="3" '
                           f'paint-order="stroke" fill="#075bbd">{j}</text>')
    for part in floor["components"]:
        if not any(s.get("portal")==part["id"] for s in shots):
            continue
        for face in (part,part.get("opposite")):
            if face:
                a,b = map(_number,face["a"])
                c,d = map(_number,face["b"])
                points.extend(((a,b),(c,d)))
                openings.append(f'<line x1="{a}" y1="{b}" x2="{c}" y2="{d}">'
                                f'<title>{escape(part["id"])}</title></line>')
    xs,ys = zip(*points)
    pad = max(1,span*.07)
    x,y = min(xs)-pad,min(ys)-pad
    box = f'{x} {y} {max(xs)-x+pad} {max(ys)-y+pad}'
    prefix, _, remainder = svg.partition('viewBox="')
    svg = prefix+'viewBox="'+box+'"'+remainder.partition('"')[2]
    marks = f'<g class="portals" stroke="#b41c79" stroke-width="4">{"".join(openings)}</g>'
    return svg.replace("</svg>",marks+"".join(symbols)+"</svg>")


def _pair(r,floor,rooms,i):
    rid,n = r["id"],i+1
    previous,local,view = r["previous"]["photos"][i],r["photos"][i],r["joint"][i]
    shots = view["shots"] or [dict(name=local["name"],camera=local["camera"],quality=local["selected"],source=rid)]
    status = _REASON.get(view["reason"],"待核")
    caption = (f'{status} · 加试 {int(view["tried"])} 个机位'
               '<div><span class="key-old">橙虚线为上轮</span>　<span class="key-new">蓝实线为本轮</span></div>'
               f'<a href="{local["name"]}" target="_blank" rel="noopener">本轮本房试算 ↗</a>')
    if len(shots)>1:
        shared = [escape(c["id"]) for c in floor["components"] if c.get("index")
                  and sum(c["index"] in (s.get("landmarks") or []) for s in shots)>1]
        if shared:
            caption += '<details><summary>共同参照 · '+shared[0]+'</summary>'+" / ".join(shared)+"</details>"
    figures = [_figure(f"原图 · 镜 {n}",_plan(r,floor,previous["camera"],shots),caption),
               _shot(f"上轮 · 镜 {n}",previous["name"],previous["camera"],previous["selected"],r["previous"]["points"])]
    labels = {p["part"]:_KINDS.get(p["kind"],p["kind"]) for p in r["points"] if p.get("part")}
    for j,shot in enumerate(shots,1):
        src = shot["source"]
        place = {rid:"本房","landing":"公共地面","retained":"复核通道"}.get(src)
        if place is None:
            place = rooms[src]["label"]
        if shot.get("portal"):
            place += " · "+shot["portal"]
        title = f'本轮 · 镜 {n}.{j}' if view["shots"] else f'本房保留图 · 镜 {n}'
        subjects = "、".join(labels.get(t["index"],f'构件 {t["index"]}') for t in shot["quality"]["targets"])
        caption = f'<div class="source">{escape(place)}　{escape(subjects)}</div>'
        card = _shot(title,shot["name"],shot["camera"],shot["quality"],r["points"])
        figures.append(card.replace("</b>","</b>"+caption,1))
    return f'<div class="grid shots" style="--cols:{len(figures)}">{"".join(figures)}</div>'


def _room(r,floor,rooms,n):
    rid,prev = r["id"],r["previous"]
    status = {"hold":"待补资料","detail":"局部核对"}.get(r["mode"],"综合"+_state(r,"joint_ok"))
    style = "good" if _state(r,"joint_ok")=="达标" else "review"
    panels = "".join(_pair(r,floor,rooms,i) for i in range(len(r["joint"])))
    if not panels:
        panels = _figure("原始图纸",_local_plan(r),"待补资料后再规划机位")
    notes = "".join(f'<li>{escape(note)}</li>' for note in r["explain"])
    stages = (("上轮综合",prev,"composed_ok"),("本轮本房",r,"composed_ok"),("联合复核",r,"joint_ok"))
    metrics = "".join(f'<span>{title} <b>{_state(row,key)}</b></span>' for title,row,key in stages)
    return f"""<article id="{rid}" class="room"><header><span class="num">{n:02}</span>
<h2>{escape(r["label"])}</h2><small>{rid}</small><a href="#{floor["id"]}">回看整层 ↑</a>
<strong class="{style}">{status}</strong></header>{panels}
<div class="metrics"><span>分区交并比 <b>{_iou(prev)} → {_iou(r)}</b></span>{metrics}</div>
<ul class="notes">{notes}</ul>
<p class="legend">粉色标出取景开口，扇形仅示意方向和视角。占屏、裁切、遮挡分别显示组内最大值。仅作白模预检。</p></article>"""


_CSS = _STYLE + """
.source{font-weight:600;color:var(--green)}
.shots+.shots{margin-top:18px}
@media screen and (min-width:741px) and (max-width:1040px){
 .room .shots{grid-template-columns:repeat(var(--cols),minmax(0,1fr))}
}
@media print{
 .room .shots figure button,.room .shots:has(figure:nth-child(4)) figure button{height:66mm}
 .room .shots[style="--cols:5"] figure button{height:44mm}
 .room:has(.shots+.shots) .shots figure button{height:36mm}
 .room:has(.shots+.shots) figcaption{font-size:7.5pt;line-height:1.25}
 .shots+.shots{margin-top:2mm}
 .room figcaption>div{margin-top:1px}
}
"""


def gallery(report):
    rows,floors = report["rows"],report["floors"]
    rooms = {r["id"]:r for r in rows}
    byroom = {rid:f for f in floors for rid in f["rooms"]}
    if (len(rooms)!=len(rows) or len({f["id"] for f in floors})!=len(floors)
            or sorted(rooms)!=sorted(rid for f in floors for rid in f["rooms"])):
        raise ValueError("floor membership mismatch")
    for floor in floors:
        _validate(floor,rooms)
    pages = "".join(_floor(f,rooms,i) for i,f in enumerate(floors,1))
    pages += "".join(_room(r,byroom[r["id"]],rooms,i) for i,r in enumerate(rows,1))
    menu = "".join(f'<option value="{f["id"]}">整层 · {f["id"]}</option>' for f in floors)
    menu += "".join(f'<option value="{r["id"]}">{i:02} · {escape(r["label"])}　{r["id"]}</option>'
                    for i,r in enumerate(rows,1))
    simple = [("image","原图"),("old","上轮"),("new","本轮"),("portals","开口")]
    layers = [("part-"+k,v[0]) for k,v in _LAYERS.items()] + [
        ("numbers","编号"),("zone","分区填充"),("outline","原轮廓"),("survey","复测轮廓"),("points","目标")]
    hide = ",".join(f'body:has(#show-{k}:not(:checked)) {"svg image" if k=="image" else "."+k}'
                    for k,_ in simple+layers)+"{display:none}"

    def checks(items):
        return "".join(f'<label><input type="checkbox" id="show-{k}" checked>{label}</label>' for k,label in items)

    digest = base64.b64encode(hashlib.sha256(_JS.encode()).digest()).decode()
    prior = sum(_state(r["previous"],"composed_ok")=="达标" for r in rows)
    local = sum(_state(r,"composed_ok")=="达标" for r in rows)
    passed = sum(_state(r,"joint_ok")=="达标" for r in rows)
    return f"""<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src 'self' file:; style-src 'unsafe-inline'; script-src 'sha256-{digest}'; base-uri 'none'; form-action 'none'">
<title>跨空间与联合摄影对照 · 甲第 Agent</title><style>{_CSS}{hide}</style></head>
<body><div class="wrap intro"><div class="kicker">甲第 Agent　 /　 工作流二　 ·　 {len(floors)} 层　 {len(rows)} 间</div>
<header><h1>跨空间与联合摄影对照</h1><div class="summary"><span>整间达标 <b>{prior} → {passed}</b></span>
<span>限本房机位 <b>{local}</b></span></div></header>
<p>逐镜对照上轮与本轮。联合分镜需覆盖原计划主体，局部核对不计整间达标。点击图像放大，再次点击可查看细节。</p></div>
<nav><div class="wrap tools"><select aria-label="定位图纸或房间"><option value="">定位图纸或房间</option>{menu}</select>
{checks(simple)}<details><summary>图层</summary><div class="checks">{checks(layers)}</div></details></div></nav>
<main class="wrap">{pages}</main>
<dialog aria-label="放大查看"><header><b></b><button type="button">关闭</button></header><section></section></dialog>
<script>{_JS}</script></body></html>"""
