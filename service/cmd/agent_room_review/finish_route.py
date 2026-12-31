"""Reproject every recorded view, including failed attempts, without minting image jobs."""
import argparse
import json
from pathlib import Path
import tempfile

import finish_control as fc
import finish_material as material
import finish_surface
from harness import parse, require, write
import joint
from order_review import read_file
import whitebox as wb


def views(row):
    for n, group in enumerate(row["joint"], 1):
        prefix = f"{row['id']}-V{n}"
        if not group["shots"]:
            photo = row["photos"][n - 1]
            require(not group["pass"] and photo["name"] == prefix+"-photo.png", "invalid retained view")
            yield prefix+"-photo", dict(camera=photo["camera"], quality=photo["selected"]), False
        for j, shot in enumerate(group["shots"], 1):
            key = f"{prefix}-J{j}"
            require(shot["name"] == key+".png", "unbound joint view")
            yield key, shot, group["pass"]


def subjects(quality, visible):
    # OBJ export rounds vertices to six decimals. A missing subject is never rounding noise.
    pixels = {c["index"]: c["pixels"] for c in visible}
    results = []
    for target in quality["targets"]:
        n = pixels.get(target["index"], 0)
        prev = target["pixels"]
        results.append(dict(index=target["index"], expected=prev, pixels=n,
                            reproduced=(abs(n-prev) <= 1 and bool(n) == bool(prev))))
    return results


def valid_room(row):
    valid = joint.audit(row) and row["context_ok"]
    require(valid == row["joint_ok"], "inconsistent camera status")
    return valid


def inspect(source, out, semantic_tool, material_tool):
    source, out = Path(source), Path(out)
    require(not out.exists() and not out.is_symlink() and source.resolve() not in out.resolve().parents,
            "new diagnostic directory outside source required")
    data = read_file(source/"report.json")
    report = parse(data)
    rows = wb.index(report["rows"])
    require(report["version"] == "joint-v1" and report["policy"] == wb.POLICY and
            all(rid.isascii() and rid.isalnum() for rid in rows), "invalid source report")
    requests, _, manifest = fc._semantic_rows(source, report, rows)
    require(manifest["report.json"] == wb.sha(data), "unbound joint review")
    overview, recordings, contracts = [], {}, {}
    for floor in report["floors"]:
        req = requests[floor["id"]]
        req["shots"] = []
        for rid in floor["rooms"]:
            row = rows[rid]
            valid = valid_room(row)
            records = []
            for key, shot, planned in views(row):
                name = key+".png"
                _, size = wb.page_data(source/name, manifest[name])
                require(tuple(size) == material.SIZE and key not in recordings, "wrong camera asset")
                req["shots"].append(dict(id=key, camera=shot["camera"]))
                entry = dict(id=key, planned=planned, camera=shot["camera"], whitebox_sha256=manifest[name])
                records.append(entry)
                recordings[key] = (entry, shot["quality"])
            overview.append(dict(id=rid, label=row["label"], joint_ok=valid,
                                 unresolved_edges=row["unresolved_edges"], notes=row["explain"],
                                 shots=records))
    require(len(overview) == len(rows) and len({r["id"] for r in overview}) == len(rows), "room coverage")
    with tempfile.TemporaryDirectory(dir=out.parent) as root:
        stage = Path(root)/"diagnostic"
        stage.mkdir(mode=0o700)
        (stage/"masks").mkdir(mode=0o700)
        raw = fc._run_semantics(semantic_tool, requests, stage/"masks")
        require(raw.keys() == recordings.keys(), "projection coverage")
        for floor in report["floors"]:
            req = fc._material_request(requests[floor["id"]], floor, rows)
            components = wb.index(req["components"])
            for shot in req["shots"]:
                key = shot["id"]
                entry, quality = recordings[key]
                visible = raw[key]["visible"]
                by_id = wb.index(visible) if visible else {}
                for v in visible:
                    evidence = finish_surface.observation(v, components[v["id"]], components)
                    v["scope"] = evidence["scope"]
                    for cid, count in v["surface"]["neighbors"].items():
                        require(by_id[cid]["surface"]["neighbors"].get(v["id"]) == count,
                                "asymmetric visible surface contact")
                comparisons = subjects(quality, visible)
                entry.update(visible=visible, targets=comparisons,
                             subject_surfaces_ready=all(finish_surface.reprojected(t, visible)
                                                        for t in quality["targets"]),
                             reproduced=all(x["reproduced"] for x in comparisons))
                contracts[key] = dict(components=fc.detail_inventory(visible, quality["targets"]))
            rendered = material.render(material_tool, req, stage, raw, contracts)
            for key, passes in rendered.items():
                recordings[key][0]["render"] = passes
        shots = [s for r in overview for s in r["shots"]]
        targets = [t for s in shots for t in s["targets"]]
        visible = [v for s in shots for v in s["visible"]]
        for room in overview:
            room["reproduced"] = all(s["reproduced"] for s in room["shots"])
            room["eligible"] = (room["joint_ok"] and not room["unresolved_edges"] and room["reproduced"]
                                and all(s["planned"] and s["subject_surfaces_ready"] for s in room["shots"]))
        summary = dict(rooms=len(overview), original_joint_ok=sum(r["joint_ok"] for r in overview),
                       eligible=sum(r["eligible"] for r in overview), views=len(shots),
                       planned=sum(s["planned"] for s in shots), targets=len(targets),
                       exact=sum(t["expected"] == t["pixels"] for t in targets),
                       reproduced=sum(t["reproduced"] for t in targets),
                       visible_masks=len(visible), near_clipped=sum(v["surface"]["near_clipped"] for v in visible),
                       verified_masks=sum(s["render"]["verified_masks"] for s in shots))
        result = dict(version="material-route-v1", diagnostic_only=True, acceptance_receipts=0,
                      imagegen_calls=0, vision_model_calls=0, report_sha256=wb.sha(data),
                      semantic_tool_sha256=wb.sha(read_file(Path(semantic_tool))),
                      material_tool_sha256=wb.sha(read_file(Path(material_tool))),
                      summary=summary, rooms=overview)
        write(stage/"report.json", result)
        stage.rename(out)
    return result


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("source", "out", "semantic_tool", "material_tool"):
        parser.add_argument(name, type=Path)
    print(json.dumps(inspect(**vars(parser.parse_args()))["summary"], ensure_ascii=False))
