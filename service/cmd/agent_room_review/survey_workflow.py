"""Build a private, unapproved measurement packet from checked plan readings.

No old 3D mesh, scene channel, render, approval or prior visual verdict is read.
The operator supplies document and reading digests from an independent record.
"""
import argparse
from copy import deepcopy
import json
from pathlib import Path
from tempfile import TemporaryDirectory

from harness import parse, require, write
from order_review import read_file
import context_readings
import room_workflow as workflow
import scene_layout
import scene_recheck as check
import scene_recovery as recovery
import scene_reframe as reframe
import survey_evidence as evidence
import survey_model as model
import survey_source as source
import whitebox as wb


def clean_delivery(delivery):
    require(set(delivery)=={"user_id","conversation_id","design_version","sources","payload"},
            "expected plan observations without previous grants, scene or evidence")
    return delivery


def read_survey(path,expected):
    data = read_file(path)
    require(wb.sha(data)==expected, "unregistered plan measurements")
    report = parse(data)
    require(report["version"]=="joint-v1" and report["policy"]==wb.POLICY, "wrong measurement policy")
    roles = [report["context"][r] for r in context_readings.ROLES]
    require(all(len({r[k] for r in roles})==len(roles) for k in ("answers","packet")),
            "missing independent readings")
    return report


def apply_edges(edges, applied):
    updated = deepcopy(edges)
    for item in updated:
        if item["id"] in applied:
            item.update(resolved=True,question="",reason="measured_detail")
    return updated


def supported(floor,ledger,room,eye):
    scale = floor["scale"]
    if room in ("retained","landing"):
        regions = [[v*scale for v in q[0]+q[2]] for q in floor.get(room) or [] if len(q)==4]
    else:
        regions = reframe._standing_area(floor,room)
    poses = {p["index"]:p for p in ledger["poses"] if p["status"]=="apply"}
    bodies = [scene_layout._footprint(p,scale,poses.get(p["index"])) for p in floor["components"]
              if p["kind"] not in ("virtual","open_boundary","cabinet_edge")]
    if not reframe._clear(eye,eye,regions,bodies):
        return False
    if room in ("retained","landing"):
        # No attributed portal for a new common-area path after a structural change.
        return not ledger["supplements"]["applied"]
    return any(reframe._clear(station,eye,regions,bodies)
               for station in recovery.stations(floor,ledger,room,wide=True))


def probe(floor,ledger,mesh,tool,rid,key,shot,planned,valid,targets,requested,edges):
    cam = shot["camera"]
    origin = shot.get("source",rid)
    result = dict(id=key,kind="measured",camera=cam,source=origin,portal=shot.get("portal"),
                  room=rid,targets=targets,standing=False,planned=planned)
    if not targets or len(targets)>recovery.MAX_SUBJECTS:
        flag = "search_limit" if targets else "unbound_subject"
        return dict(result,review=[flag],insufficient=targets,landmarks=[],subjects=[],**{"pass":False})
    stats = model.measure(floor,ledger,mesh,rid,targets,cam,tool)
    standing = supported(floor,ledger,origin,cam["Eye"])
    if "quality" in shot:
        standing = standing and shot["quality"]["standing"]
    require(stats["targets"]==targets and stats["camera"]==cam, "changed view or subjects")
    flags = list(stats["review"])
    if not stats["pass"] and not flags:
        flags.append("subject_visibility")
    if not standing:
        flags.append("standing")
    if not recovery.allowed(cam,requested):
        flags.append("lens")
    if not planned or not valid:
        flags.append("upstream_view")
    if any(not e["resolved"] for e in edges):
        flags.append("unresolved_edges")
    result.update(stats,standing=standing,review=flags)
    return result


def reassess(row, original, built, scene_sha, tool):
    floor,ledger,mesh = built
    edges = apply_edges(check.boundaries(row,original),ledger["supplements"]["applied"])
    def read_view(key,shot,planned,valid,targets,requested):
        record = probe(floor,ledger,mesh,tool,row["id"],key,shot,planned,valid,targets,requested,edges)
        alternative = None
        # Try a local shift for an occluded subject. Only full-resolution
        # measurements can be selected. Use the common room search otherwise.
        if reframe.needs_reframe(record,False) and record["standing"]:
            cameras = [c for c in reframe.candidates(record,floor,ledger) if recovery.allowed(c,requested)]
            if cameras:
                req,_ = recovery._request(floor,ledger,mesh)
                trial = dict(measured=[],shortlist=0,selected=None,targets=targets)
                recovery._measure(req,ledger,floor,row["id"],targets,requested,tool,cameras,trial)
                for view in check._options(trial):
                    alternative = dict(view,id=key+"-alternative",source=row["id"],portal=None,
                                       kind="reframed",standing=True)
                    break
        return record,alternative
    return check.assess_room(row,floor,ledger,mesh,scene_sha,tool,edges,read_view)


def project_scene(scene, bindings, payload):
    new = deepcopy(scene)
    new["payload_sha256"] = workflow.payload_sha(payload)
    for row in new["rooms"]:
        page = bindings[row["plan_id"]]
        require(row["page_sha256"]==page["survey"]["sha256"],"wrong source page for camera")
        row["page_sha256"] = page["worker"]["sha256"]
        for pose in row.get("poses",[]):
            pose["origin"] = source.project(pose["origin"],page)
    return new


def assemble(report, report_sha, delivery, pages, documents, tool, common_dir, changes=None):
    tool_sha = wb.sha(read_file(tool))
    built = model.build(report,tool,pages,delivery,changes=changes,common_dir=common_dir)
    rows = wb.index(report["rows"])
    inventory = dict(version="survey-model-v1",review_sha256=report_sha,geometry_tool_sha256=tool_sha,
                     documents=documents,changes=changes or [],floors=[dict(floor=f,ledger=l)
                     for f,l,_ in built.values()],schematic_height_m=wb.POLICY["wall_height_m"])
    scene_sha = wb.sha(wb.encode(inventory))
    checked = []
    for original in report["floors"]:
        for rid in original["rooms"]:
            checked.append(reassess(rows[rid],original,built[original["id"]],scene_sha,tool))
    require(rows.keys()==wb.index(checked).keys() and wb.sha(read_file(tool))==tool_sha,
            "incomplete survey or changed geometry tool")
    views = [v for r in checked for v in r["views"]]
    summary = dict(rooms=len(checked),views=len(views),targets=sum(len(v["targets"]) for v in views),
                   insufficient=sum(len(v["insufficient"]) for v in views),
                   original_clear=sum(r["original_clear"] for r in checked),
                   rechecked_clear=sum(r["rechecked_clear"] for r in checked),
                   still_blocked=sum(not r["rechecked_clear"] for r in checked),
                   unresolved_edges=sum(not e["resolved"] for r in checked for e in r["edges"]),
                   verified_alternatives=sum(len(r["alternatives"]) for r in checked))
    audit = dict(version="survey-recheck-v1",scene_sha256=scene_sha,review_sha256=report_sha,
                 geometry_tool_sha256=tool_sha,summary=summary,rooms=checked,
                 diagnostic_only=True,imagegen_calls=0,renders=0,acceptance_receipts=0)
    return inventory,audit


def retain_requests(tasks,inventory,audit):
    """A better view cannot settle another unmodelled section in the same room."""
    applied = {k for f in inventory["floors"] for k in f["ledger"]["supplements"]["applied"]}
    rooms = wb.index(audit["rooms"])
    pending = []
    for task in tasks:
        if not set(task["components"]) <= applied:
            pending.append(task["id"])
            for rid in task["rooms"]:
                row = rooms[rid]
                row.update(status="blocked",rechecked_clear=False)
                if "pending_detail" not in row["blockers"]:
                    row["blockers"].append("pending_detail")
                if task["question"] not in row["questions"]:
                    row["questions"].append(task["question"])
    clear = sum(r["rechecked_clear"] for r in rooms.values())
    audit["summary"].update(still_blocked=len(rooms)-clear,rechecked_clear=clear)
    return pending


def measurements(payload):
    pages = {}
    for row in payload:
        item = row["structure"]
        ref = dict(sha256=row["page_sha256"],size=[item["width"],item["height"]])
        require(pages.setdefault(row["plan_id"],ref)==ref, "different measurement frame on a sheet")
    return pages


def verify_targets(plans, new_plans, bindings):
    """Pose indices have to keep referring to the identical measured targets."""
    originals = wb.index([p["room"] for p in plans])
    current = wb.index([p["room"] for p in new_plans])
    require(originals.keys()==current.keys(),"changed list of rooms")
    for rid,room in originals.items():
        new = current[rid]
        page = bindings[room["plan_id"]]
        require(all(room[k]==new[k] for k in ("plan_id","label_sha256","box")) and
                page["worker"]["sha256"]==new["page_sha256"],"changed room")
        a,b = room["control"],new["control"]
        require(a["mode"]==b["mode"] and len(a["views"])==len(b["views"]),"different base control")
        for before,after in zip(a["views"],b["views"]):
            def anchor(target):
                return target["kind"],target["wall"],target["required"]
            left,right = before["camera"]["targets"],after["camera"]["targets"]
            require([anchor(t) for t in left]==[anchor(t) for t in right] and
                    all(source.project(t["point"],page)==q["point"] for t,q in zip(left,right)),
                    "target identity changed in projection: "+rid)


def current_delivery(delivery,plans,bindings,worker_pages,review_tool):
    now = dict(delivery,payload=[source.project_room(r,bindings[r["plan_id"]]) for r in delivery["payload"]])
    current = workflow.review(review_tool,"--delivery",now)
    workflow.verify_worker_pages(worker_pages,current)
    verify_targets(plans,current,bindings)
    return now


def attach_changes(scene,inventory,bindings):
    # Only verified, actually modelled solids cross into the dispatch brief.
    # No filenames, notes, user prompts or claims of transparency are carried.
    applied = {k for f in inventory["floors"] for k in f["ledger"]["supplements"]["applied"]}
    rooms = wb.index(scene["rooms"])
    for change in inventory["changes"]:
        if change["id"] not in applied:
            continue
        section, = change["segments"]
        wall = change["structure"]
        sheet = bindings[change["floor"]]
        require((change["kind"],wall["kind"]) in (("envelope","wall"),("partition","partition"))
                and wall["material"]=="opaque" and all(o["kind"]=="gap" for o in wall["openings"]),
                "unsupported dispatch detail")
        a,b = section["a"].copy(),section["b"].copy()
        if a[0]!=b[0] and a[1]!=b[1]:
            # _segment records an axis only for a confirmed footprint.
            # Never turn a diagonal centreline into an orthogonal wall.
            axis = section.get("axis")
            require(wall["kind"]=="partition" and axis in (0,1) and
                    abs(a[axis]-b[axis])>abs(a[1-axis]-b[1-axis]),"ambiguous partition axis")
            n = 1-axis
            a[n] = b[n] = round((a[n]+b[n])/2)
        for rid in change["rooms"]:
            row = rooms[rid]
            require(row["plan_id"]==change["floor"],"wrong floor for section")
            row.setdefault("details",[]).append(dict(
                kind=wall["kind"],a=source.project(a,sheet),b=source.project(b,sheet),
                height_mm=wall["height_mm"],thickness_mm=wall["thickness_mm"],
                length_mm=section["length_mm"],gaps=[{k:o[k] for k in ("start_mm","width_mm","head_mm")}
                                                     for o in wall["openings"]]))


def compile_result(raw,plans,audit,report,now,bindings,hashes,inventory,review_tool,worker_pages):
    gate = workflow.combine(raw,plans,audit,report)
    scene = project_scene(gate,bindings,now["payload"])
    scene.update(version="scene-gate-v2",documents=hashes)
    attach_changes(scene,inventory,bindings)
    result = workflow.review(review_tool,"--workflow",dict(delivery=now,scene=scene))
    name,packet = result["filename"],result["packet"]
    require(name==Path(name).name and name.startswith("rooms-") and name.endswith(".json") and
            packet["scene"]==scene and packet["payload"]==now["payload"] and
            packet["owner"]==now["user_id"],"invalid workflow packet")
    workflow.verify_worker_pages(worker_pages,result["plans"])
    return result


def save_result(stage,result,inventory,bindings,details,audit):
    name,packet = result["filename"],result["packet"]
    (stage/"model.json").write_bytes(wb.encode(inventory))
    write(stage/"pages.json",bindings)
    write(stage/"evidence.json",details)
    write(stage/"preflight.json",audit)
    write(stage/"plans.json",result["plans"])
    (stage/"packets").mkdir(mode=0o700)
    encoded = workflow.encoded(packet)
    require(len(encoded) <= 1 << 20, "packet exceeds worker limit")
    (stage/"packets"/name).write_bytes(encoded)


def prepare(delivery_path, survey, survey_sha, documents, worker_pages, review_tool, geometry_tool,
            out, common_dir=None, worker_tool=None, extra=None, extra_sha=None):
    require(not out.exists() and not out.is_symlink() and out.parent.is_dir(),
            "use a new, private output directory")
    require((extra is None)==(extra_sha is None),"provide both supplement and its registered digest")
    raw = read_file(delivery_path)
    delivery = clean_delivery(parse(raw))
    report = read_survey(survey,survey_sha)
    tools = {tool:wb.sha(read_file(tool)) for tool in (review_tool,geometry_tool,worker_tool) if tool}
    plans = workflow.review(review_tool,"--delivery",delivery)
    workflow.check_scope(raw,plans,report["baseline"]["scope"])
    refs = measurements(delivery["payload"])
    pdf = {key:path for key,(path,_) in documents.items()}
    hashes = {key:digest for key,(_,digest) in documents.items()}
    with TemporaryDirectory(dir=out.parent) as directory:
        measured = Path(directory)/"measured"
        bindings = source.register(documents,refs,worker_pages,measured,worker_tool)
        pages = {key:measured/(key+".png") for key in bindings}
        now = current_delivery(delivery,plans,bindings,worker_pages,review_tool)
        args = report,survey_sha,delivery,pages,hashes,geometry_tool,common_dir
        inventory,audit = assemble(*args)
        details = evidence.analyze(pdf,report,audit,extra,extra_sha)
        require(details["documents"]==hashes,"document changed during evidence collection")
        if details["changes"]:
            # A validated section is an input, never a release. Rebuild all
            # spaces, including neighbours affected by the new obstruction.
            inventory,audit = assemble(*args,changes=details["changes"])
            details["unapplied"] = retain_requests(details["requests"],inventory,audit)
            details["after"] = evidence.analyze(pdf,report,audit)
            require(details["after"]["documents"]==hashes,"changed details during measurement")
        result = compile_result(raw,plans,audit,report,now,bindings,hashes,inventory,review_tool,worker_pages)
        require(read_file(delivery_path)==raw and wb.sha(read_file(survey))==survey_sha and
                all(wb.sha(read_file(path))==digest for path,digest in [*documents.values(),*tools.items()]) and
                (not extra or wb.sha(read_file(extra))==extra_sha),"input changed during review")
        stage = Path(directory)/"workflow"
        stage.mkdir(mode=0o700)
        save_result(stage,result,inventory,bindings,details,audit)
        stage.rename(out)
    return dict(pages=len(bindings),rooms=len(plans),geometry_clear=audit["summary"]["rechecked_clear"],
                quoted_rooms=sum(bool(p["targets"]) for p in result["plans"]),
                quoted_views=sum(len(p["targets"]) for p in result["plans"]),
                held=sum(bool(p.get("question")) for p in result["plans"]),
                imagegen_calls=0,renders=0,acceptance_receipts=0)


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    for key in ("delivery_path","survey","worker_pages","out"):
        cli.add_argument(key,type=Path)
    cli.add_argument("--document", action="append",nargs=3,required=True,metavar=("ID","SHA256","PDF"))
    cli.add_argument("--survey-sha",required=True)
    cli.add_argument("--common-dir",type=Path)
    cli.add_argument("--review-tool",type=Path,required=True)
    cli.add_argument("--geometry-tool",type=Path,required=True)
    cli.add_argument("--extra",type=Path)
    cli.add_argument("--extra-sha")
    backend = cli.add_mutually_exclusive_group(required=True)
    backend.add_argument("--worker-tool",type=Path,help="Linux agent_room_review with constrained Ghostscript")
    backend.add_argument("--poppler-replay",action="store_true",help="Verify the Poppler replay of read_document")
    args = vars(cli.parse_args())
    entries = args.pop("document")
    args.pop("poppler_replay")
    docs = {key:(Path(path),sha) for key,sha,path in entries}
    require(len(docs)==len(entries),"duplicate document")
    print(json.dumps(prepare(**args,documents=docs),ensure_ascii=False))


if __name__=="__main__":
    main()
