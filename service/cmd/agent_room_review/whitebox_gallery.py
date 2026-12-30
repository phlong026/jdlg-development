"""Offline, read-only comparison sheet for a validated whitebox report."""
import base64
import hashlib
from html import escape
import math


_DIRECTIONS = {"a": "图上", "b": "图右", "c": "图下", "d": "图左"}
_KINDS = dict(window="窗", door="门", bed="床", sink="水槽", basin="台盆", toilet="坐便器",
              table="桌", desk="书桌", wardrobe="衣柜", shower="淋浴", dryer="烘干机",
              cooktop="灶台", washer="洗衣机", cabinet="柜体", island="岛台", sofa="沙发")


def _number(value):
    if type(value) not in (float, int) or not math.isfinite(value):
        raise ValueError("invalid gallery coordinate")
    return value


def _check_names(row):
    # Never copy arbitrary paths into links. A room may only use its own page
    # and the exact assets belonging to its view sequence.
    key = row["id"]
    page, _, room = key.partition("R")
    doc, _, sheet = page.partition("P")
    if not doc.startswith("D") or not all(v.isascii() and v.isdigit()
                                           for v in (doc[1:], sheet, room)):
        raise ValueError("invalid room id")
    if row["page"] != page + ".png":
        raise ValueError("page mismatch")
    for field, ext in (("overview", ".png"), ("obj", ".obj")):
        if row[field] and row[field] != key + ext:
            raise ValueError("model mismatch")
    for n, frame in enumerate(row["frames"], 1):
        if frame["name"] != f"{key}-V{n}.png":
            raise ValueError("view mismatch")
        if "alternate" in frame and frame["alternate"]["name"] != f"{key}-V{n}-pitch.png":
            raise ValueError("trial mismatch")


def _camera(frame, index, radius):
    x, y = map(_number, frame["origin"])
    theta = (list(_DIRECTIONS).index(frame["facing"]) - 1) * math.pi / 2
    angle = math.radians(_number(frame["fov"])) / 2

    def xy(a, k=1):
        return f"{x + radius * k * math.cos(a):.2f},{y + radius * k * math.sin(a):.2f}"

    # The fan marks angular extent only. Its radius does not encode range.
    colour = "#a13920" if frame["eye_blocked"] else "#aa5705"
    return (f'<g stroke="{colour}" fill="{colour}">'
            f'<path fill-opacity=".11" stroke-dasharray="4 3" d="M{x},{y} L{xy(theta-angle)} '
            f'A{radius},{radius} 0 0 1 {xy(theta+angle)} Z"/>'
            f'<path d="M{x},{y} L{xy(theta)}" stroke-width="2"/>'
            f'<path d="M{xy(theta)} L{xy(theta-.11,.78)} L{xy(theta+.11,.78)} Z"/>'
            f'<circle cx="{x}" cy="{y}" r="{radius*.09}" stroke="white"/>'
            f'<text x="{x}" y="{y}" dy=".35em" font-size="{radius*.12}" '
            f'text-anchor="middle" fill="white" stroke="none">{index}</text></g>')


def _plan(row):
    w, h = map(_number, row["size"])
    polygon = [tuple(map(_number, p)) for p in row["polygon"]]
    x, y, dx, dy = 0, 0, w, h
    if polygon:
        xs, ys = zip(*(polygon + [tuple(map(_number, q)) for q in row.get("survey_polygon", [])]))
        pad = max(1, max(max(xs) - min(xs), max(ys) - min(ys)) * .095)
        x, y = max(0, min(xs) - pad), max(0, min(ys) - pad)
        dx, dy = min(w, max(xs) + pad) - x, min(h, max(ys) + pad) - y
    if min(w, h, dx, dy) <= 0:
        raise ValueError("invalid drawing bounds")
    pieces = [f'<svg viewBox="{x} {y} {dx} {dy}" role="img" aria-label="原始平面图与核对标记">',
              f'<image href="{row["page"]}" width="{w}" height="{h}" preserveAspectRatio="none"/>']
    if polygon:
        coords = " ".join(f"{u},{v}" for u, v in polygon)
        pieces.append(f'<polygon class="outline" points="{coords}" fill="none" stroke="#087665" stroke-width="2"/>')
        if row.get("survey_polygon"):
            coords = " ".join(f"{_number(u)},{_number(v)}" for u,v in row["survey_polygon"])
            pieces.append(f'<polygon class="survey" points="{coords}" stroke-dasharray="6 4" fill="none" stroke="#bd4e36" stroke-width="2"/>')
        for kind, *line in row["cuts"]:
            a, b, c, d = map(_number, line)
            colour = dict(door="#6841ad", window="#006ecd", open="#727e89", unknown="#a13920")[kind]
            dash = 'stroke-dasharray="4 4"' if kind in ("open", "unknown") else ""
            pieces.append(f'<line class="cuts" x1="{a}" y1="{b}" x2="{c}" y2="{d}" '
                          f'stroke="{colour}" stroke-width="4" {dash}/>')
        radius = max(dx, dy) * .22
        pieces.append('<g class="view">')
        for n, frame in enumerate(row["frames"], 1):
            pieces.append(_camera(frame, n, radius))
        pieces.append('</g><g class="points">')
        for pt in row["points"]:
            a, b = map(_number, pt["point"])
            colour = "#006958" if pt["ok"] else "#ac3015"
            if pt["survey"]:
                c, d = map(_number, pt["survey"])
                pieces.append(f'<line x1="{a}" y1="{b}" x2="{c}" y2="{d}" stroke="{colour}"/>'
                              f'<circle cx="{c}" cy="{d}" r="{radius*.064}" fill="none" '
                              f'stroke="{colour}" stroke-width="2"/>')
            pieces.append(f'<circle cx="{a}" cy="{b}" r="{radius*.032}" stroke="white" fill="{colour}"/>')
        pieces.append("</g>")
    return "".join(pieces) + "</svg>"


def _figure(title, image, caption):
    return (f'<figure><button type="button" aria-label="放大{title}">{image}</button>'
            f'<figcaption><b>{title}</b>{caption}</figcaption></figure>')


def _shot(frame, n):
    direction = _DIRECTIONS[frame["facing"]]
    targets = frame["targets"]
    expected = [t for t in targets if t["expected"]]
    seen = sum(bool(t["seen"]) for t in expected)
    state = '机位受阻' if frame["eye_blocked"] else f'计划内可见 {seen}/{len(expected)}'
    details = []
    for t in targets:
        name = escape(_KINDS.get(t["kind"], t["kind"]))
        status = "入镜" if t["seen"] else "未达可见阈值"
        scope = "计划内" if t["expected"] else "计划外"
        details.append(f'<li>{name} · {scope} · {int(t["pixels"])} 像素 · {status}</li>')
    caption = (f'朝{direction} · {_number(frame["fov"]):g}° · {state}'
               f'<details><summary>目标可见性</summary><ul>{"".join(details)}</ul></details>')
    if "alternate" in frame:
        alt = frame["alternate"]
        caption += (f'<a target="_blank" rel="noopener" href="{alt["name"]}">另看下俯 {int(alt["down"])}° 试算图 ↗</a>')
    return _figure(f"透视 {n:02}", f'<img src="{frame["name"]}" alt="透视参考图 {n}">', caption)


def _room(row, n):
    _check_names(row)
    mode = row["mode"]
    state = {"hold": "待补资料", "detail": "局部核对"}.get(mode, "基准通过 · 边界待核" if row["ok"] and row.get("boundary_ok") is False else "诊断通过" if row["ok"] else "待复核")
    cls = "good" if row["ok"] and mode in ("single", "joint") else "review"
    label = escape(row["label"])
    key = row["id"]
    figures = [_figure("原始户型", _plan(row),
                       f'<a href="{row["page"]}" target="_blank" rel="noopener">查看整页 ↗</a>')]
    if row["overview"]:
        obj = f'<a download href="{row["obj"]}">下载 OBJ ↓</a>' if row["obj"] else ""
        figures.append(_figure("轴测白模", f'<img src="{row["overview"]}" alt="白模轴测图">', obj))
    for index, frame in enumerate(row["frames"], 1):
        figures.append(_shot(frame, index))
    for i, frame in enumerate(row["frames"],1):
        alt = frame.get("alternate")
        if alt:
            caption = f'镜头 {i} · 下俯 {int(alt["down"])}° · 单独试算'
            figures.append(_figure("备选透视", f'<img src="{alt["name"]}" alt="备选透视">', caption))
    notes = "".join(f"<li>{escape(t)}</li>" for t in row["notes"])
    metrics = ""
    if row.get("iou") is not None:
        pts = row["points"]
        anchors = sum(bool(t["ok"]) for t in pts)
        spans = " / ".join(str(int(row[k])) for k in ("matched", "measured", "reference"))
        metrics = (f'<div class="metrics"><span>轮廓交并比 <b>{_number(row["iou"]):.1%}</b></span>'
                   f'<span>目标对齐 <b>{anchors}/{len(pts)}</b></span>'
                   f'<span>门窗匹配 / 建模 / 复核 <b>{spans}</b></span>'
                   f'<span>图纸核对 <b>{"通过" if row["plan_ok"] else "待核"}</b></span>'
                   f'<span>机位核对 <b>{"通过" if row["camera_ok"] else "待核"}</b></span></div>')
    return (f'<article id="r{n}"><header><span class="num">{n:02}</span><h2>{label}</h2>'
            f'<small>{key}</small><strong class="{cls}">{state}</strong></header>'
            f'<div class="grid">{"".join(figures)}</div>{metrics}'
            f'{"<ul class=notes>"+notes+"</ul>" if notes else ""}</article>')


_STYLE = """
*{box-sizing:border-box}
:root{--ink:#1d3432;--green:#006958;--line:#d3dcd7;--muted:#586762;--paper:#fafbf8}
body{margin:0;background:var(--paper);color:var(--ink);font:15px/1.6 system-ui,"PingFang SC","Microsoft YaHei",sans-serif;font-variant-numeric:tabular-nums}
h1,h2,p,figure,ul{margin:0}h1,h2{line-height:1.28;text-wrap:balance}
a{color:var(--green);text-underline-offset:4px}a:hover{text-decoration-thickness:2px}
header,.tools,.metrics,.legend{display:flex;align-items:center;gap:12px;flex-wrap:wrap}
.wrap{width:min(94%,1540px);margin:auto}
.intro{padding:34px 0 22px}
.kicker,small,.num{font:500 13px/1.5 ui-monospace,monospace;letter-spacing:.05em}
.kicker{color:var(--green);font-weight:bold;padding-bottom:10px}
h1{font:600 clamp(27px,3.3vw,46px)/1.3 "Songti SC","STSong",serif;letter-spacing:.01em}
h2{font-size:22px;overflow-wrap:anywhere}
.summary{display:flex;align-items:baseline;column-gap:20px;flex-wrap:wrap;margin-left:auto}
.summary b{font-size:30px;margin-right:5px;font-weight:600}
.intro p,figcaption,small,.legend,.metrics{color:var(--muted)}
.intro p{margin-top:12px;font-size:14px}
nav{position:sticky;top:0;z-index:2;background:#f1f5f0;border-block:1px solid var(--line)}
.tools{justify-content:flex-start;column-gap:24px;row-gap:0;padding-block:8px;font-size:14px}
label,select,summary,button{cursor:pointer}
label{display:flex;gap:6px;align-items:center;min-height:42px}
input{margin:0;accent-color:var(--green);width:16px;height:16px}
select,button{font:inherit;color:inherit}
select{background:white;min-height:42px;max-width:100%;border:1px solid #bcc9c2;border-radius:5px;padding:6px 12px}
select{width:min(310px,100%);margin-right:auto}
.legend{font-size:13px;gap:5px 20px;margin-top:13px}
.legend span{white-space:nowrap}
.legend i{display:inline-block;width:16px;margin-right:5px;vertical-align:middle;border-top:3px solid}
article{scroll-margin-top:85px;padding:31px 0 36px;border-bottom:1px solid var(--line);break-inside:avoid}
article header{margin-bottom:16px}
.num{color:var(--green);font-size:18px;padding-right:14px;border-right:1px solid var(--line)}
strong{margin-left:auto;font-size:14px;padding:3px 10px;border-radius:5px}
.good{background:#d8eee3;color:#005a47}.review{background:#f8ebd8;color:#834314}
.grid{display:grid;gap:14px;grid-auto-flow:column;grid-auto-columns:minmax(0,1fr)}
figure{min-width:0}
figure button{background:white;border:1px solid var(--line);padding:0;width:100%;aspect-ratio:4/3;overflow:hidden;display:grid;place-items:center;cursor:zoom-in}
figure button:hover{border-color:var(--green)}
figure:only-child{max-width:590px}
img,svg{display:block;object-fit:contain;width:100%;height:100%;min-width:0;min-height:0}
svg path,svg circle,svg polygon,svg line{vector-effect:non-scaling-stroke}
svg text{font-family:system-ui,sans-serif}
figcaption{font-size:13px;margin-top:8px;overflow-wrap:anywhere}
figcaption b{color:var(--ink);letter-spacing:.03em;font-size:15px;margin-right:12px}
details{margin-top:5px}details ul,.notes{padding-left:20px}
.metrics{gap:6px 24px;margin-top:18px;padding:11px 16px;background:#edf1ee;font-size:14px}
.metrics b{color:var(--ink);margin-left:5px}
.notes{font-size:14px;margin-top:10px;overflow-wrap:anywhere}
.notes li::marker{color:#a95d12}
dialog{width:min(1400px,94vw);border:0;padding:12px;color:inherit;background:white}
dialog::backdrop{background:#10201fe0}
dialog>header{justify-content:space-between;margin-bottom:10px}
dialog button{border:1px solid var(--line);background:var(--paper);padding:8px 18px;border-radius:6px}
dialog section{height:74vh}
body:has(dialog[open]){overflow:hidden}
body:has(#survey:not(:checked)) .survey,body:has(#outline:not(:checked)) .outline,body:has(#cuts:not(:checked)) .cuts,
body:has(#view:not(:checked)) .view,body:has(#points:not(:checked)) .points{display:none}
@media(max-width:1040px){
.grid{grid-auto-flow:row;grid-template-columns:repeat(2,minmax(0,1fr))}
figure:only-child{grid-column:1/-1}
.tools{column-gap:14px}select{max-width:34%}
.summary{margin-left:0}article{scroll-margin-top:125px}
}
@media(max-width:700px){
.wrap{width:92%}.intro{padding-top:21px}.intro header{gap:5px}
.summary{gap:10px;font-size:13px}.summary b{font-size:23px}
select{width:100%;max-width:none}nav label{font-size:13px;gap:3px}.tools{justify-content:space-between;padding-bottom:0;gap:0 8px;font-size:13px}
label{gap:4px}.legend{font-size:12px;gap:4px 12px}
.grid{grid-template-columns:1fr;gap:22px}article{padding:23px 0 28px;scroll-margin-top:140px}
article header{gap:8px}article small{display:none}h2{font-size:19px;flex:1}
.metrics{padding:12px;gap:6px 12px;font-size:13px}
}
@media print{
@page{size:A4 landscape;margin:10mm}
body{background:white;font-size:11pt;color:black}
nav,dialog,details,a{display:none!important}
.wrap{width:100%}.intro{padding:0 0 10px}h1{font-size:24px}.summary b{font-size:18px}
article{padding:15px 0;border:0}article:not(:first-of-type){padding-top:12mm} .grid{margin:8px 0}article+article{break-before:page}
.grid{grid-auto-flow:column;grid-auto-columns:minmax(0,1fr);grid-template-columns:none}
figcaption,.metrics,.notes,.intro p,.legend{font-size:10pt}.tools,nav{display:none!important} .grid{grid-template-columns:none!important;grid-auto-flow:column!important}.intro header{margin:0}
}
"""

_SCRIPT = """
const dialog = document.querySelector('dialog');
document.querySelector('select').onchange = e => {
  if (e.target.value) location.hash = e.target.value;
};
document.querySelector('main').onclick = e => {
  const button = e.target.closest('figure button');
  if (!button) return;
  const title = button.closest('article').querySelector('h2').textContent;
  dialog.querySelector('b').textContent = title + ' · ' + button.nextElementSibling.firstElementChild.textContent;
  dialog.querySelector('section').replaceChildren(button.firstElementChild.cloneNode(true));
  dialog.showModal();
};
dialog.querySelector('button').onclick = () => dialog.close();
"""


def gallery(report):
    """Return a standalone index whose only media are the matching local files."""
    rows = report["rows"]
    rooms = "".join(_room(row, n) for n, row in enumerate(rows, 1))
    passed = sum(row["mode"] in ("single", "joint") and row["ok"] for row in rows)
    shots = sum(len(row["frames"]) for row in rows)
    menu = "".join(f'<option value="r{n}">{n:02} · {escape(row["label"])}　{row["id"]}</option>'
                   for n, row in enumerate(rows, 1))
    layers = "".join(f'<label><input type="checkbox" id="{key}" checked>{text}</label>'
                     for key, text in (("outline", "轮廓"), ("survey","复测"), ("cuts", "门窗"), ("view", "机位"), ("points", "目标")))
    script_hash = base64.b64encode(hashlib.sha256(_SCRIPT.encode()).digest()).decode()
    return f"""<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src 'self' file:; style-src 'unsafe-inline'; script-src 'sha256-{script_hash}'; base-uri 'none'; form-action 'none'">
<title>户型与白模对照 · 甲第 Agent</title><style>{_STYLE}</style></head>
<body><div class="wrap intro">
<div class="kicker">甲第 Agent　 /　 空间诊断　 ·　 {escape(report["version"])}</div>
<header><h1>户型与白模对照</h1><div class="summary">
<span><b>{len(rows)}</b>间房</span><span><b>{shots}</b>组透视</span><span>基准通过 <b>{passed}</b> 间</span></div></header>
<p>两份读图独立核对平面，按目标可见像素核对镜头。整间按轮廓、门窗、目标与既定镜头计分。开放边界另列，俯拍试算不计入基准。墙高 2.9 米、视点高 1.5 米为演示假设，诊断不作工程验收依据。</p></div>
<nav><div class="wrap tools"><select aria-label="定位房间"><option value="">定位房间</option>{menu}</select>{layers}</div></nav>
<main class="wrap"><div class="legend">
<span><i style="color:#087665"></i>建模轮廓</span><span><i style="color:#bd4e36;border-top-style:dashed"></i>独立复测</span><span><i style="color:#6841ad"></i>门</span>
<span><i style="color:#006ecd"></i>窗</span><span><i style="color:#aa5705"></i>机位与视角</span>
<span>● 规划目标　○ 独立读数　红色待核</span><span>点图放大</span></div>{rooms}</main>
<dialog aria-label="放大查看"><header><b></b><button type="button">关闭</button></header><section></section></dialog>
<script>{_SCRIPT}</script></body></html>"""
