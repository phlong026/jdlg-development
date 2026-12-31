"""Replay frozen visual observations on new surface contracts without inference or acceptance."""
import argparse
from collections import Counter
from copy import deepcopy
import json
from pathlib import Path
import tempfile

import codex_image
import finish_audit as audit
import finish_capture as capture
import finish_control as control
import finish_followup as followup
import finish_local_correct as local
import finish_local_geometry as geometry
import finish_local_offline as offline
import finish_surface as surfaces
from harness import parse, require, write
from order_review import read_file
import whitebox as wb


def _read(path, digest):
    raw = read_file(path)
    require(wb.sha(raw) == digest, "changed replay evidence: " + path.name)
    return raw


def _validate_view(folder, old, prepared, row):
    shot = row["id"]
    for key in ("room", "sequence", "camera", "source", "portal", "parts", "subjects",
                "whitebox_sha256", "label"):
        require(old[key] == row[key], "changed shot " + key + ": " + shot)
    path = Path("contracts")/(shot+".json")
    original = parse(_read(folder/path, old["contract_sha256"]))
    contract = parse(_read(prepared/path, row["contract_sha256"]))
    require(contract.get("version") == "finish-contract-v2" and
            contract["camera"] == row["camera"] and contract["room"] == row["room"] and
            contract["shot"] in (shot, row["room"]) and set(contract["required_ids"]) == set(row["parts"]),
            "inconsistent replay camera or task")
    for key in ("room", "shot", "camera", "required_ids", "boundaries", "counts",
                "style", "consistency", "floor_finish", "finish_ledger"):
        require(original[key] == contract[key], "changed contract " + key + ": " + shot)
    before = wb.index(original["components"])
    after = wb.index(contract["components"])
    require(before.keys() == after.keys(), "changed component inventory")
    size = local._png_header(read_file(folder/(shot+".png")), "original whitebox")
    _, previous = local._view_masks(folder, shot, old, size)
    masks, hashes = local._view_masks(prepared, shot, row, size)
    require(previous == hashes == row.get("mask_sha256"), "changed physical masks")
    for cid, item in after.items():
        # Early contracts did not record occlusion. Existing geometry fields
        # must match exactly; a later contract may add further measurements.
        require(all(item.get(key) == value for key, value in before[cid].items()),
                "changed physical component: " + cid)
        require(item["required"] == (cid in row["parts"]), "changed subject scope")
        if item.get("scope") == "unobservable":
            require(cid not in masks and not item["fraction"], "hidden component has a mask")
            continue
        surface = item.get("surface")
        require(cid in masks and isinstance(surface, dict) and
                sum(surface["parts"].values()) == geometry.mask_pixels(masks[cid]) and
                item["scope"] == surfaces.scope(item["kind"], surface),
                "surface disagrees with frozen mask: " + cid)
    return contract, hashes


def _receipt(folder, row, job_hash, receipt_hash=None):
    shot = row["id"]
    path = folder/(shot+"-receipt.json")
    receipt = parse(_read(path, receipt_hash) if receipt_hash else read_file(path))
    require(receipt["id"] == shot and receipt["job_sha256"] == job_hash and
            receipt["whitebox_sha256"] == row["whitebox_sha256"] and
            receipt["file"] == shot+"-result.png", "wrong historical generation receipt")
    _read(folder/(shot+".json"), job_hash)
    _read(folder/receipt["file"], receipt["output_sha256"])
    codex_image.verify(folder, receipt, receipt)
    return receipt["output_sha256"]


def _history(folder, row):
    shot = row["id"]
    # An interrupted post-edit review must not silently select the old image.
    local_prefix = shot+"-local-corrected"
    local_archive = folder/"partial"/local_prefix
    current = (local_archive.exists() or local_archive.is_symlink() or
               any(folder.glob(local_prefix+"-*.json")))
    prefix = local_prefix if current else shot
    plan_raw = read_file(folder/(prefix+"-followup-plan.json"))
    plan = parse(plan_raw)
    digest = plan["resolved_audit_sha256"]
    record = parse(_read(folder/(prefix+"-resolved-audit.json"), digest))
    archive = folder/"partial"/prefix/"resolution.json"
    require(not archive.parent.is_symlink() and not archive.parent.parent.is_symlink(),
            "linked partial replay archive")
    if current or archive.exists() or archive.is_symlink():
        _read(archive, digest)
    if current:
        _read(local_archive/"followup-plan.json", wb.sha(plan_raw))
        require(record.get("review_scope") == "local-corrected" and
                record.get("base_audit") == prefix+"-audit.json" and
                record.get("image") == prefix+".png" and
                isinstance(record.get("structural_check"), dict),
                "incomplete local correction evidence")
    elif ((folder/(local_prefix+".png")).exists() or
          (folder/(shot+"-local-correction.json")).exists()):
        require(record.get("image") == local_prefix+".png",
                "local correction missing its resolved audit")
    require(record["version"] == "partial-evidence-v1" and
            record["shot"] == plan["shot"] == shot and
            record["decision"] == plan["decision"] in ("pass", "review", "correct") and
            record["contract_sha256"] == plan["contract_sha256"] == row["contract_sha256"] and
            record["whitebox_sha256"] == row["whitebox_sha256"] and
            record["image"] == plan["image"] and record["image_sha256"] == plan["image_sha256"],
            "historical audit or decision does not match its original plan")
    require(record["base_audit"] in (shot+"-audit.json", shot+"-corrected-audit.json",
                                     shot+"-local-corrected-audit.json"), "invalid base audit path")
    base = parse(_read(folder/record["base_audit"], record["base_audit_sha256"]))
    if current:
        require(base.get("label") == "local-corrected" and
                base.get("structural_check") == record["structural_check"],
                "local correction structural checks disagree")
    require(base["version"] == "finish-audit-v1" and all(
        record[k] == base[k] for k in ("shot", "contract_sha256", "whitebox_sha256", "image", "image_sha256")),
        "underlying audit points to different imagery")
    image = record["image"]
    initial = _receipt(folder, row, row["job_sha256"])
    if image == shot+"-result.png":
        require(initial == record["image_sha256"], "incorrect source image")
    else:
        limited = image == shot+"-local-corrected.png"
        require(limited or image == shot+"-corrected.png", "unexpected correction image")
        suffix = "-local-correction.json" if limited else "-correction.json"
        manifest = parse(read_file(folder/(shot+suffix)))
        require(manifest["shot"] == shot and manifest["output_file"] == image and
                manifest["output_sha256"] == record["image_sha256"] and
                manifest["source_image"] == shot+"-result.png" and manifest["source_sha256"] == initial,
                "correction source or output changed")
        if limited:
            require(manifest.get("version") in ("local-supplemental-correction-v1",
                                                "local-supplemental-correction-v2") and
                    manifest["source_whitebox_sha256"] == row["whitebox_sha256"] and
                    manifest["contract_sha256"] == row["contract_sha256"] and
                    manifest["raw_generated_file"] == f"local-corrections/{shot}/{shot}-result.png",
                    "wrong local correction contract")
            generated = _receipt(folder/"local-corrections"/shot, row,
                                 manifest["job_sha256"], manifest["receipt_sha256"])
            require(generated == manifest["raw_generated_sha256"], "local correction raw image changed")
        else:
            _read(folder/(shot+"-audit.json"), manifest["source_audit_sha256"])
            generated = _receipt(folder/"corrections"/shot, row,
                                 manifest["correction_job_sha256"], manifest["correction_receipt_sha256"])
            require(generated == record["image_sha256"], "correction output changed")
    _read(folder/image, record["image_sha256"])
    return record, digest


def _shot(folder, old, prepared, row, tool, stage):
    shot = row["id"]
    contract, hashes = _validate_view(folder, old, prepared, row)
    history, original_digest = _history(folder, old)
    result = audit._validate_reply(deepcopy(history["result"]), contract)
    require(result == history["result"], "replay would alter historical observations")
    projection = audit.projection_check(tool, prepared/(shot+".png"), folder/history["image"])
    decision, violations, gate = audit._blocking(contract, result, projection)
    structural = history.get("structural_check")
    if structural is not None:
        require(isinstance(structural, dict) and type(structural.get("pass")) is bool,
                "invalid historical structural check")
        gate["deterministic_structural_check"] = structural["pass"]
        if not structural["pass"]:
            if decision == "pass":
                decision = "review"
            gate.update(view_compatible=False, full_evidence=False)
            violations.extend(v for v in history.get("violations", [])
                              if v.get("code") == "deterministic_structural_check_failed")
    resolution = dict(version="surface-replay-evidence-v1", replay_only=True, shot=shot,
                      historical_audit_sha256=original_digest, historical_decision=history["decision"],
                      contract_sha256=row["contract_sha256"], whitebox_sha256=row["whitebox_sha256"],
                      image=history["image"], image_sha256=history["image_sha256"],
                      result=result, focused=history.get("focused", []),
                      projection=projection, decision=decision, gate=gate, violations=violations)
    if structural is not None:
        resolution["structural_check"] = structural
    path = stage/(shot+"-resolved-audit.json")
    write(path, resolution)
    plan = followup.build_plan(
        row, contract, resolution, masks={cid: f"masks/{shot}__{cid}.png" for cid in hashes},
        mask_hashes=hashes, resolved_audit_sha256=wb.sha(read_file(path)))
    write(stage/(shot+"-followup-plan.json"), plan)
    observed = wb.index(result["components"], "component_id")
    report = {k: v for k, v in resolution.items() if k not in ("version", "result", "focused")}
    report.update(room=row["room"], label=row["label"], mask_count=len(hashes), camera=row["camera"],
                  components=[dict(c, observation=observed[c["id"]]) for c in contract["components"]],
                  opening_counts=result["opening_counts"], virtual_openings=result["virtual_openings"],
                  followup=plan["summary"])
    return report, (shot, contract, result)


def _summary(shots, ledger):
    components = [c for s in shots for c in s["components"]]
    return dict(
        shots=len(shots), rooms=len({s["room"] for s in shots}),
        mask_count=sum(s["mask_count"] for s in shots),
        historical_decisions=dict(Counter(s["historical_decision"] for s in shots)),
        decisions=dict(Counter(s["decision"] for s in shots)),
        subjects={k: sum(s["gate"]["subjects"][k] for s in shots) for k in ("expected", "matched")},
        view_compatible=sum(s["gate"]["view_compatible"] for s in shots),
        full_evidence=sum(s["gate"]["full_evidence"] for s in shots),
        fragments=sum(c["scope"] == "fragment" for c in components),
        observations=dict(Counter(c["observation"]["status"] for c in components)),
        physical_instances=dict(Counter(item["status"] for item in ledger.values())),
        virtual_openings=dict(Counter(v["status"] for s in shots for v in s["virtual_openings"])),
        redraw_options=sum(s["followup"]["redraw_options"] for s in shots))


def capture_action(shot, item, inventory):
    if (item.get("capture_request") or {}).get("type") != "additional_whitebox_shot":
        return "source"
    if (item.get("surface") and inventory["status"] == "confirmed" and
            any(name != shot for name in inventory["confirmed"])):
        return "check_other_view"
    return "capture"


def _supplements(stage, source, batch, tool, results, ledger):
    """Provide separate geometry evidence. Never revise the main verdict or image."""
    path = source/"report.json"
    joint = parse(_read(path, batch["review_sha256"]))
    actions = []
    for shot, contract, _ in results:
        floor = capture._floor_for(joint, contract["room"])
        plan = parse(read_file(stage/(shot+"-followup-plan.json")))
        for item in plan["items"]:
            cid = item["component_id"]
            action = capture_action(shot, item, ledger[cid])
            entry = dict(shot=shot, component_id=cid, action=action,
                         confirmed_elsewhere=[v for v in ledger[cid]["confirmed"] if v != shot])
            if action == "capture":
                require(capture._safe_token(cid) and Path(floor["obj"]).name == floor["obj"],
                        "invalid supplemental input")
                out = stage/"captures"/shot/cid
                review = capture.execute_capture(item, contract, batch, path, source/floor["obj"],
                                                 tool, out, shot_id=shot)
                entry.update(sufficient=review["sufficient"], directory=out.relative_to(stage).as_posix(),
                             review_sha256=wb.sha(read_file(out/"capture-review.json")))
            actions.append(entry)
    return actions


def replay(folder, digest, prepared, prepared_digest, projection_tool, out,
           capture_source=None, capture_tool=None):
    """Publish only diagnostic files in a new directory, without accepting any image."""
    folder, prepared, out = map(Path, (folder, prepared, out))
    require((capture_source is None) == (capture_tool is None), "supply capture source and tool together")
    roots = [folder, prepared]
    if capture_source is not None:
        roots.append(Path(capture_source))
    require(not out.exists() and not out.is_symlink() and out.parent.is_dir() and
            not any(offline._inside(out, p) for p in roots), "new output outside source trees required")
    before = [offline._tree_snapshot(p) for p in roots]
    old, new = [wb.index([r for r, _ in control.jobs(p, sha)])
                for p, sha in zip(roots, (digest, prepared_digest))]
    require(old.keys() == new.keys(), "different shot sets")
    batches = [parse(read_file(p/"batch.json")) for p in (folder, prepared)]
    require(all(batches[0][k] == batches[1][k] for k in ("review_sha256", "style")),
            "changed floor review or design style")
    with tempfile.TemporaryDirectory(dir=out.parent) as temp:
        stage = Path(temp)/"replay"
        stage.mkdir(mode=0o700)
        rows = [_shot(folder, old[key], prepared, new[key], projection_tool, stage) for key in old]
        shots = [r[0] for r in rows]
        observations = [r[1] for r in rows]
        ledger = surfaces.merge_views(observations)
        supplements = (_supplements(stage, roots[2], batches[1], capture_tool, observations, ledger)
                       if capture_source is not None else [])
        require(before == [offline._tree_snapshot(p) for p in roots], "replay input changed")
        report = dict(
            version="surface-replay-v1", batch_sha256=digest, prepared_sha256=prepared_digest,
            projection_tool_sha256=wb.sha(read_file(Path(projection_tool))),
            policy=dict(historical_visual_observations=True, projection_recomputed=True,
                        replay_only=True, vision_model_calls=0, imagegen_calls=0, acceptance_receipts=0),
            protected_trees=[dict(files=len(s), sha256=geometry.digest_json(s)) for s in before],
            original_trees_unchanged=True, summary=_summary(shots, ledger), shots=shots, ledger=ledger,
            supplements=supplements)
        write(stage/"report.json", report)
        stage.rename(out)
    return report


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("folder", "digest", "prepared", "prepared_digest", "projection_tool", "out"):
        parser.add_argument(name)
    parser.add_argument("--capture-source", type=Path)
    parser.add_argument("--capture-tool", type=Path)
    print(json.dumps(replay(**vars(parser.parse_args()))["summary"], ensure_ascii=False))
