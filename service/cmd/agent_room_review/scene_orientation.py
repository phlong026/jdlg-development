"""Estimate chair and bench axes from registered floor-plan ink.

The traced rectangle is only a search region. Four independent side profiles
supply an angle modulo 90 degrees. A companion may disambiguate the facing,
but never supplies the measured angle or overrides weak image evidence.
"""
from math import atan2, cos, degrees, hypot, radians, sin

from PIL import Image

from harness import require


# Forward direction of a whitebox fixture in plan coordinates (+Y down).
_FORWARD = {"a": 90, "b": 180, "c": -90, "d": 0}


def _profiles(points, angle, margin):
    """Count distinct tangent pixels in each three-pixel-wide normal bin."""
    c, s = cos(radians(angle)), sin(radians(angle))
    columns, rows = {}, {}
    for x, y in points:
        u, v = round(x*c + y*s), round(y*c - x*s)
        columns.setdefault(u, set()).add(v)
        rows.setdefault(v, set()).add(u)

    def side(bins, sign):
        return max(((len(line | bins.get(k-1, set()) | bins.get(k+1, set())), k)
                    for k, line in bins.items() if k*sign > margin), default=(0, 0))

    peaks = [side(profile, sign) for profile in (columns, rows) for sign in (-1, 1)]
    return sum(count*count for count, _ in peaks), angle, peaks


def _measure(plan, part):
    (x, y), (right, bottom) = part["a"], part["b"]
    w, h = right-x, bottom-y
    if min(x, y) < 0 or right >= plan.width or bottom >= plan.height or min(w, h) < 20:
        return None
    # Bound work on high-resolution sheets, preserve the scale of both axes.
    stride = max(1, max(w, h)/180)
    if w*h > 2_000_000:
        return None
    pixels = plan.crop((x, y, right+1, bottom+1))
    points = {(round((i % (w+1)-w/2)/stride, 1), round((i // (w+1)-h/2)/stride, 1))
              for i, v in enumerate(pixels.getdata()) if v < 240}
    side = min(w, h)/stride
    if len(points) < side or len(points) > 24*max(w, h)/stride:
        return None
    scores = [_profiles(points, a, .18*side) for a in range(-45, 45)]
    best, angle, peaks = max(scores)
    alternative = max(s for s, a, _ in scores if abs((a-angle+45) % 90-45) >= 12)
    lengths = [n for n, _ in peaks]
    spans = [(peaks[i+1][1]-peaks[i][1])*stride for i in (0, 2)]
    if min(lengths) < .18*side or min(spans) < .42*min(w, h):
        return None
    return dict(axis_degrees=angle, support=lengths, contrast=round(best/max(1, alternative), 3),
                spans_px=[round(t, 2) for t in spans])


def _center(part):
    return [(a+b)/2 for a, b in zip(part["a"], part["b"])]


def _companion(seat, fixtures, evidence, scale):
    """Accept only a unique, co-oriented small stool in the same space."""
    x, y = _center(seat)
    candidates = []
    for other in fixtures:
        if not set(seat["rooms"]).intersection(other["rooms"]):
            continue
        a, b = _center(other)
        distance = hypot(a-x, b-y)*scale
        if other["kind"] != "bench" or not .35 <= distance <= 1.1:
            continue
        shape = evidence.get(other["index"])
        if not shape or shape["contrast"] < 1.35 or max(shape["spans_px"])*scale > .8:
            continue
        angle = evidence[seat["index"]]["axis_degrees"]
        bearing = degrees(atan2(b-y, a-x))
        if (abs((shape["axis_degrees"]-angle+45) % 90-45) <= 6 and
                abs((bearing-angle+45) % 90-45) <= 12):
            candidates.append((other["index"], bearing))
    return candidates[0] if len(candidates) == 1 else None


def orientations(floor, plan_path):
    """Suggest mutations only. The caller checks placement against all solids."""
    scale = floor["scale"]
    require(.0001 <= scale <= 1, "invalid furniture scale")
    seats = [p for p in floor["components"] if p["kind"] in ("chair", "bench")]
    indices = {s["index"] for s in seats}
    require(len(indices) == len(seats) and all(type(i) is int and 0 < i < 65536 for i in indices),
            "ambiguous seating identity")
    with Image.open(plan_path) as page:
        require(page.format == "PNG" and list(page.size) == floor["size"], "unregistered plan")
        plan = page.convert("L")
    evidence = {p["index"]: _measure(plan, p) for p in seats}
    pairs = {}
    for seat in seats:
        i = seat["index"]
        if (seat["kind"] != "chair" or seat.get("back") not in _FORWARD or not evidence[i]
                or evidence[i]["contrast"] < 1.1 or abs(evidence[i]["axis_degrees"]) < 5):
            continue
        match = _companion(seat, seats, evidence, scale)
        if match:
            pairs[i] = match
    claims = [j for j, _ in pairs.values()]
    pairs = {i: pair for i, pair in pairs.items() if claims.count(pair[0]) == 1}
    stools = {j: i for i, (j, _) in pairs.items()}

    results = []
    for part in seats:
        i = part["index"]
        shape = evidence[i]
        row = dict(index=i, degrees=0, width=0, depth=0, asset="", status="review",
                   reason="insufficient_strokes", evidence=shape)
        results.append(row)
        if not shape:
            continue
        if part["kind"] == "chair" and part.get("back") not in _FORWARD:
            row["reason"] = "unknown_back"
            continue
        if shape["contrast"] < 1.25 and i not in pairs:
            row["reason"] = "ambiguous_outline"
            continue
        angle = shape["axis_degrees"]
        if abs(angle) < 5:
            row.update(status="keep", reason="aligned_with_plan")
            continue
        if i in pairs:
            stool, bearing = pairs[i]
            direction = bearing - _FORWARD[part["back"]]
            angle += round((direction-angle)/90)*90
            row.update(asset="lounge_chair", companion=stool)
        elif i in stools:
            row.update(asset="ottoman", companion=stools[i])
        elif abs(angle) >= 40:
            row["reason"] = "ambiguous_facing"
            continue
        spans = shape["spans_px"]
        if abs(angle-shape["axis_degrees"]) % 180 == 90:
            spans = spans[::-1]
        width, depth = [round(t*scale, 5) for t in spans]
        if min(width, depth) < .2 or max(width, depth) > 2.6:
            row["reason"] = "implausible_size"
            continue
        row.update(status="apply", degrees=(angle+180) % 360-180, width=width, depth=depth,
                   reason="paired_plan_axes" if row["asset"] else "plan_axes")
    return results
