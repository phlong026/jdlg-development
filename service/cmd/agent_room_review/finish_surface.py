"""Per-shot evidence limits derived from visible surfaces, never an image verdict."""
from harness import require

PANELS = {"cabinet", "fridge", "wardrobe"}
OPENINGS = {"door", "window"}
PARTS = {"front", "side", "back", "top", "bottom", "jamb_a", "jamb_b", "header", "other"}


def scope(kind, surface):
    """A border strip is insufficient evidence for a whole opening or panel."""
    parts = surface["parts"]
    if surface["near_clipped"]:
        return "fragment"
    # Ignore isolated single-pixel contacts as a distinguishing feature.
    visible = {key for key, count in parts.items() if count >= 2}
    if kind in PANELS and "front" not in visible:
        return "fragment"
    if kind in OPENINGS:
        jambs = visible & {"jamb_a", "jamb_b"}
        if not jambs or (len(jambs) < 2 and not visible & {"header", "bottom"}):
            return "fragment"
    return "identifiable"


def observation(raw, component, by_id):
    s = raw.get("surface")
    require(isinstance(s, dict) and isinstance(s.get("parts"), dict) and
            type(s.get("near_clipped")) is bool and s["parts"] and set(s["parts"]) <= PARTS and
            all(type(n) is int and n > 0 for n in s["parts"].values()) and
            sum(s["parts"].values()) == raw["pixels"] and raw["id"] == component["id"]
            and raw["kind"] == component["kind"], "invalid surface evidence")
    edges = s["neighbors"]
    require(isinstance(edges, dict) and all(cid in by_id and cid != component["id"]
            and type(n) is int and n > 0 for cid, n in edges.items()), "invalid surface neighbors")
    neighbors = [dict(id=k, kind=by_id[k]["kind"], contact_pixels=edges[k])
                 for k in sorted(edges, key=lambda k: (-edges[k], k))]
    return dict(scope=scope(component["kind"], s), surface=s, contacts=neighbors,
                rooms=component.get("rooms", []))


def reprojected(target, visible):
    """Confirm the planned ID and its visible part on the exported mesh."""
    hit = next((v for v in visible if v["index"] == target["index"]), None)
    if not hit or hit["pixels"] <= 0 or target["pixels"] <= 0:
        return False
    limit = hit.get("scope") or scope(hit["kind"], hit["surface"])
    return limit == "identifiable" and abs(hit["pixels"] - target["pixels"]) <= 1


def visible_finish(component):
    if component.get("scope") != "fragment":
        return component["finish"]
    kind = component["kind"]
    if kind in PANELS:
        return "仅保留实际入镜的柜体表面和收口，按材料编号上色，禁止补出未入镜的正面和分缝"
    if kind in OPENINGS:
        return "仅按投影保留可见框边、厚度与转角，禁止补齐画外边框、开口或门扇"
    return "只保留镜内表面与颜色，禁止补画遮挡后或画外结构"


def assessment(contract, result):
    components = {c["id"]: c for c in contract["components"]}
    observed = {x["component_id"]: x for x in result["components"]}
    required = set(contract["required_ids"])
    fragments = {cid for cid, c in components.items() if c.get("scope") == "fragment"}
    excluded = {cid for cid, c in components.items() if c.get("scope") == "unobservable"}
    limited = {cid for cid in fragments | excluded if components[cid]["kind"] in OPENINGS}
    excluded.update(v["component_id"] for v in result.get("violations", []) if v["component_id"] in components)
    unmatched = {cid for cid in components if observed.get(cid, {}).get("status") != "matched"
                 or observed[cid].get("visible") != "yes"}
    unmatched.update(excluded)
    missing = sorted(required & (unmatched | fragments) | (required - components.keys()))
    unknown_openings = {cid for cid in unmatched if components[cid]["kind"] in OPENINGS}
    unexplained = any(row["status"] == "unknown" and not any(
        components[cid]["kind"] == row["kind"] for cid in limited & fragments)
        for row in result["opening_counts"])
    return dict(subjects=dict(expected=len(required), unresolved=missing,
                              matched=len(required) - len(missing), **{"pass": not missing}),
                fragment_ids=sorted(fragments), unresolved=sorted(unmatched),
                unknown_openings=sorted(unknown_openings), limited_openings=sorted(limited),
                opening_needs_review=bool(unknown_openings - fragments) or unexplained)


def merge_views(shots):
    """Deduplicate true physical IDs; fragments cannot certify a complete object."""
    ledger = {}
    for shot, contract, result in shots:
        answers = {r["component_id"]: r for r in result["components"]}
        violations = {v["component_id"] for v in result.get("violations", [])}
        for item in contract["components"]:
            cid = item["id"]
            row = ledger.setdefault(cid, dict(kind=item["kind"], finish_id=item["finish_id"],
                                               confirmed=[], fragments=[], unknown=[], conflict=[]))
            require(row["kind"] == item["kind"], "physical kind changed across views")
            answer = answers.get(cid, {})
            if (cid in violations or answer.get("visible") == "no" or answer.get("status") == "conflict" or
                    item["finish_id"] != row["finish_id"]):
                key = "conflict"
            elif (item.get("scope") == "unobservable" or answer.get("visible") != "yes"
                  or answer.get("status") != "matched"):
                key = "unknown"
            elif item.get("scope") == "fragment":
                key = "fragments"
            else:
                key = "confirmed"
            row[key].append(shot)
    for row in ledger.values():
        row["status"] = ("conflict" if row["conflict"] else
                         "confirmed" if row["confirmed"] else "unknown")
    return ledger
