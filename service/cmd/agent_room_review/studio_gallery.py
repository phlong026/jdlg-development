"""Offline plan, whole-floor baseline and proposed camera contact sheets."""
import base64
import hashlib
from html import escape
import math

from floor_gallery import _CSS, _JS, _LAYERS, _floor, _local_plan, _validate
from whitebox_gallery import _KINDS, _figure, _number


_REASONS = dict(unbound="计划主体未能唯一绑定，保留原位，未评分", stance="站位净距不足或超出本房", lens_or_angle="机高、视场角或转角超限",
                blank="留白过多", subject="主体占屏、裁切或遮挡待核", subject_size="画面主体过小")


def _fan(camera, scale, radius, old):
    """SVG has the same downwards Y as the measured plan and the camera."""
    x, y, _ = map(_number, camera["Eye"])
    u, v, _ = map(_number, camera["Look"])
    fov = _number(camera["FOV"])
    if (x == u and y == v) or camera["OrthoWidth"] or not 0 < fov < 180 or scale <= 0:
        raise ValueError("invalid plan camera")
    theta = math.degrees(math.atan2(v - y, u - x))
    half = math.radians(fov / 2)
    dx, dy = radius * math.cos(half), radius * math.sin(half)
    group, colour, dash = ("old", "#a44b06", "5 3") if old else ("new", "#075bbd", "none")
    return (f'<g class="{group}" transform="translate({x/scale:g} {y/scale:g}) rotate({theta:g})" '
            f'fill="{colour}" stroke="{colour}" stroke-width="1.6">'
            f'<path d="M0 0 L{dx} {-dy} A{radius} {radius} 0 0 1 {dx} {dy} Z" '
            f'fill-opacity=".14" stroke-dasharray="{dash}"/>'
            f'<path d="M0 0 H{radius}" stroke-dasharray="{dash}"/>'
            f'<path d="M{radius} 0 l{-radius*.15} {-radius*.06} v{radius*.12} Z"/>'
            f'<circle r="{radius*(.09 if old else .065)}" stroke="white" stroke-width="1"/></g>')


def _plan(r, old, new):
    svg = _local_plan(dict(r, frames=[]))
    xs, ys = zip(*r["polygon"])
    span = max(max(xs) - min(xs), max(ys) - min(ys))
    scale = _number(r["scale"])
    fans = _fan(old, scale, span * .32, True) + _fan(new, scale, span * .26, False)
    marks = []
    for e in r.get("repairs", []):
        if not e["accepted"]:
            continue
        a, b = map(_number,e["to"]["a"])
        x, y = map(_number,e["to"]["b"])
        if e["action"]=="round":
            marks.append(f'<ellipse cx="{(a+x)/2}" cy="{(b+y)/2}" rx="{(x-a)/2}" ry="{(y-b)/2}" />')
        else:
            marks.append(f'<line x1="{a:g}" y1="{b:g}" x2="{x:g}" y2="{y:g}"/>')
    for pt in r["points"]:
        if "center" in pt:
            a,b = map(_number,pt["center"])
            marks.append(f'<circle cx="{a}" cy="{b}" r="{span*.013}"/>')
    overlay = f'<g class="corrections" fill="none" stroke="#b41c79" stroke-width="{span*.007}">{"".join(marks)}</g>'
    return svg.replace("</svg>", fans + overlay + "</svg>")


def _stats(targets):
    area = max(_number(t["fraction"]) for t in targets)
    crop = 1 - min(_number(t["in_frame"]) for t in targets)
    visible = [_number(t["unoccluded"]) for t in targets if t["in_frame"] > 0]
    obstruction = f"{1 - min(visible):.1%}" if visible else "待核"
    return f"占屏 {area:.1%}　裁切 {crop:.1%}　遮挡 {obstruction}"


def _shot(title, name, camera, q, points):
    result = "本镜构图通过" if q["pass"] else "本镜构图待核"
    pitch = _number(q["pitch_deg"])
    tilt = "平视" if abs(pitch) < .05 else f'{"下俯" if pitch > 0 else "上仰"} {abs(pitch):.1f}°'
    stance = "站位可用" if q["standing"] else "站位受阻"
    if "unbound" in (q["reasons"] or []):
        stance = "未评分"
    targets = q["targets"]
    stats = _stats(targets) if targets else "缺少主体测量"
    names = {p["part"]: escape(_KINDS.get(p["kind"], p["kind"]) + " · " + p["component"])
             for p in points if p.get("part") and p.get("component")}
    lines = ""
    for t in targets:
        index = int(t["index"])
        label = names.get(index, f"构件 {index}")
        lines += f'<li>{label} · {_stats([t])}</li>'
    for reason in dict.fromkeys(q["reasons"] or []):
        lines += f'<li>{escape(_REASONS.get(reason, reason))}</li>'
    caption = (f'{result} · {_number(camera["FOV"]):g}° · {_number(camera["Eye"][2]):.2f} m · {tilt}'
               f'<div>{stance}　{stats}</div>'
               f'<details><summary>逐项测量 · 入镜 {int(q["visible"])}/{len(targets)}</summary>'
               f'<ul>{lines}<li>画面留白 {_number(q["blank"]):.1%}</li></ul></details>')
    return _figure(title, f'<img src="{name}" alt="{title}">', caption)


def _pair(r, i):
    n = i + 1
    prev, photo = r["previous"]["frames"][i], r["photos"][i]
    if photo["name"] != f'{r["id"]}-V{n}-photo.png':
        raise ValueError("incorrect photo asset")
    old, new = prev["extrinsics"], photo["camera"]
    original, selected = photo["original"], photo["selected"]
    caption = (f'<span class="key-old">虚线原机位</span>　<span class="key-new">实线选定机位</span>'
               f'<div>试算 {int(photo["tried"])} 个机位 · 构图分 {_number(original["score"]):g} → '
               f'{_number(selected["score"]):g}（本轮）</div>'
               f'<a href="{r["frames"][i]["name"]}" target="_blank" rel="noopener">查看纠错后原机位 ↗</a>')
    return (_figure(f"原图 · 镜 {n}", _plan(r, old, new), caption)
            + _shot(f"上轮 · 镜 {n}", prev["name"], old, r["prev_quality"][i], r["previous"]["points"])
            + _shot(f"本轮 · 镜 {n}", photo["name"], new, selected, r["points"]))


def _iou(row):
    return f'{_number(row["zone_iou"]):.1%}' if row["zone_iou"] is not None else "待核"


def _state(row, key):
    if row["mode"] not in ("single", "joint"):
        return "仅局部" if row["mode"] == "detail" else "待补资料"
    return "达标" if row[key] else "待核"


def _room(r, n):
    rid, prev = r["id"], r["previous"]
    count = len(r["frames"])
    if len(r["photos"]) != count or len(r["prev_quality"]) != count:
        raise ValueError("incomplete photo comparison")
    figures = "".join(_pair(r, i) for i in range(count))
    if not figures:
        figures = _figure("原图", _local_plan(r), "待补资料后再规划机位")
    state = {"detail": "局部核对", "hold": "待补资料"}.get(r["mode"], "综合" + _state(r, "composed_ok"))
    style = "good" if _state(r, "composed_ok") == "达标" else "review"
    stages = (("上轮原机位", prev, "instance_ok"), ("纠错后原机位", r, "repaired_ok"),
              ("原口径入镜", r, "selected_visible_ok"), ("站位复核", r, "planned_ok"),
              ("构图", r, "composed_ok"))
    metrics = "".join(f'<span>{label} <b>{_state(row, key)}</b></span>' for label, row, key in stages)
    notes = "".join(f'<li>{escape(note)}</li>' for note in r["explain"])
    evidence = "".join(f'<li>识读 {n} · {escape(item["note"])}</li>'
                       for n,item in enumerate(r.get("construction",{}).get("observations",[]),1))
    evidence += "".join(f'<li>初始记录 · {escape(note)}</li>' for note in r["notes"])
    return f"""<article id="{rid}" class="room"><header><span class="num">{n:02}</span>
<h2>{escape(r["label"])}</h2><small>{rid}</small>
<a href="#{rid.partition("R")[0]}">回看整层 ↑</a><strong class="{style}">{state}</strong></header>
<div class="grid shots" style="--cols:3">{figures}</div>
<div class="metrics"><span>分区交并比 <b>{_iou(prev)} → {_iou(r)}</b></span>{metrics}</div>
<ul class="notes">{notes}</ul>
<p class="legend">粉色标记为本轮修正，扇形长度仅示意。按目标分别取最大占屏、最大裁切和最大遮挡。仅作白模预检，未验收成图或施工尺寸。</p>
<details><summary>原图核对依据</summary><ul>{evidence}</ul></details></article>"""


_STYLE = _CSS + """
.key-old{color:#904209}.key-new{color:#075bbd}
.room header a{font-size:13px}
.room figcaption>div{margin-top:3px;font-variant-numeric:tabular-nums}
.room figcaption details{margin-top:4px}
.room .legend{margin-top:10px}
@media screen and (min-width:741px) and (max-width:1040px){
 .shots{grid-template-columns:repeat(3,minmax(0,1fr))}
}
@media screen and (max-width:740px){
 .room figure:nth-child(3n+4){border-top:1px solid var(--line);padding-top:20px}
 .room header a{display:none}
}
@media print{
 .room .shots figure button{height:72mm;aspect-ratio:auto}
 .room .shots:has(figure:nth-child(4)) figure button{height:41mm}
 .room .shots figcaption{font-size:8.5pt}
 .room .shots figcaption b{font-size:9pt;margin-right:6px}
 .room .metrics{gap:4px 14px}
 .room .legend{font-size:8pt}
 .room .notes{padding-left:16px}
}
"""


def gallery(report):
    """Return a single document referencing only this run's local files."""
    rows, floors = report["rows"], report["floors"]
    rooms = {r["id"]: r for r in rows}
    if len(floors) != len({f["id"] for f in floors}):
        raise ValueError("duplicate floor")
    if len(rooms) != len(rows) or sorted(rooms) != sorted(rid for f in floors for rid in f["rooms"]):
        raise ValueError("floor membership mismatch")
    for floor in floors:
        _validate(floor, rooms)
    pages = "".join(_floor(f, rooms, i) for i, f in enumerate(floors, 1))
    pages += "".join(_room(r, i) for i, r in enumerate(rows, 1))
    menu = "".join(f'<option value="{f["id"]}">整层 · {f["id"]}</option>' for f in floors)
    menu += "".join(f'<option value="{r["id"]}">{i:02} · {escape(r["label"])}　{r["id"]}</option>'
                    for i, r in enumerate(rows, 1))
    simple = [("image", "原图"), ("old", "原机位"), ("new", "选定机位"), ("corrections", "修正")]
    layers = [("part-" + k, v[0]) for k, v in _LAYERS.items()] + [
        ("numbers", "编号"), ("zone", "分区填充"), ("outline", "原轮廓"), ("survey", "复测轮廓"), ("points", "目标")]
    hide = ",".join(f'body:has(#show-{k}:not(:checked)) {"svg image" if k == "image" else "."+k}'
                    for k, _ in simple + layers) + "{display:none}"

    def checks(items):
        return "".join(f'<label><input type="checkbox" id="show-{k}" checked>{t}</label>' for k, t in items)

    digest = base64.b64encode(hashlib.sha256(_JS.encode()).digest()).decode()
    prior = sum(_state(r["previous"], "instance_ok") == "达标" for r in rows)
    fixed = sum(_state(r, "repaired_ok") == "达标" for r in rows)
    visible = sum(_state(r, "selected_visible_ok") == "达标" for r in rows)
    planned = sum(_state(r, "planned_ok") == "达标" for r in rows)
    composed = sum(_state(r, "composed_ok") == "达标" for r in rows)
    return f"""<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src 'self' file:; style-src 'unsafe-inline'; script-src 'sha256-{digest}'; base-uri 'none'; form-action 'none'">
<title>整层纠错与摄影机位对照 · 甲第 Agent</title><style>{_STYLE}{hide}</style></head>
<body><div class="wrap intro"><div class="kicker">甲第 Agent　 /　 工作流二　 ·　 {len(floors)} 层　 {len(rows)} 间</div>
<header><h1>整层纠错与摄影机位对照</h1>
<div class="summary"><span>原机位达标 <b>{prior} → {fixed}</b></span><span>选定后入镜 <b>{visible}</b></span><span>含站位 <b>{planned}</b></span>
<span>构图达标 <b>{composed}</b></span></div></header>
<p>各项均含平面检查，纠错后另核复合桌中心。选定机位依次检查入镜、站位、构图。局部核对不计入整间达标。点击图像放大，使用图层切换前后视场。</p></div>
<nav><div class="wrap tools"><select aria-label="定位图纸或房间"><option value="">定位图纸或房间</option>{menu}</select>
{checks(simple)}<details><summary>图层</summary><div class="checks">{checks(layers)}</div></details></div></nav>
<main class="wrap">{pages}</main>
<dialog aria-label="放大查看"><header><b></b><button type="button">关闭</button></header><section></section></dialog>
<script>{_JS}</script></body></html>"""
