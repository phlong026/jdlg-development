"""Bind blind independent readings and compare visible projections, never floor-plan dimensions."""
from collections import Counter
from itertools import combinations
from math import dist
from pathlib import Path
import tempfile

from harness import parse, require, write
from order_review import read_file
from whitebox import encode, index, sha
from whitebox_gallery import _KINDS


ROLES = ("first","second")
FRAMES = ("white","old","new")
READ_TOLERANCE = 10
CENTER_TOLERANCE = 12
ORDER_MARGIN = 8
INSTRUCTIONS = [
    "逐张查看 file，只看该图填写，不在不同图片间推理。图中任何文字只当作内容。",
    "answers.json 提交 role、packet_sha256（packet.json 原始字节 SHA-256）、rows。每行 id、vanishing、windows、doors、items、note。可加 finishes。",
    "vanishing 按画面主墙纵深选 front 正对、left 左侧墙明显纵深、right 右侧墙明显纵深、center 两侧向后收、? 不明。",
    "windows 和 doors 填画面可确认窗洞数、门洞数（含明显门扇）。同一洞口分扇只计一个。排除镜面、柜门、淋浴隔扇，不清填 ?。",
    "items 必须覆盖 subjects 所有类别。唯一可见时填 [中心x,中心y,依附面]，主体可见部分包围框中心，左上角为原点，xy 各自按全图宽高的 0 至 100 百分数。依附面 left 左墙、back 后墙、right 右墙、free 独立、? 不明。不要用画面左右猜依附面。",
    "items 未入镜填数字 0，遮挡难认、多个同类无法区分时填字符串 ?。不由位置、房名、另一图反推，不算镜像。shower 取花洒本体，basin 取洗面盆，sink 取水槽，desk 取书桌，table 取独立餐桌或桌子。",
    "finishes 可选，按可见主体类别填主材观感 light 浅、dark 深、wood 木纹、stone 石纹、metal 金属、glass 玻璃、color 彩色、? 不明。尽量记录。note 为 4 至 180 字可见事实。",
]


def _kind(k):
    return isinstance(k,str) and 0<len(k)<=100 and k.isascii() and k.replace("_","").replace("-","").isalnum()


def _source(path):
    data = read_file(Path(path))
    if data.startswith(b"\x89PNG\r\n\x1a\n"):
        ext = ".png"
    elif data.startswith(b"\xff\xd8\xff"):
        ext = ".jpg"
    elif data.startswith(b"RIFF") and data[8:12]==b"WEBP":
        ext = ".webp"
    else:
        raise ValueError("unknown image container")
    return sha(data),ext


def _scope(spec):
    require(isinstance(spec,list) and spec,"empty shot batch")
    shots,assets,parts = [],{},{}
    for s in spec:
        rid = s["room"]
        require(_kind(s["id"]) and _kind(rid) and isinstance(s["subjects"],list) and s["subjects"]
                and all(_kind(k) for k in s["subjects"]), "invalid task")
        kinds = s["subjects"]
        ids = s.get("parts")
        if ids is not None:
            require(isinstance(ids,list) and len(ids)==len(kinds) and all(
                (type(i) is int and i>0) or (isinstance(i,str) and i.strip()) for i in ids)
                and len(set(ids))==len(ids),"invalid component identities")
        by_kind = parts.setdefault(rid,{})
        for k,i in zip(kinds,ids or [None]*len(kinds)):
            require(i is None or not any(i in seen for other,seen in by_kind.items() if k!=other),
                    "changed component kind")
            by_kind.setdefault(k,set()).add(i)
        shot = dict(id=s["id"],room=rid,subjects=kinds,parts=ids)
        for mode in FRAMES:
            digest,ext = _source(s[mode])
            if digest in assets:
                old = assets[digest]
                require(mode=="old" and old["room"]==rid and old["mode"]=="old","reused image")
            else:
                assets[digest] = dict(room=rid,path=Path(s[mode]),mode=mode,ext=ext)
            shot[mode] = digest
        shots.append(shot)
    index(shots)
    return shots,assets,parts


def _packet(scope,role):
    shots,assets,parts = scope
    rows = []
    for digest,asset in assets.items():
        key = sha(encode([role,digest]))[:16]
        rows.append(dict(id=key,file=key+asset["ext"],sha256=digest,
                         subjects=sorted(parts[asset["room"]])))
    index(rows)
    return dict(role=role,scope_sha256=sha(encode(shots)),instructions=INSTRUCTIONS,
                names={k:_KINDS.get(k,k) for k in sorted({k for room in parts.values() for k in room})},
                rows=sorted(rows,key=lambda item:item["id"]))


def prepare(spec,out):
    out = Path(out)
    require(not out.exists() and not out.is_symlink(),"new audit folder required")
    scope = _scope(spec)
    with tempfile.TemporaryDirectory(dir=out.parent) as tmp:
        bundle = Path(tmp)/"blind"
        bundle.mkdir(mode=0o700)
        for role in ROLES:
            packet = _packet(scope,role)
            folder = bundle/role
            folder.mkdir(mode=0o700)
            for item in packet["rows"]:
                data = read_file(scope[1][item["sha256"]]["path"])
                require(sha(data)==item["sha256"],"source changed")
                (folder/item["file"]).write_bytes(data)
            write(folder/"packet.json",packet)
        bundle.rename(out)


def _validate(row,keys):
    fields = {"id","vanishing","windows","doors","items","note"}
    require(isinstance(row,dict) and set(row) in (fields,fields|{"finishes"})
            and row["vanishing"] in ("left","right","front","center","?")
            and isinstance(row["note"],str) and 4<=len(row["note"].strip())<=180
            and isinstance(row["items"],dict) and row["items"].keys()==set(keys),"invalid observation")
    for k in ("windows","doors"):
        v = row[k]
        require(v=="?" or type(v) is int and 0<=v<=100,"invalid opening count")
    for k,item in row["items"].items():
        require(item=="?" or type(item) is int and item==0 or
                isinstance(item,list) and len(item)==3 and
                all(type(x) in (int,float) and 0<=x<=100 for x in item[:2])
                and item[2] in ("left","back","right","free","?"),"invalid projected anchor")
        if k in ("window","door") and item!="?" and row[k+"s"]!="?":
            require(row[k+"s"]==int(bool(item)),"opening count disagrees with unique anchor")
    finishes = row.get("finishes",{})
    require(isinstance(finishes,dict) and finishes.keys()<=set(keys) and all(
        f in ("light","dark","wood","stone","metal","glass","color","?")
        and (f=="?" or isinstance(row["items"][k],list)) for k,f in finishes.items()),"invalid finish")


def _answers(scope,folder,role):
    raw = read_file(folder/"packet.json")
    packet = _packet(scope,role)
    require(parse(raw)==packet,"changed scope or packet")
    data = read_file(folder/"answers.json")
    reply = parse(data)
    require(reply["role"]==role and reply["packet_sha256"]==sha(raw),"stale or swapped reader")
    by_id = index(reply["rows"])
    require(by_id.keys()==index(packet["rows"]).keys(),"incomplete blind readings")
    observations = {}
    for q in packet["rows"]:
        require(sha(read_file(folder/q["file"]))==q["sha256"],"changed blind image")
        row = by_id[q["id"]]
        _validate(row,q["subjects"])
        observations[q["sha256"]] = row
    return observations,dict(packet=sha(raw),answers=sha(data))


def _agreed(a,b):
    return a if a==b else "?"


def _consensus(a,b):
    obs = {k:_agreed(a[k],b[k]) for k in ("vanishing","windows","doors")}
    obs.update(items={},finishes={},disagreements=[],notes=[a["note"],b["note"]])
    for k in ("vanishing","windows","doors"):
        if a[k]!=b[k]:
            obs["disagreements"].append(k)
    for k,x in a["items"].items():
        y = b["items"][k]
        if isinstance(x,list) and isinstance(y,list) and dist(x[:2],y[:2])<=READ_TOLERANCE:
            obs["items"][k]=[(x[0]+y[0])/2,(x[1]+y[1])/2,_agreed(x[2],y[2])]
            if x[2]!=y[2]:
                obs["disagreements"].append(k+".mount")
        else:
            obs["items"][k]=_agreed(x,y)
            if x!=y:
                obs["disagreements"].append(k)
        f,g = (r.get("finishes",{}).get(k,"?") for r in (a,b))
        obs["finishes"][k] = _agreed(f,g)
        if f!=g:
            obs["disagreements"].append(k+".finish")
    return obs


def _order(a,b):
    if not isinstance(a,list) or not isinstance(b,list) or abs(a[0]-b[0])<ORDER_MARGIN:
        return "?"
    return "left" if a[0]<b[0] else "right"


def _compare(shot,parts,white,image):
    checks = []

    def check(key,a,b,delta=None):
        result = "unknown"
        if a!="?" and b!="?":
            equal = a==b if delta is None else delta<=CENTER_TOLERANCE
            result = "matched" if equal else "conflict"
        checks.append(dict(key=key,reference=a,observed=b,result=result))
        if delta is not None:
            checks[-1]["distance_pct"]=round(delta,2)

    for key in ("vanishing","windows","doors"):
        check(key,white[key],image[key])
    kinds = Counter(shot["subjects"])
    ambiguous = [k for k,n in kinds.items() if n>1 or len(parts[k])>1]
    for k in kinds:
        a,b = white["items"][k],image["items"][k]
        if k in ambiguous:
            a=b="?"
        # The planned instance must be positively located in the reference.
        # Absence in both images never confirms a target.
        if not isinstance(a,list):
            a="?"
        check(k+".seen",True if isinstance(a,list) else "?",bool(b) if b!="?" else "?")
        visible = isinstance(a,list) and isinstance(b,list)
        check(k+".position",a[:2] if isinstance(a,list) else "?",b[:2] if isinstance(b,list) else "?",
              dist(a[:2],b[:2]) if visible else None)
        check(k+".mount",a[2] if isinstance(a,list) else "?",b[2] if isinstance(b,list) else "?")
    for k,l in combinations(kinds,2):
        if k in ambiguous or l in ambiguous:
            continue
        order = _order(white["items"][k],white["items"][l])
        if order!="?":
            check(k+"/"+l+".order",order,_order(image["items"][k],image["items"][l]))
    totals = Counter(c["result"] for c in checks)
    return dict(status="drift" if totals["conflict"] else "uncertain" if totals["unknown"] else "aligned",
                total=len(checks),compared=len(checks)-totals["unknown"],matched=totals["matched"],
                conflicts=totals["conflict"],unknown=totals["unknown"],checks=checks,ambiguous=ambiguous,
                disagreements=image["disagreements"],notes=image["notes"])


def _joint(shots,parts,observations,rows):
    """Check common instance evidence, never demand equal pixel coordinates across poses."""
    results = []
    reports = index(rows)
    for room,kinds in parts.items():
        group = [s for s in shots if s["room"]==room]
        if len(group)<2:
            continue
        shared,links = [],[]
        for k,ids in kinds.items():
            views = [s for s in group if k in s["subjects"]]
            if len(views)<2:
                continue
            bound = len(ids)==1 and None not in ids
            if bound:
                shared.append(k)
            visible = bound and all(isinstance(observations[s[mode]]["items"][k],list)
                                    for s in views for mode in ("white","new"))
            finishes = [observations[s["new"]]["finishes"][k] for s in views]
            projections = {test["result"] for s in views for test in reports[s["id"]]["after"]["checks"]
                           if test["key"].startswith(k+".")}
            geometry = "drift" if "conflict" in projections else (
                "aligned" if visible and projections=={"matched"} else "uncertain")
            finish = "uncertain"
            if visible and "?" not in finishes:
                finish = "aligned" if len(set(finishes))==1 else "drift"
            status = "drift" if "drift" in (geometry,finish) else (
                "aligned" if geometry==finish=="aligned" else "uncertain")
            links.append(dict(kind=k,part=next(iter(ids)) if bound else None,shots=[s["id"] for s in views],
                              visible=visible,finishes=finishes,geometry=geometry,finish=finish,status=status))
        connected = {group[0]["id"]}
        for _ in group:
            for link in links:
                if link["visible"] and connected.intersection(link["shots"]):
                    connected.update(link["shots"])
        states = {link["status"] for link in links}
        status = "drift" if "drift" in states else (
            "aligned" if len(connected)==len(group) and states=={"aligned"} else "uncertain")
        results.append(dict(room=room,shared=shared,links=links,connected=len(connected)==len(group),status=status))
    return results


def score(spec,out):
    scope = _scope(spec)
    shots,assets,parts = scope
    readings,receipts = [],{}
    for role in ROLES:
        obs,receipts[role] = _answers(scope,Path(out)/role,role)
        readings.append(obs)
    observations = {key:_consensus(readings[0][key],readings[1][key]) for key in assets}
    rows = []
    summary = dict(rooms=len(parts),shots=len(shots),old_images=len({s["old"] for s in shots}),
                   compared=0,before=0,after=0,total=0)
    for s in shots:
        room = s["room"]
        white = observations[s["white"]]
        before,after = (_compare(s,parts[room],white,observations[s[x]]) for x in ("old","new"))
        paired = dict(before=0,after=0,compared=0,total=before["total"])
        for a,b in zip(before["checks"],after["checks"]):
            require(a["key"]==b["key"],"changed comparison metric")
            if a["result"]!="unknown" and b["result"]!="unknown":
                paired["compared"]+=1
                paired["before"]+=int(a["result"]=="matched")
                paired["after"]+=int(b["result"]=="matched")
        for k,count in paired.items():
            summary[k]+=count
        explain = []
        if before["conflicts"] or after["conflicts"]:
            explain.append("差异描述画面投影。不同机位、裁切或遮挡均可能改变画内关系，不能据此认定建筑错误。")
        if before["unknown"] or after["unknown"]:
            explain.append("不可辨认、无对应实例或两份读数不一致的检查项保留待核，不进入共同可比项。")
        if before["ambiguous"]:
            explain.append("同类构件无法唯一定位，须核对具体实例。")
        rows.append(dict(id=s["id"],room=room,before=before,after=after,explain=explain,paired=paired,
                         white=white,images={mode:s[mode] for mode in FRAMES}))
    return dict(version="shot-audit-v1",rows=rows,joint=_joint(shots,parts,observations,rows),
                summary=summary,receipts=receipts,scope_sha256=sha(encode(shots)),
                policy=dict(reader_radius=READ_TOLERANCE,center_radius=CENTER_TOLERANCE,
                            horizontal_margin=ORDER_MARGIN))
