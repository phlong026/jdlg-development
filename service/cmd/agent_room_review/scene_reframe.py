"""Search and verify an independent camera proposal on the final furnished floor."""
import math
from pathlib import Path
import subprocess
import tempfile

from harness import parse, require
import scene_layout
import whitebox as wb


def needs_reframe(view, frozen):
    # A delivery selection is immutable. Camera repairs apply exclusively to
    # the offline archive, and only to subjects lost after a planned shot.
    return (not frozen and view["planned"] and view["source"] == view["room"] and not view.get("portal")
            and "subject_visibility" in view["review"] and
            any(not s["sufficient"] and s["unoccluded"] < .60 and s["in_frame"] >= .88
                for s in view["subjects"]))


def _standing_area(floor, room):
    if room not in floor["rooms"]:
        return []
    owner = floor["rooms"].index(room)
    regions = []
    for cell, i in zip(floor["cells"], floor["owners"]):
        if i != owner:
            continue
        q = cell["polygon"]
        if len(q) == 4 and q[0][1] == q[1][1] and q[1][0] == q[2][0] and q[2][1] == q[3][1] and q[3][0] == q[0][0]:
            regions.append([u*floor["scale"] for u in q[0]+q[2]])
    return regions


def _clear(start, end, regions, footprints):
    # Bound the entire translation, including the 24 cm support square.
    a, b = [min(x,y)-.12 for x,y in zip(start[:2], end[:2])]
    c, d = [max(x,y)+.12 for x,y in zip(start[:2], end[:2])]
    covered = sum(max(0, min(c,x1)-max(a,x0))*max(0, min(d,y1)-max(b,y0))
                  for x0,y0,x1,y1 in regions)
    if not math.isclose(covered, (c-a)*(d-b), abs_tol=1e-8):
        return False
    swept = [(a,b),(c,b),(c,d),(a,d)]
    return not any(scene_layout._intersect(swept, poly) for poly in footprints)


def candidates(view, floor, ledger):
    # Cross-room cameras require the joint planner's portal-ray checks.
    if view["source"] != view["room"] or view.get("portal"):
        return []
    camera = view["camera"]
    start, look = camera["Eye"], camera["Look"]
    regions = _standing_area(floor, view["source"])
    if not regions or camera["OrthoWidth"] or not 56 <= camera["FOV"] <= 96:
        return []
    poses = {p["index"]: p for p in ledger["poses"] if p["status"] == "apply"}
    footprints = [scene_layout._footprint(p, floor["scale"], poses.get(p["index"]))
                  for p in floor["components"] if p["kind"] not in ("virtual","open_boundary","cabinet_edge")]
    angle = math.atan2(look[1]-start[1], look[0]-start[0])
    result = []
    # One renderer batch (64 slots). Include diagonal vantage points at
    # the intermediate radius for subjects behind corners and counters.
    for step, count in ((.18, 4), (.32, 8), (.48, 4)):
        for direction in range(count):
            heading = angle + direction*math.tau/count
            dx, dy = step*math.cos(heading), step*math.sin(heading)
            if not _clear(start, (start[0]+dx, start[1]+dy), regions, footprints):
                continue
            for dz, extra in ((0,0),(-.15,10),(0,10),(.15,10)):
                fov = min(camera["FOV"]+extra, 96)
                if not 1.1 <= start[2]+dz <= 1.65:
                    continue
                # Translate both points equally so yaw and pitch are unchanged.
                shifted = {key: [a+b for a,b in zip(camera[key], (dx,dy,dz))] for key in ("Eye","Look")}
                item = dict(camera, FOV=fov, **shifted)
                if item not in result:
                    result.append(item)
    return result


def check_blockers(surface, index):
    blocked = surface.get("blockers", {})
    require(all(0 < int(j) <= 65535 and int(j) != index and type(n) is int and n > 0 for j,n in blocked.items())
            and sum(blocked.values())+sum(surface["parts"].values()) == surface.get("isolated_pixels", 0),
            "invalid occlusion attribution")


def evaluate(view, frame, kinds, ledger):
    import finish_scene
    scene = frame["scene"]
    require((scene["decorations"] or []) == ledger["decorations"], "changed floor schedule")
    surfaces = {int(i): row for i,row in scene["surfaces"].items()}
    subjects = []
    for old in view["subjects"]:
        i = old["index"]
        s = surfaces[i]
        check_blockers(s, i)
        subjects.append(dict(index=i, visible=sum(s["parts"].values()), blockers=s.get("blockers", {})))
    area = frame["width"]*frame["height"]
    require((frame["width"],frame["height"]) == (wb.POLICY["width"],wb.POLICY["height"])
            and 0 <= scene["background_pixels"] <= area, "different probe resolution")
    stats = dict(subjects=subjects, background=scene["background_pixels"]/area)
    finish_scene.assess_subjects(stats, surfaces, {s["index"]:s.get("original",0) for s in view["subjects"]}, kinds, area)
    stats["pass"] = not stats["insufficient"] and stats["primary"] and stats["background"] <= .30
    return stats


def camera_rank(view, camera, stats):
    """Rank passing views without trading an occluded target for a tiny one."""
    affected = {t["index"]: t["visible"] for t in view["subjects"] if t["index"] in view["insufficient"]}
    retention = min((t["visible"] / affected[t["index"]] for t in stats["subjects"]
                     if affected.get(t["index"])), default=1.)
    margin = min(min(t["in_frame"]-.88, t["unoccluded"]-.60) for t in stats["subjects"])
    travel = math.dist(view["camera"]["Eye"], camera["Eye"])
    # Once the old pixel budget is met, safe margins beat magnification.
    return min(1., retention), min(.05, margin) - travel*.025 - .001*(camera["FOV"]-view["camera"]["FOV"])


def _run(renderer, request, folder):
    run = subprocess.run([str(renderer), "-out-dir", str(folder)], input=wb.encode(request),
                         capture_output=True, timeout=180)
    require(run.returncode == 0, "camera validation failed " + run.stderr.decode(errors="replace")[:300])
    outputs = parse(run.stdout)
    require([r["id"] for r in outputs] == [s["id"] for s in request["shots"]], "missing camera probe")
    return outputs


def propose(view, floor, request, ledger, renderer, stage, source_request, semantic):
    """Retain the original result. Never issue generation jobs for alternatives."""
    import finish_scene
    pool = candidates(view, floor, ledger)
    outcome = dict(tried=len(pool), status="no_feasible_camera", diagnostic_only=True, ready=False)
    if not pool:
        return outcome
    source = next(s for s in request["shots"] if s["id"] == view["id"])
    shots = [dict(source, id="probe-"+str(i), camera=camera) for i,camera in enumerate(pool)]
    probe = dict(request, shots=shots, scene=dict(request["scene"], probe_only=True))
    kinds = {p["index"]: p["kind"] for p in request["components"] if p["index"] > 0}
    with tempfile.TemporaryDirectory(dir=stage) as root:
        samples = _run(renderer, probe, root)
        ranking = []
        for i, frame in enumerate(samples):
            stats = evaluate(view, frame, kinds, ledger)
            if not stats["pass"]:
                continue
            ranking.append((camera_rank(view, pool[i], stats), i))
        outcome["passing_probes"] = len(ranking)
        if len(ranking)>3:
            outcome["status"] = "review_budget_exhausted"
        for (retained, _), i in sorted(ranking, reverse=True)[:3]:
            key = view["id"]+"-alternative"
            shot = dict(source, id=key, camera=pool[i])
            task = dict(request, shots=[shot])
            with tempfile.TemporaryDirectory(dir=root) as tmp:
                tmp = Path(tmp)
                frame, = _run(renderer, task, tmp)
                require(frame["scene"] == samples[i]["scene"], "camera probe diverged from full render")
                entry = dict(shot, room=view["room"], floor=view["floor"], source=view["source"], portal=None,
                             planned=view["planned"], joint_ok=view["joint_ok"],
                             unresolved_edges=view["unresolved_edges"])
                selection = {key:(entry,view["subjects"],None)}
                # Project the original floor at this new camera as well. Never
                # reuse the old aperture masks or the old single-screen probes.
                inputs = {floor["id"]: dict(source_request, shots=[dict(id=key, camera=pool[i])])}
                original = finish_scene.control._run_semantics(semantic, inputs)[key]
                hits = [dict(h) for h in ledger["probes"]]
                finish_scene.studio.probe_screens(inputs,hits,semantic)
                checked_ledger = dict(ledger,probes=hits)
                with tempfile.TemporaryDirectory(dir=root) as checked:
                    checked = Path(checked)
                    finish_scene._stage_view(tmp,checked,task,selection,original,frame,checked_ledger)
                    if set(entry["review"])-{"unresolved_edges", "upstream_view"}:
                        continue
                    for path in checked.iterdir():
                        path.rename(stage/path.name)
                outcome.update(status="verified_alternative", view=entry, preserves_target_pixels=retained >= 1.,
                               distance_m=math.dist(view["camera"]["Eye"],pool[i]["Eye"]))
                return outcome
    return outcome
