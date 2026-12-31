"""Bounded, image-free search of reachable viewpoints on the registered floor."""
import math
from pathlib import Path
import subprocess

from harness import parse, require
import finish_control as control
import finish_scene
import finish_studio
import finish_surface
import scene_layout
import scene_reframe
import whitebox as wb

AREA = wb.POLICY["width"] * wb.POLICY["height"]
MAX_SUBJECTS = 8


def _entry(floor,room,p,regions,obstacles,offset=0):
    """Require a connected portal and a supported 60 cm approach, including the reveal."""
    scale = floor["scale"]
    rooms = p["rooms"]
    sides = [p,p.get("opposite")]
    face,other = sides if rooms[0]==room else sides[::-1]
    if (not face or not 1<=len(rooms)<=2 or len(set(rooms))!=len(rooms) or face["kind"]!=p["kind"]
            or (p["kind"]=="door" and p["index"]<=0)):
        return None
    a,b = face["a"],face["b"]
    if (a[0]==b[0])==(a[1]==b[1]):
        return None
    k = int(a[0]==b[0])
    n = 1-k
    sign = (1 if b[k]>a[k] else -1)*(1 if k==0 else -1)
    lo,hi = sorted((a[k],b[k]))
    outside = a[n]*scale
    approach = None
    if len(rooms)==2:
        if not other or other["kind"]!=p["kind"] or not any(
                q["id"]==p["id"] and q["passage"] and q["rooms"]==rooms and q["kind"]==p["kind"]
                for q in floor.get("links",[])):
            return None
        x,y = other["a"],other["b"]
        # Match the aperture pairing tolerances in whitebox/assembly.go.
        gap = (a[n]-x[n])*sign*scale
        drift = max(abs(a[k]-y[k]),abs(b[k]-x[k]))*scale
        paired = (abs(gap)<=.03+1e-9 and drift==0 if p["kind"]=="virtual"
                  else 0<=gap<=.30 and drift<=.08)
        if x[n]!=y[n] or (b[k]-a[k])*(y[k]-x[k])>=0 or not paired:
            return None
        outside = x[n]*scale
        lo,hi = max(lo,min(x[k],y[k])),min(hi,max(x[k],y[k]))
        approach = scene_reframe._standing_area(floor,rooms[1-rooms.index(room)])
    elif p["kind"]=="virtual":
        # A single virtual line alone is not a passage. Confirm the slab on
        # the other side. Retained patches require a separate agreement.
        approach = [[v*scale for v in q[0]+q[2]] for q in floor.get("landing") or [] if len(q)==4]
    else:
        outside -= sign*(p.get("depth_m") or .12)
    if (hi-lo)*scale < .68:
        return None
    # Wide openings can have furniture in the middle. Try only lanes
    # whose full 60 cm width remains inside the paired jambs with margin.
    center = (lo+hi)*scale/2 + offset*((hi-lo)*scale-.68)/2

    def point(u,v):
        return (u,v) if k==0 else (v,u)

    # The support square begins exactly on the inside face. Extend the
    # obstacle check through the reveal but exempt only this door's frame.
    threshold = a[n]*scale
    remaining = [poly for part,poly in obstacles if part is not p]
    for u in (center-.18,center,center+.18):
        start = point(u,threshold+.12*sign)
        end = point(u,threshold+.25*sign)
        if not scene_reframe._clear(start,end,regions,remaining):
            return None
        if approach is not None and not scene_reframe._clear(
                point(u,outside-.12*sign),point(u,outside-.18*sign),approach,remaining):
            return None
    lane = [point(u,v) for u,v in ((center-.30,outside),(center+.30,outside),
                                   (center+.30,threshold),(center-.30,threshold))]
    if outside!=threshold and any(scene_layout._intersect(lane,poly) for poly in remaining):
        return None
    return point(center,threshold+.25*sign)


def stations(floor, ledger, room, wide=False):
    """Seed the search inside a recorded doorway. Never step over a divider."""
    regions = scene_reframe._standing_area(floor, room)
    if not regions:
        return []
    scale = floor["scale"]
    poses = {p["index"]: p for p in ledger["poses"] if p["status"] == "apply"}
    obstacles, doors = [], []
    for p in floor["components"]:
        if p["kind"] not in ("virtual", "open_boundary", "cabinet_edge"):
            obstacles.append((p,scene_layout._footprint(p, scale, poses.get(p["index"]))))
        if room not in p["rooms"] or p["kind"] not in ("door", "virtual"):
            continue
        doors.append(p)

    footprints = [poly for _,poly in obstacles]

    def clear(a,b):
        return scene_reframe._clear(a,b,regions,footprints)

    offsets = (0,-1,1,-.5,.5) if wide else (0,)
    seeds = [d for p in doors for shift in offsets
             if (not shift or math.dist(p["a"],p["b"])*scale >= 1.10)
             and (d:=_entry(floor,room,p,regions,obstacles,shift)) and clear(d,d)]
    if not seeds:
        return []
    xs,ys,xmax,ymax = zip(*regions)

    def grid(lo,hi):
        n = min(14, max(1, math.ceil((hi-lo-.26)/.24)))
        return [lo+.13 + i*(hi-lo-.26)/n for i in range(n+1)] if hi-lo >= .26 else []

    points = {(i,j):(x,y) for i,x in enumerate(grid(min(xs),max(xmax)))
              for j,y in enumerate(grid(min(ys),max(ymax))) if clear((x,y),(x,y))}
    frontier = [ij for ij,p in points.items() if any(math.dist(p,d) <= .65 and clear(p,d) for d in seeds)]
    reached = set(frontier)
    for i,j in frontier:
        for k in ((i-1,j),(i+1,j),(i,j-1),(i,j+1)):
            if k in points and k not in reached and clear(points[i,j],points[k]):
                reached.add(k)
                frontier.append(k)
    return list(dict.fromkeys(seeds + [points[k] for k in sorted(reached)]))


def heading(camera):
    x,y,z = [a-b for a,b in zip(camera["Look"],camera["Eye"])]
    return math.atan2(y,x), math.atan2(-z,math.hypot(x,y))


def allowed(camera,requested):
    yaw,tilt = heading(camera)
    delta = math.remainder(yaw-heading(requested)[0],math.tau)
    return (1.1 <= camera["Eye"][2] <= 1.65 and not camera["OrthoWidth"] and
            56 <= camera["FOV"] <= 96 and abs(math.degrees(delta)) <= 60.00001 and
            abs(math.degrees(tilt)) <= 20.00001)


def _corners(points):
    return [(x,y,z) for x in (min(points[0]),max(points[0])) for y in (min(points[1]),max(points[1]))
            for z in (min(points[2]),max(points[2]))]


def cameras(points, requested, groups):
    """Use a box estimate for shortlisting only. Final rays use actual triangles."""
    boxes = [_corners(list(zip(*g))) for g in groups]
    base = heading(requested)[0]
    trials = 0
    pool = []
    for x,y in points:
        offsets = [math.remainder(math.atan2((b[0][1]+b[-1][1])/2-y, (b[0][0]+b[-1][0])/2-x)-base,math.tau)
                   for b in boxes]
        center = (min(offsets)+max(offsets))/2
        for turn in sorted({max(-60,min(60,math.degrees(center)+d)) for d in (-24,-12,0,12,24)}):
            yaw = base+math.radians(turn)
            c,s = math.cos(yaw),math.sin(yaw)
            local = [[((u-x)*c+(v-y)*s,(v-y)*c-(u-x)*s,w) for u,v,w in b] for b in boxes]
            for z in (1.1,1.36,1.62):
                for tilt in (-8,0,10,16,20):
                    angle = math.radians(tilt)
                    ca,sa = math.cos(angle),math.sin(angle)
                    trials += 1
                    projected = []
                    for box in local:
                        vertices = [(u*ca-(w-z)*sa, v, -u*sa-(w-z)*ca) for u,v,w in box]
                        if min(u for u,_,_ in vertices) <= .01:
                            break
                        us = [v/u for u,v,w in vertices]
                        vs = [w/u for u,v,w in vertices]
                        projected.append((min(us),max(us),min(vs),max(vs)))
                    if len(projected)!=len(boxes):
                        continue
                    for fov in (96,86,74):
                        a = math.tan(math.radians(fov)/2)
                        b = a*.75
                        fit = min(max(0,min(r,a)-max(l,-a))*max(0,min(d,b)-max(t,-b))/
                                  max(1e-12,(r-l)*(d-t)) for l,r,t,d in projected)
                        if fit >= .77:
                            pool.append(dict(Eye=[x,y,z], Look=[x+c,y+s,z-math.tan(angle)], FOV=fov, OrthoWidth=0))
    # Preserve spatial and angular diversity rather than considering only the
    # most centred or the first part of the room.
    if len(pool)>1536:
        pool = [pool[i*len(pool)//1536] for i in range(1536)]
    return trials,pool


def assess(record,kinds,targets):
    final = record["final"]
    counts = {int(i):v for i,v in final["hits"].items()}
    require(final["samples"] == AREA == sum(counts.values()) and
            all(type(n) is int and n >= 0 for n in counts.values()), "incomplete sight survey")
    surfaces = {int(i):v for i,v in final["surfaces"].items()}
    require(set(surfaces) == set(targets), "sight target mismatch")
    for i,t in surfaces.items():
        scene_reframe.check_blockers(t,i)
    evidence = dict(subjects=[dict(index=i,visible=counts.get(i,0)) for i in targets],
                    background=counts.get(0,0)/AREA)
    baseline = {int(i):n for i,n in (record.get("original") or {}).items()}
    support = {int(i):n for i,n in (record.get("support") or {}).items()}
    overlap = {int(i):n for i,n in (record.get("overlap") or {}).items()}
    if baseline or support or overlap:
        require(sum(baseline.values())==sum(support.values())==AREA and
                all(0<=n<=min(counts.get(i,0),baseline.get(i,0)) for i,n in overlap.items()),
                "incomplete or invalid control evidence")
    finish_scene.assess_subjects(evidence,surfaces,baseline,kinds,AREA)
    protected = set(targets) | {i for i,k in kinds.items() if k in finish_surface.OPENINGS}
    retest = all(overlap.get(i,0)>0 for i in targets) and all(counts.get(i,0) >= .8*support.get(i,0)
        and (kinds[i] not in finish_surface.OPENINGS or counts.get(i,0) >= .8*baseline.get(i,0))
        for i in protected)
    evidence["pass"] = retest and not evidence["insufficient"] and evidence["primary"] and evidence["background"] <= .30
    evidence["overlap"] = overlap
    for subject in evidence["subjects"]:
        subject["before"] = support.get(subject["index"])
    evidence["blockers"] = {str(i):t.get("blockers",{}) for i,t in surfaces.items()}
    evidence["landmarks"] = sorted(i for i,n in counts.items() if i in kinds and n*200 >= AREA)
    return evidence


def _scene_review(stats,record,ledger,floor):
    """Use this camera's three scene versions. Historical projections cannot stand in."""
    stats["review"] = review = []
    if not record.get("original") and not stats["pass"]:
        return  # Below the geometry threshold, so no detailed controls were requested.
    before = {int(i):n for i,n in (record.get("baseline") or {}).items()}
    after = {int(i):n for i,n in record["final"]["hits"].items()}
    if not all(type(n) is int and n>=0 for n in before.values()) or sum(before.values())!=AREA:
        review.append("scene_evidence")
        stats["pass"] = False
        return
    parts = wb.index(floor["components"])
    def visible(counts):
        return {cid for cid,p in parts.items() if p["index"]>0 and counts.get(p["index"])}

    first,last = visible(before),visible(after)
    stats.update(visible_before=sorted(first),visible_after=sorted(last))
    if finish_scene.unresolved_screen(ledger["screens"],first,last) or set(ledger["suppressed"]) & last:
        review.append("ambiguous_partition")
    if any(p["status"]=="review" and (before.get(p["index"]) or after.get(p["index"]))
           for p in ledger["poses"]):
        review.append("pose_conflict")
    if any(p["kind"] in finish_surface.OPENINGS and after.get(p["index"],0)<.8*before.get(p["index"],0)
           for p in parts.values()):
        review.append("opening_obscured")
    panels = record.get("panels") or []
    stats["panel_probes"] = panels
    expected = {(parts[s["blocker"]]["index"],parts[f]["index"])
                for s in ledger["screens"] if s["action"]=="panel_edge" for f in s["fixtures"]}
    required = {(parts[h["blocker"]]["index"],parts[h["fixture"]]["index"])
                for h in ledger["probes"] if h["blocker"] in ledger["suppressed"]}
    if (len(expected)!=len(panels) or expected!=required or
            {parts[k]["index"] for k in ledger["suppressed"]}!={i for i,_ in expected} or
            expected!={(p.get("blocker"),p.get("fixture")) for p in panels} or
            any(any(type(p.get(key)) is not int or not 0<=p[key]<=AREA
                    for key in ("front_before","front_without_blocker","front_after"))
                or p["front_before"]>before.get(p["fixture"],0)
                or p["front_after"]>after.get(p["fixture"],0)
                or finish_scene.panel_conflict(p,p["front_after"]) for p in panels)):
        review.append("panel_obscured")
    stats["pass"] = stats["pass"] and not review


def _request(floor,ledger,mesh):
    parts = wb.index(floor["components"])
    source = mesh
    suppressed = {}
    for key in ledger["suppressed"]:
        mesh = finish_studio._without_screen(mesh,parts[key])
        suppressed[parts[key]["index"]] = [parts[h["fixture"]]["index"] for h in ledger["probes"]
                                           if h["blocker"]==key]
    require(wb.sha(mesh) == ledger["derived_sha256"], "different derived mesh")
    poses = {p["index"]:p for p in ledger["poses"] if p["status"]=="apply"}
    components = control._clean_components(floor["components"])
    finishes = control.physical_finishes(components)
    spec = {p["index"]: dict(kind=p["kind"],finish_id=finishes[p["id"]]["finish_id"])
            for p in components if p["index"]>0}
    vertices,assets = {},[]
    for line in mesh.decode("ascii").splitlines():
        if line.startswith("g "):
            kind,id_text = line.split()[1].rsplit("_",1)
            index = int(id_text)
            require(spec.setdefault(index,dict(kind=kind))["kind"] == kind, "different OBJ group")
            vertices[index] = []
        if line.startswith("v "):
            x,y,z = map(float,line.split()[1:])
            vertices[index].append((x,-y,z))
    for a in ledger.get("collection",{}).get("assets",[]):
        require(a["source"]=="procedural","external catalog needs its bound mesh")
        idx = a["index"]
        require(parts[a["id"]]["index"]==idx,"different catalog identity")
        assets.append(dict(index=idx,profile=a["profile"],back=parts[a["id"]].get("back",""),
                           degrees=poses.get(idx,{}).get("degrees",0)))
    return dict(obj=source.decode("ascii"),components=components,finishes=spec,scale=floor["scale"],
                suppressed=suppressed,poses=list(poses.values()),assets=assets),vertices


def _nearby(candidates, points, requested):
    """Refine the angle and height around promising reachable stations."""
    # Mirror the survey's 10 cm station separation. Changing only height
    # by a few centimetres should not consume the next full angular search.
    def orientation(c):
        yaw,pitch = heading(c)
        return c["FOV"],round(math.cos(yaw),7),round(math.sin(yaw),7),round(pitch,7)

    tested = [(orientation(q["camera"]),q["camera"]["Eye"]) for q in candidates]
    proposals = {}
    for old in candidates:
        camera = old["camera"]
        yaw, pitch = heading(camera)
        for x, y in points:
            if math.dist((x,y),camera["Eye"][:2]) > .62:
                continue
            for z in sorted({camera["Eye"][2],1.1,1.65}):
                for turn in (-8,-4,0,4,8):
                    angle = yaw+math.radians(turn)
                    for tilt in sorted({round(math.degrees(pitch),6),20}):
                        a = dict(Eye=[x,y,z],Look=[x+math.cos(angle),y+math.sin(angle),
                               z-math.tan(math.radians(tilt))],FOV=camera["FOV"],OrthoWidth=0)
                        key = orientation(a)
                        if allowed(a,requested) and not any(key==direction and math.dist(eye[:2],(x,y))<.10
                                and abs(eye[2]-z)<.10 for direction,eye in tested):
                            proposals[x,y,z,key] = a
    return list(proposals.values())[:1536]


def search(floor,ledger,mesh,room,targets,requested,tool):
    require(0<len(targets)<=MAX_SUBJECTS,"sight target limit")
    req,vertices = _request(floor,ledger,mesh)
    points = stations(floor,ledger,room)
    trials,pool = cameras(points,requested,[vertices[i] for i in targets])
    report = dict(targets=targets, stations=len(points),angles=trials, candidates=len(pool),
                  shortlist=0, measured=[], selected=None)
    if (len(req["suppressed"])>4 or any(not 1<=len(fixtures)<=16 for fixtures in req["suppressed"].values())
            or set(targets).intersection(req["suppressed"])):
        report["review"] = ["panel_obscured"]
        return report
    if not pool:
        return report
    _measure(req,ledger,floor,room,targets,requested,tool,pool,report)
    if not report["selected"] and report["shortlist"]:
        refined = _nearby(report["measured"],points,requested)
        if refined:
            report["candidates"] += len(refined)
            _measure(req,ledger,floor,room,targets,requested,tool,refined,report)
    return report


def _measure(req,ledger,floor,room,targets,requested,tool,pool,report):
    require(all(allowed(camera,requested) for camera in pool),"candidate beyond lens limits")
    req.update(candidates=pool,subjects=targets)
    run = subprocess.run([str(Path(tool).resolve())],input=wb.encode(req),capture_output=True,timeout=100)
    require(run.returncode==0,"visibility tool failed "+run.stderr.decode(errors="replace")[:240])
    result = parse(run.stdout)
    require(result["candidates"]==len(pool) and result["decorations"]==ledger["decorations"],
            "changed camera survey or inconsistent furnishing")
    kinds = {p["index"]:p["kind"] for p in floor["components"] if p["index"]>0}
    owners = {p["index"] for p in floor["components"] if room in p["rooms"]}
    report["shortlist"] += result["shortlist"]
    report["triangles"] = result["triangles"]
    for row in result["measurements"]:
        camera = pool[row["index"]]
        stats = assess(row,kinds,targets)
        _scene_review(stats,row,ledger,floor)
        stats["landmarks"] = sorted(owners.intersection(stats["landmarks"]))
        stats["camera"] = camera
        report["measured"].append(stats)
        if stats["pass"] and report["selected"] is None:
            report["selected"] = camera
