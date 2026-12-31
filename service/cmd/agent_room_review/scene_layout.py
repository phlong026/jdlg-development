"""Test inferred boundaries and measured furniture poses before 3D production."""
from math import cos, hypot, radians, sin

from harness import require


def _line_profile(edge, scale, im, span=None):
    # A second long parallel stroke or solid fill is contrary evidence, even
    # when the projected appliance would be easier to see without the wall.
    a, b = edge["a"], edge["b"]
    axis = 0 if a[0] == b[0] else 1
    start, stop = span or sorted((a[1-axis], b[1-axis]))
    margin = min(32, max(4, round(.14 / scale)))
    if stop - start < 15 or not (0 <= start < stop < im.size[1-axis] and
                                margin <= a[axis] < im.size[axis]-margin):
        return False
    lines = []
    for offset in range(-margin, margin+1):
        x = a[axis] + offset
        ink = sum(im.getpixel((x, y) if not axis else (y, x)) < 190 for y in range(start, stop))
        if ink >= .50*(stop-start):
            lines.append(offset)
    return bool(lines and min(map(abs, lines)) <= 1 and len(lines) <= 3 and
                (lines[-1] - lines[0] + 1) == len(lines) and len(lines)*scale <= .035)


def _panel_mark(part, plan):
    # Both diagonals of a fitted-unit symbol must extend beyond the text in
    # the centre. A label or a dark rectangle alone is not a cabinet symbol.
    (x, y), (right, bottom) = part["a"], part["b"]
    if min(right-x, bottom-y) < 24 or min(x, y) < 0 or right >= plan.width or bottom >= plan.height:
        return False
    for reverse in (False, True):
        for points in (range(9, 39, 3), range(63, 93, 3)):
            found = 0
            for i in points:
                xx = round(x+(right-x)*i/100)
                yy = round(y+(bottom-y)*((100-i) if reverse else i)/100)
                ink = min(plan.getpixel((xx+d, yy+dy)) for d in range(-2, 3) for dy in (-1, 0, 1))
                found += ink < 240
            if found < 7:
                return False
    return sum(plan.getpixel((round(x+(right-x)*i/10), round(y+(bottom-y)*j/10))) > 240
               for i in (2, 8) for j in (4, 6)) >= 3


def classify_screens(floor, hits, plan):
    """Only change derived line blockers. Keep walls and real footprints intact."""
    parts = {p["id"]: p for p in floor["components"]}
    groups = {}
    for h in hits:
        if h["floor"] == floor["id"]:
            groups.setdefault(h["blocker"], []).append(h)
    decisions = []
    scale = floor["scale"]
    for key, group in groups.items():
        edge = parts[key]
        a, b = edge["a"], edge["b"]
        axis = 0 if a[0] == b[0] else 1
        u = 1-axis
        start, end = sorted((a[u], b[u]))
        own = edge["rooms"]
        footprint = _footprint(edge, scale)
        panels = [parts[h["fixture"]] for h in group]
        spans = sorted((p["a"][u], p["b"][u]) for p in panels)
        gap = max([abs(start-spans[0][0]), abs(end-spans[-1][1])] +
                  [abs(x[1]-y[0]) for x, y in zip(spans, spans[1:])])
        tests = dict(
            inferred=edge["kind"] == "partition" and not edge.get("back") and not edge.get("opposite")
                     and not edge.get("depth_m") and a[axis] == b[axis] and start < end,
            one_room=len(own) == 1 and all(p["rooms"] == own for p in panels),
            continuous=gap <= max(1, .015/scale) and all(h["front_coverage"] >= .95 for h in group),
            no_structure=not any(c["id"] != key and c["kind"] in
                ("wall", "column", "door", "window", "partition", "partition_edge", "unknown") and
                _intersect(footprint, _footprint(c, scale)) for c in parts.values()),
            single_line=_line_profile(edge, scale, plan) and
                        all(_line_profile(edge, scale, plan, span) for span in spans),
            cabinet_symbols=all(_panel_mark(p, plan) for p in panels),
            visible_gain=all(h.get("projections") and not any(p["front_before"] for p in h["projections"])
                and any(p["front_without_blocker"] >= 100 for p in h["projections"]) for h in group))
        decisions.append(dict(blocker=key, fixtures=[p["id"] for p in panels], checks=tests,
                              action="panel_edge" if all(tests.values()) else "review"))
    return decisions


def _footprint(part, scale, pose=None):
    a, b = part["a"], part["b"]
    kind = part["kind"]
    if kind in ("door", "wall", "window", "partition", "partition_edge", "unknown") and not part.get("back"):
        # Match Mesh.strip: the line is the directed inside face. Preserve the
        # full reveal plus the projecting door frame or window sill.
        dx, dy = b[0]-a[0], b[1]-a[1]
        length = hypot(dx, dy)
        require(length > 0, "empty boundary")
        if kind in ("wall", "window", "door") or part.get("depth_m"):
            left, right = -(part.get("depth_m") or .12), 0
            if kind in ("door", "window"):
                left -= .001
                right = .042 if kind == "window" else .013
        else:
            left, right = -.026, .026
        return [(p[0]*scale-dy*d/length, p[1]*scale+dx*d/length)
                for p, d in ((a, left), (b, left), (b, right), (a, right))]
    cx, cy = [(x+y)*scale/2 for x, y in zip(a, b)]
    x, y = [abs(t-s)*scale for s, t in zip(a, b)]
    if pose and pose["width"]:
        x, y = pose["width"], pose["depth"]
    angle = radians(pose["degrees"]) if pose else 0
    return [(cx+u*cos(angle)-v*sin(angle), cy+u*sin(angle)+v*cos(angle))
            for u, v in ((-x/2, -y/2), (x/2, -y/2), (x/2, y/2), (-x/2, y/2))]


def _intersect(a, b):
    # Separating-axis test for two oriented bounds. Touching edges are OK.
    for poly in (a, b):
        for p, q in zip(poly[:2], poly[1:3]):
            nx, ny = p[1]-q[1], q[0]-p[0]
            left, right = [[x*nx+y*ny for x, y in v] for v in (a, b)]
            if min(max(left), max(right)) <= max(min(left), min(right))+1e-9:
                return False
    return True


def _tucked(before, after, table):
    # Compare the seat's reach towards the table centre. This direction is
    # stable for an oblique chair and does not confuse a corner with the seat
    # front. Also cap growth of the shallowest overlap on the table axes.
    if not _intersect(before, table):
        return False
    dx, dy = [(sum(t)-sum(b))/4 for b, t in zip(zip(*before), zip(*table))]
    length = hypot(dx, dy)
    if length < 1e-6:
        return False

    def reach(shape):
        return max((x*dx+y*dy)/length for x, y in shape)

    def depth(shape):
        return min(min(max(a)-min(b), max(b)-min(a)) for a, b in zip(zip(*shape), zip(*table)))

    prior = depth(before)
    return reach(after) <= reach(before)+.01 and depth(after) <= prior+min(.05, .2*prior)


def check_poses(floor, suggestions):
    """Reject new collisions. A rejected pose may constrain other chairs."""
    # Unresolved architectural edges share the non-rendered instance zero.
    # Key those individually by component ID to retain every boundary.
    parts = {p["index"] or p["id"]: p for p in floor["components"]
             if (p["index"] > 0 or p["kind"] in ("unknown", "partition_edge")) and
             p["kind"] not in ("virtual", "open_boundary", "cabinet_edge")}
    records = [dict(s) for s in suggestions]
    accepted = {p["index"]: p for p in records if p["status"] == "apply"}
    require(len(accepted) == sum(p["status"] == "apply" for p in records), "duplicate furniture pose")
    scale = floor["scale"]
    original = {i: _footprint(p, scale) for i, p in parts.items()}
    current = dict(original)
    for i, pose in accepted.items():
        require(i in parts and parts[i]["kind"] in ("chair", "bench"), "unexpected floor asset")
        current[i] = _footprint(parts[i], scale, pose)
    while accepted:
        blocked = {}
        for i in accepted:
            for j, shape in current.items():
                if i == j or not _intersect(current[i], shape):
                    continue
                # Seating is drawn tucked under a table. Its existing plan overlap
                # is allowed only for that host, never for walls or another seat.
                if parts[j]["kind"] in ("desk", "table") and _tucked(original[i], current[i], shape):
                    continue
                blocked[i] = dict(reason="footprint_collision", obstacle=parts[j]["id"])
                break
        # A pair is one proposed change. Restore both footprints before
        # repeating the collision pass, including when one pose was uncertain.
        for i, pose in accepted.items():
            j = pose.get("companion")
            if j is not None and (j in blocked or accepted.get(j, {}).get("companion") != i):
                blocked.setdefault(i, dict(reason="companion_unavailable"))
        if not blocked:
            break
        for i, evidence in blocked.items():
            accepted.pop(i).update(status="review", **evidence)
            current[i] = original[i]
    return records
