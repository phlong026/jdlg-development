"""Focused verification for clipped or occluded components and their counts."""
from copy import deepcopy
import json
from pathlib import Path
import subprocess
import tempfile

from harness import parse, require, write
import finish_audit as fa
import finish_control as fc
import finish_followup as ff
import finish_local_correct as local_correct
from order_review import read_file
import whitebox as wb


SCHEMA = {
    "type": "object", "additionalProperties": False,
    "required": ["component_id", "present", "fragment_match", "extent", "evidence", "region"],
    "properties": {
        "component_id": {"type": "string"},
        "present": {"type": "string", "enum": ["confirmed", "contradicted", "unknown"]},
        "fragment_match": {"type": "string", "enum": ["yes", "no", "unknown"]},
        "extent": {"type": "string", "enum": ["full", "cropped", "occluded", "cropped_and_occluded", "unknown"]},
        "evidence": {"type": "string"},
        "region": {"type": "array", "minItems": 4, "maxItems": 4, "items": {"type": "number"}},
    },
}


def _unresolved(row):
    return row is None or row["visible"] != "yes" or row["status"] != "matched"


def _targets(contract, result):
    by_id = {row["component_id"]: row for row in result["components"]}
    targets = []
    for component in contract["components"]:
        row = by_id.get(component["id"])
        cropped_tiny_opening = (
            (component.get("partial") or component.get("touches_frame")) and
            component["kind"] in ("door", "window") and component.get("fraction", 1) < .02)
        heavily_occluded = component.get("occluded_fraction", 0) >= .75
        if not _unresolved(row) and not cropped_tiny_opening and not heavily_occluded:
            continue
        box = component.get("box")
        if not (isinstance(box, list) and len(box) == 4 and box[2] > box[0] and box[3] > box[1]):
            continue
        reasons = []
        if row is None or row["visible"] == "unknown":
            reasons.append("main_audit_unknown")
        if row is not None and row["visible"] == "no":
            reasons.append("main_audit_missing")
        if component.get("partial") or component.get("touches_frame"):
            reasons.append("frame_clipped")
        if component.get("occluded_fraction", 0) > 0:
            reasons.append("occluded")
        if component.get("fraction", 1) < .01:
            reasons.append("tiny_visible_fragment")
        if not _unresolved(row) and cropped_tiny_opening:
            reasons.append("matched_tiny_cropped_opening_needs_geometry_check")
        if not _unresolved(row) and heavily_occluded:
            reasons.append("matched_heavy_occlusion_needs_geometry_check")
        targets.append(dict(id=component["id"], kind=component["kind"], box=box,
                            fraction=component.get("fraction", 0.0),
                            occluded_fraction=component.get("occluded_fraction", 0.0),
                            partial=bool(component.get("partial") or component.get("touches_frame")),
                            reasons=reasons))
    return targets


def _nearby(contract, target):
    item = next(c for c in contract["components"] if c["id"] == target["id"])
    if "contacts" in item:
        return item["contacts"][:16]
    tb = target["box"]
    x0, y0, x1, y1 = max(0, tb[0] - 12), max(0, tb[1] - 12), min(100, tb[2] + 12), min(100, tb[3] + 12)
    rows = []
    for component in contract["components"]:
        if component["id"] == target["id"] or not component.get("box"):
            continue
        box = component["box"]
        if box[2] < x0 or box[0] > x1 or box[3] < y0 or box[1] > y1:
            continue
        rows.append(dict(id=component["id"], kind=component["kind"], box=box,
                         finish_id=component.get("finish_id", ""), finish=component.get("finish", ""),
                         fraction=component.get("fraction", 0.0)))
    return rows[:16]


def _focused_prompt(contract, target, base_component, nearby, exact_mask=False):
    same = [x["id"] for x in contract["components"] if x["kind"] == target["kind"]]
    return """你是甲第 Agent 的局部构件证据复核器。两张附件来自同一冻结镜头：第一张是白模局部，第二张是同一取景区域的效果图。洋红矩形框是目标构件在白模中的投影包围框，不是整件物体都必须出现在画面内的范围。若两张图都带半透明洋红染色和实线轮廓，它表示白模实际入镜的目标像素掩膜，第二张图已将同一掩膜按画幅映射到效果图。
以下冻结事实是唯一判定口径：
""" + json.dumps(dict(
        room=contract["room"], shot=contract["shot"], component_id=target["id"], kind=target["kind"],
        finish=base_component.get("finish", ""), finish_id=base_component.get("finish_id", ""),
        box=target["box"], visible_fraction=target["fraction"],
        visible_surface=base_component.get("surface"), scope=base_component.get("scope"),
        occluded_fraction=target.get("occluded_fraction", 0.0), clipped=target["partial"],
        same_kind_expected_count=len(same), same_kind_ids=same, nearby=nearby,
        main_audit_evidence=base_component.get("evidence", ""), exact_mask=exact_mask,
    ), ensure_ascii=False, separators=(",", ":")) + """

判定规则：
0. 若有 visible_surface，仅核对 parts 中的实际可见面。单侧门框不要求对边，柜体端面不要求正面或分缝。nearby 是同画面相邻边，不能据此断言实物相接。确认局部片段不证明完整构件。
1. present=confirmed 仅当效果图洋红区域及紧邻位置出现与白模目标一致的可见片段，位置、材质构造、轮廓延续和构件类型相符。有像素掩膜时优先核对掩膜覆盖区域；只有包围框时按框内白模所示形状判断。掩膜是白模投影范围，并非效果图的像素级精确分割，允许少量透视或渲染偏差。对被裁切或遮挡的片段，只要位置、可见材质构造和延续关系与目标一致，且清单内其他构件不能更好解释该片段，即可 confirmed，不要求完整轮廓都落在掩膜内。门洞核对门框、门套或开放通口片段；窗核对窗框、玻璃或洞口片段；家具家电核对白模所示位置与轮廓的可见部分。
2. 对白模标为被画面边界裁切或被其他物体遮挡的目标，只核对画内可见片段。不得要求看到画外或遮挡后的完整形状，也不得仅因不可见部分无法观察而否认目标存在；但若画内连与目标一致的材质或构造也不存在，不能仅凭白模清单填 confirmed。
3. 若相邻隔断、墙面、柜体使用相近或相同饰面，必须结合各自的 finish_id、finish 描述以及白模中的边界转折、厚度、开口位置和延续关系区分。颜色或木纹相近但构造描述不同（例如平滑门套与竖向格栅隔断）时，以画内可见构造更吻合哪一项为依据。区域被另一清单构件的完整饰面连续覆盖且没有目标构造证据时填 unknown；明确被不相容构造替代时填 contradicted。
4. present=contradicted 只在洋红区域明确缺失目标片段，或被不相容构造替代时使用。局部图仍分不清相邻同材质构件时填 unknown。
5. extent 填画内实际可见范围：full、cropped、occluded、cropped_and_occluded 或 unknown。fragment_match 表示洋红区域内可见片段是否与白模一致。
6. region 使用局部图的归一化坐标 [x0,y0,x1,y1]，范围 0 至 100；没有明确区域填 [0,0,0,0]。evidence 写具体可见轮廓或不能确认的原因。只输出结构化字段。
"""


def _validate_focused(reply, target):
    require(isinstance(reply, dict) and set(reply) == set(SCHEMA["required"]), "wrong focused audit fields")
    require(reply["component_id"] == target["id"], "focused audit answered another component")
    require(reply["present"] in ("confirmed", "contradicted", "unknown") and
            reply["fragment_match"] in ("yes", "no", "unknown") and
            reply["extent"] in ("full", "cropped", "occluded", "cropped_and_occluded", "unknown") and
            isinstance(reply["evidence"], str) and reply["evidence"].strip() and
            isinstance(reply["region"], list) and len(reply["region"]) == 4 and
            all(type(x) in (int, float) and -1 <= x <= 101 for x in reply["region"]),
            "invalid focused audit")
    if reply["present"] == "confirmed":
        require(reply["fragment_match"] == "yes" and reply["extent"] != "unknown",
                "confirmation must identify a matching fragment")
    return reply


def _focused_vision(white_crop, image_crop, prompt, target, codex_bin="codex"):
    white_crop, image_crop = Path(white_crop).resolve(), Path(image_crop).resolve()
    require(white_crop.is_file() and image_crop.is_file(), "missing focused crops")
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        schema, reply_path = root/"schema.json", root/"reply.json"
        write(schema, SCHEMA)
        cmd = [codex_bin, "exec", "--ignore-user-config", "--no-read-memories", "--no-subagents",
               "--skip-git-repo-check", "--ephemeral", "--sandbox", "read-only", "--disable", "shell_tool",
               "--effort", "low", "--verbosity", "low",
               "--output-schema", str(schema), "--json", "-C", tmp, "-o", str(reply_path),
               "-i", str(white_crop), "-i", str(image_crop), "-"]
        proc = subprocess.run(cmd, cwd=tmp, input=prompt.encode(), capture_output=True, timeout=300)
        require(proc.returncode == 0, "focused vision audit failed: " + proc.stderr.decode(errors="replace")[-500:])
        require(reply_path.is_file(), "focused vision audit returned no reply")
        return _validate_focused(parse(read_file(reply_path)), target)


def _count_rows(contract, result):
    partial = {x["id"] for x in contract["components"] if x.get("scope") in ("fragment", "unobservable")}
    kinds = list(contract["counts"])
    for row in contract["components"]:
        if row["kind"] not in kinds:
            kinds.append(row["kind"])
    rows = []
    for kind in kinds:
        components = [row for row in result["components"] if row["kind"] == kind]
        expected = sum(1 for row in contract["components"] if row["kind"] == kind)
        confirmed = sum(row["visible"] == "yes" and row["status"] == "matched" and
                        row["component_id"] not in partial for row in components)
        contradicted = sum(row["status"] == "conflict" or row["visible"] == "no" for row in components)
        unknown = len(components) - confirmed - contradicted
        status = "conflict" if contradicted else ("matched" if confirmed == expected and not unknown else "unknown")
        rows.append(dict(kind=kind, expected=expected, confirmed=confirmed, contradicted=contradicted,
                         unknown=unknown, status=status))
    return rows


def _apply(contract, base_result, focused):
    result = deepcopy(base_result)
    by_id = {row["component_id"]: row for row in result["components"]}
    for component_id, reply in focused.items():
        row = by_id[component_id]
        if row["status"] == "conflict" or row["visible"] == "no":
            row["evidence"] += "｜主审与局部证据需复核，保留原冲突。"
            continue
        if reply["present"] == "confirmed":
            row["visible"], row["status"] = "yes", "matched"
        elif reply["present"] == "contradicted":
            row["visible"], row["status"] = "no", "conflict"
        else:
            row["visible"], row["status"] = "unknown", "unknown"
        row["evidence"] = (row.get("evidence", "") + "｜局部裁切/遮挡复核：" + reply["evidence"] +
                           "（画内可见范围=" + reply["extent"] + "）").strip("｜")
    for opening in result["opening_counts"]:
        kind = opening["kind"]
        if opening["status"] == "conflict":
            continue
        rows = [row for row in result["components"] if row["kind"] == kind]
        limited = {x["id"] for x in contract["components"] if x["kind"] == kind and
                   x.get("scope") in ("fragment", "unobservable")}
        if not any(r["component_id"] in focused for r in rows):
            continue
        expected = fa._opening_expected(contract, kind)
        confirmed = [row["component_id"] for row in rows
                     if row["visible"] == "yes" and row["status"] == "matched"]
        contradicted = [row["component_id"] for row in rows
                        if row["status"] == "conflict" or row["visible"] == "no"]
        unresolved = [row["component_id"] for row in rows if row["component_id"] not in confirmed
                      and row["component_id"] not in contradicted]
        if contradicted:
            opening.update(observed=len(confirmed), status="conflict",
                           evidence="局部复核确认冲突：" + "、".join(contradicted))
        elif len(confirmed) == expected and not unresolved and not limited:
            opening.update(observed=expected, status="matched",
                           evidence="按白模入镜构件逐项核实，共确认 " + str(expected) + " 个：" + "、".join(confirmed))
        else:
            opening.update(observed=-1, status="unknown",
                           evidence="仍有构件无法确认：" + ("、".join(sorted(limited.union(unresolved))) or "数量与白模清单不一致"))
    return result


def _local_manifest(folder, shot):
    path = folder/(shot+"-local-correction.json")
    if not path.exists() and not path.is_symlink():
        return None
    require(path.is_file() and not path.is_symlink(),
            "local correction manifest must be a regular file")
    manifest = parse(read_file(path))
    require(manifest.get("version") in (
        "local-supplemental-correction-v1",
        "local-supplemental-correction-v2") and
            manifest.get("shot") == shot, "local correction manifest mismatch")
    output = manifest.get("output_file")
    require(output == shot+"-local-corrected.png",
            "local correction output name mismatch")
    image = folder/output
    require(image.is_file() and not image.is_symlink(), "local corrected image missing")
    require(wb.sha(read_file(image)) == manifest.get("output_sha256"),
            "local corrected image changed")
    require(isinstance(manifest.get("component_id"), str) and manifest["component_id"],
            "local correction target missing")
    return manifest


def _base_audit(folder, shot):
    local_manifest = _local_manifest(folder, shot)
    if local_manifest:
        name = shot+"-local-corrected-audit.json"
        path = folder/name
        require(path.is_file() and not path.is_symlink(),
                "local correction audit for the corrected image is required")
        audit = parse(read_file(path))
        require(audit.get("version") == "finish-audit-v1" and
                audit.get("shot") == shot and audit.get("label") == "local-corrected",
                "local correction audit identity mismatch")
        require(audit.get("image") == local_manifest["output_file"] and
                audit.get("image_sha256") == local_manifest["output_sha256"],
                "local correction audit does not match manifest")
        image = folder/local_manifest["output_file"]
        require(wb.sha(read_file(image)) == audit["image_sha256"],
                "base audit image changed")
        return audit, image, name, "local-corrected"
    corrected = folder/(shot+"-corrected-audit.json")
    if corrected.exists() or corrected.is_symlink():
        require(corrected.is_file() and not corrected.is_symlink(),
                "corrected audit must be a regular file")
        audit = parse(read_file(corrected))
        base_name = corrected.name
        expected_label = "corrected"
    else:
        base = folder/(shot+"-audit.json")
        audit = parse(read_file(base))
        base_name = base.name
        expected_label = "initial"
    require(audit.get("version") == "finish-audit-v1" and audit.get("shot") == shot and
            audit.get("label") == expected_label, "base audit identity mismatch")
    image_name = audit.get("image")
    require(isinstance(image_name, str) and Path(image_name).name == image_name
            and image_name.endswith(".png") and
            not image_name.casefold().endswith("-local-corrected.png"),
            "base audit has invalid image")
    image = folder/image_name
    require(image.is_file() and not image.is_symlink(), "base audit image missing")
    require(image.is_file() and wb.sha(read_file(image)) == audit["image_sha256"], "base audit image changed")
    return audit, image, base_name, "standard"


def resolve(folder, digest, shot, projection_tool, crop_tool=None, codex_bin="codex"):
    frozen = [(row, job) for row, job in fc.jobs(folder, digest) if row["id"] == shot]
    require(len(frozen) == 1, "shot not in controlled batch")
    row, job = frozen[0]
    contract = parse(read_file(folder/"contracts"/(shot+".json")))
    require(wb.sha(read_file(folder/"contracts"/(shot+".json"))) == row["contract_sha256"], "contract changed")
    base, image, base_name, review_scope = _base_audit(folder, shot)
    if "material_passes" in job:
        require(image == fc.material.validate_enhancement(folder, job), "unprotected material input")
    prefix = shot+("-local-corrected" if review_scope == "local-corrected" else "")
    resolved_path = folder/(prefix+"-resolved-audit.json")
    accepted_path = folder/(prefix+"-resolved-accepted.json")
    require(not resolved_path.exists() and not accepted_path.exists(), "resolved audit already exists")
    targets = _targets(contract, base["result"])
    local_manifest = _local_manifest(folder, shot) if review_scope == "local-corrected" else None
    structural = (local_correct.evaluate_structural_gate(
        folder, digest, shot, local_manifest)
        if local_manifest is not None else None)
    if local_manifest:
        require(local_manifest.get("contract_sha256") == row["contract_sha256"] and
                local_manifest.get("source_whitebox_sha256") == row["whitebox_sha256"],
                "local correction manifest does not match frozen shot")
        component = next((row for row in contract["components"]
                          if row["id"] == local_manifest["component_id"]), None)
        box = (component or {}).get("box")
        require(component is not None and isinstance(box, list) and len(box) == 4 and
                box[2] > box[0] and box[3] > box[1],
                "local correction target lacks a projected review region")
        target = dict(
            id=component["id"], kind=component["kind"], box=box,
            fraction=component.get("fraction", 0.0),
            occluded_fraction=component.get("occluded_fraction", 0.0),
            partial=bool(component.get("partial") or component.get("touches_frame")),
            reasons=["local_correction_target_verification"])
        targets = [target] + [row for row in targets if row["id"] != target["id"]]
    if targets:
        require(crop_tool is not None and Path(crop_tool).resolve().is_file(), "crop tool required")
    partial_root = folder/"partial"
    require(not partial_root.is_symlink(), "linked partial evidence")
    partial_root.mkdir(mode=0o700, exist_ok=True)
    out = partial_root/(shot+("-local-corrected" if review_scope == "local-corrected" else ""))
    require(not out.exists() and not out.is_symlink(), "focused evidence directory already exists")
    out.mkdir(mode=0o700)
    by_id = {x["id"]: x for x in contract["components"]}
    audit_components = {x["component_id"]: x for x in base["result"]["components"]}
    focused = {}
    target_rows = []
    mask_files = {}
    mask_hashes = {}
    for target in targets:
        cid = target["id"]
        white_crop, image_crop = out/(cid+"-white.png"), out/(cid+"-image.png")
        mask = folder/"masks"/(shot+"__"+cid+".png")
        cmd = [
            str(Path(crop_tool).resolve()), "-white", str((folder/(shot+".png")).resolve()),
            "-image", str(image.resolve()), "-box", ",".join(str(x) for x in target["box"]),
            "-white-out", str(white_crop.resolve()), "-image-out", str(image_crop.resolve()),
        ]
        exact_mask = mask.is_file() and not mask.is_symlink()
        if exact_mask:
            cmd.extend(["-mask", str(mask.resolve())])
            mask_files[cid] = str(mask.relative_to(folder))
            mask_hashes[cid] = wb.sha(read_file(mask))
        crop = subprocess.run(cmd, capture_output=True, timeout=120)
        require(crop.returncode == 0, "evidence crop failed: " + crop.stderr.decode(errors="replace")[-300:])
        crop_meta = parse(crop.stdout)
        prompt = _focused_prompt(contract, target, by_id[cid], _nearby(contract, target), exact_mask=exact_mask)
        reply = _focused_vision(white_crop, image_crop, prompt, target, codex_bin)
        focused[cid] = reply
        write(out/(cid+"-focused.json"), dict(component_id=cid, target=target, crop=crop_meta,
                                               white_crop=white_crop.name, image_crop=image_crop.name, reply=reply))
        target_rows.append(dict(component_id=cid, target=target, crop=crop_meta, reply=reply,
                                exact_mask=exact_mask,
                                white_crop=str(white_crop.relative_to(folder)),
                                image_crop=str(image_crop.relative_to(folder))))
    result = _apply(contract, base["result"], focused)
    if local_manifest is not None and structural.get("pass") is not True:
        fa.force_structural_unknown(
            contract, result, local_manifest["component_id"], structural)
    decision, violations, gate = fa._blocking(contract, result, base["projection"])
    if structural is not None:
        gate["deterministic_structural_check"] = structural.get("pass") is True
        if structural.get("pass") is not True:
            gate.update(view_compatible=False, full_evidence=False)
            violations.append(dict(
                code="deterministic_structural_check_failed",
                component_id=local_manifest["component_id"],
                evidence=("确定性构造检查未通过：" +
                          "、".join(structural.get("reasons", []))),
                correction="保留未知，重新规划原镜头或补充几何证据，不签发接受回执。",
                region=local_manifest.get("redraw_option", {}).get(
                    "region", [0, 0, 100, 100]),
                blocking=False))
            if decision == "pass":
                decision = "review"
    resolution = dict(version="partial-evidence-v1", shot=shot, label="resolved",
                      review_scope=review_scope,
                      contract_sha256=row["contract_sha256"], whitebox_sha256=row["whitebox_sha256"],
                      image=image.name, image_sha256=base["image_sha256"], base_audit=base_name,
                      base_audit_sha256=wb.sha(read_file(folder/base_name)),
                      projection=base["projection"], result=result, violations=violations, gate=gate,
                      structural_check=structural,
                      decision=decision, focused=target_rows, component_counts=_count_rows(contract, result))
    write(out/"resolution.json", resolution)
    write(resolved_path, resolution)
    followup = ff.build_plan(row, contract, resolution, masks=mask_files, mask_hashes=mask_hashes,
                             resolved_audit_sha256=wb.sha(read_file(resolved_path)))
    write(out/"followup-plan.json", followup)
    write(folder/(prefix+"-followup-plan.json"), followup)
    accepted = decision == "pass"
    if accepted and review_scope == "local-corrected":
        target_id = local_manifest["component_id"]
        target = next((item for item in result["components"]
                       if item["component_id"] == target_id), None)
        focused_reply = next((row.get("reply") for row in target_rows
                              if row["component_id"] == target_id), None)
        accepted = (target is not None and target["visible"] == "yes" and
                    target["status"] == "matched" and focused_reply is not None and
                    focused_reply.get("present") == "confirmed" and
                    structural.get("pass") is True)
    if accepted:
        write(accepted_path, dict(id=shot, file=image.name, sha256=base["image_sha256"],
                                  audit_sha256=wb.sha(read_file(resolved_path))))
    return resolution
