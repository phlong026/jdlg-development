"""First survey review, without a joint-camera archive or rendered images."""
from harness import require, write
import survey_workflow as flow
import scene_recheck as check
import survey_evidence as evidence
import survey_model as model
import whitebox as wb


def _camera(camera,scale):
    x,y = [p*scale for p in camera["origin"]]
    dx,dy = dict(a=(0,-1),b=(1,0),c=(0,1),d=(-1,0))[camera["facing"]]
    z = wb.POLICY["eye_height_m"]
    return dict(Eye=[x,y,z],Look=[x+dx,y+dy,z],FOV=camera["fov"],OrthoWidth=0)


def _measured_boundaries(row,edges,scale):
    # Only resolve unknowns that both readers placed at the modelled edges.
    # A difference in open passages remains a separate, live disagreement.
    if not edges or any(e["reason"]!="measured_detail" for e in edges):
        return False
    modelled = [["unknown",*e["a"],*e["b"]] for e in edges]
    left, right = row["cuts"],row["survey_openings"]
    return all(n==a==b for n,a,b in (
        wb.match_cuts(left,right,scale,("open","unknown")),
        wb.match_cuts(left,modelled,scale,("unknown",)),
        wb.match_cuts(right,modelled,scale,("unknown",))))


def evaluate(row,plan,built,original,scene_sha,tool):
    """Recheck the actual Go plan camera against all newly assembled components."""
    rid = row["id"]
    floor,ledger,mesh = built
    ctrl = plan["room"]["control"]
    row["mode"] = ctrl["mode"]
    row["frames"] = []
    parts = {p["index"]:p for p in floor["components"] if p["index"]>0}
    unresolved = [p["id"] for p in original["components"] if p["kind"]=="unknown" and rid in p["rooms"]]
    edges = check.boundaries(dict(row,unresolved_edges=unresolved,context_evidence={}),original)
    edges = flow.apply_edges(edges,ledger["supplements"]["applied"])
    blockers = set(row["issues"])
    if "unconfirmed_boundary" in blockers and _measured_boundaries(row,edges,floor["scale"]):
        blockers.remove("unconfirmed_boundary")
    if any(not item["resolved"] for item in edges):
        blockers.add("unresolved_edges")
    if ctrl["mode"] not in ("single","joint"):
        blockers.add("detail_only")
    # Go retains the original single-shot warning after it constructs a
    # joint plan. Each replacement view and the shared landmarks still pass
    # through the same coverage and visibility checks below.
    joint = (ctrl["mode"]=="joint" and 2<=len(ctrl["views"])<=3 and
             ctrl.get("unresolved")==["separate_views_required"])
    if plan.get("question") or (not joint and (ctrl.get("unresolved") or plan["room"]["status"]!="ready")):
        blockers.add("plan_conflict")
    if floor.get("warnings"):
        blockers.add("assembly_warning")
    for p in row["points"]:
        part = parts.get(p["part"])
        bound = bool(p["ok"] and part and p.get("component")==part["id"] and
                     rid in part["rooms"] and p["kind"]==part["kind"] and
                     part["id"] not in ledger.get("suppressed",[]))
        p.update(instance_ok=bound,semantic_ok=bound)
        if not bound:
            blockers.add("unbound_subject")
    views,expected,selected = [],set(),[]
    for j,view in enumerate(ctrl["views"],1):
        c = view["camera"]
        cam = _camera(c,floor["scale"])
        row["frames"].append(dict(origin=c["origin"],facing=c["facing"],fov=c["fov"]))
        if (not row["points"] or len(c["targets"])!=len(row["points"]) or any(
                t["point"]!=p["point"] or t["kind"]!=p["kind"] or not p["semantic_ok"]
                for p,t in zip(row["points"],c["targets"]))):
            blockers.add("unbound_subject")
            continue
        indices = [p["part"] for p,t in zip(row["points"],c["targets"]) if t["visibility"]=="visible"]
        expected.update(p["part"] for p,t in zip(row["points"],c["targets"]) if t["required"])
        if not indices or len(set(indices))!=len(indices):
            blockers.add("unbound_subject")
            continue
        measured = flow.probe(floor,ledger,mesh,tool,rid,f"{rid}-V{j}",dict(camera=cam),
                              True,True,indices,cam,edges)
        views.append(measured)
        if measured["pass"] and not measured["review"]:
            selected.append(measured)
    union = {i for v in selected for i in v["targets"]}
    if (not expected or len(selected)!=len(ctrl["views"]) or len(selected)>3 or
            not expected<=union or not check.covers(selected,union)):
        blockers.add("camera_coverage")
    questions = check._questions(row,edges,[],blockers,parts)
    if blockers.intersection({"opening_mismatch","unconfirmed_boundary","anchor_mismatch","assembly_warning"}):
        questions.append("请核对门窗的数量、两端位置和设备测点，说明相邻空间的分隔与通行方式。")
    if "outline_mismatch" in blockers:
        questions.append("请按比例尺复测房间边界和每个转角。")
    if "camera_coverage" in blockers:
        questions.append("请核对可到达的机位、必看构件及遮挡范围。")
    return dict(id=rid,label=row["label"],floor=floor["id"],page_sha256=ledger["page_sha256"],
                scene_sha256=scene_sha,edges=edges,views=views,selected=selected,searches=[],
                status="blocked" if blockers else "measured",blockers=sorted(blockers),
                rechecked_clear=not blockers,questions=questions,evidence=dict(continuous_dividers=[]))


def review(staging, data, documents, raw, delivery, readings, plans, report, sheets, built, review_tool,
           geometry_tool, worker_pages, extra, extra_sha):
    originals = {fid:f for fid,(f,_,_) in built.items()}
    entries = {p["room"]["id"]:p for p in plans}
    report["baseline"] = readings
    paths = {key:path for key,(path,_) in documents.items()}

    def measure(floors,changes):
        inventory = dict(version="survey-initial-v1",review_sha256=data["baseline_sha256"],
                         documents=data["documents"],geometry_tool_sha256=wb.sha(flow.read_file(geometry_tool)),
                         changes=changes,floors=[dict(floor=f,ledger=l) for f,l,_ in floors.values()])
        scene_sha = wb.sha(wb.encode(inventory))
        rooms = [evaluate(row,entries[row["id"]],floors[fid],originals[fid],scene_sha,geometry_tool)
                 for row in report["rows"] for fid in [entries[row["id"]]["room"]["plan_id"]]]
        audit = dict(version="initial-recheck-v1",review_sha256=data["baseline_sha256"],
                     scene_sha256=scene_sha,rooms=rooms,diagnostic_only=True,summary=dict(
                         rooms=len(rooms),views=sum(len(r["views"]) for r in rooms),
                         rechecked_clear=sum(r["rechecked_clear"] for r in rooms),
                         still_blocked=sum(not r["rechecked_clear"] for r in rooms)))
        return inventory,audit

    inventory,audit = measure(built,[])
    report["floors"] = list(originals.values())
    details = evidence.analyze(paths,report,audit,extra,extra_sha)
    require(details["documents"]==data["documents"],"changed source PDF")
    if details["changes"]:
        revised = model.build(report,geometry_tool,sheets,delivery,changes=details["changes"])
        inventory,audit = measure(revised,details["changes"])
        details["unapplied"] = flow.retain_requests(details["requests"],inventory,audit)
    # Direct assembly is conservative. Never allow first-pass readings to
    # settle subjects whose positions, wall identities or visibility disagree.
    bindings = data["bindings"]
    current = flow.current_delivery(delivery,plans,bindings,worker_pages,review_tool)
    result = flow.compile_result(raw,plans,audit,report,current,bindings,data["documents"],
                                 inventory,review_tool,worker_pages)
    flow.save_result(staging,result,inventory,bindings,details,audit)
    data["summary"].update(audit["summary"],requests=len(details["requests"]),
                           proposed_views=sum(len(p["targets"]) for p in result["plans"]))
