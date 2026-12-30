"""Automatic vision audit and bounded correction for finish-controlled shots."""
from copy import deepcopy
import json
from pathlib import Path
import shutil
import subprocess
import tempfile

from harness import parse, require, write
import codex_image
import finish_control as fc
import finish_surface
import finish_local_correct as local_correct
from order_review import read_file
import whitebox as wb
import whitebox_draw as draw


SCHEMA = {
    "type": "object", "additionalProperties": False,
    "required": ["opening_counts", "virtual_openings", "components", "violations", "summary"],
    "properties": {
        "opening_counts": {"type": "array", "items": {
            "type": "object", "additionalProperties": False,
            "required": ["kind", "expected", "observed", "status", "evidence"],
            "properties": {
                "kind": {"type": "string", "enum": ["window", "door"]},
                "expected": {"type": "integer", "minimum": 0, "maximum": 100},
                "observed": {"type": "integer", "minimum": -1, "maximum": 100},
                "status": {"type": "string", "enum": ["matched", "conflict", "unknown"]},
                "evidence": {"type": "string"},
            },
        }},
        "virtual_openings": {"type": "array", "items": {
            "type": "object", "additionalProperties": False,
            "required": ["component_id", "appearance", "status", "evidence", "region"],
            "properties": {
                "component_id": {"type": "string"},
                "appearance": {"type": "string", "enum": ["interior", "window", "other", "unknown"]},
                "status": {"type": "string", "enum": ["matched", "conflict", "unknown"]},
                "evidence": {"type": "string"},
                "region": {"type": "array", "minItems": 4, "maxItems": 4, "items": {"type": "number"}},
            },
        }},
        "components": {"type": "array", "items": {
            "type": "object", "additionalProperties": False,
            "required": ["component_id", "kind", "visible", "status", "finish", "evidence"],
            "properties": {
                "component_id": {"type": "string"},
                "kind": {"type": "string"},
                "visible": {"type": "string", "enum": ["yes", "no", "unknown"]},
                "status": {"type": "string", "enum": ["matched", "conflict", "unknown"]},
                "finish": {"type": "string"},
                "evidence": {"type": "string"},
            },
        }},
        "violations": {"type": "array", "items": {
            "type": "object", "additionalProperties": False,
            "required": ["code", "component_id", "evidence", "correction", "region"],
            "properties": {
                "code": {"type": "string", "enum": [
                    "phantom_opening", "missing_opening", "misclassified_boundary",
                    "missing_component", "extra_component", "position_drift", "wrong_mount",
                    "finish_mismatch", "projection_drift", "other",
                ]},
                "component_id": {"type": "string"},
                "evidence": {"type": "string"},
                "correction": {"type": "string"},
                "region": {"type": "array", "minItems": 4, "maxItems": 4, "items": {"type": "number"}},
            },
        }},
        "summary": {"type": "string"},
    },
}

ALWAYS_BLOCKING = {"phantom_opening", "missing_opening", "misclassified_boundary",
                   "missing_component", "extra_component", "wrong_mount", "projection_drift"}
MAJOR_FINISH = {"cabinet", "counter", "island", "fridge", "basin", "toilet", "shower",
                "table", "desk", "bed", "bench", "sofa", "wardrobe"}
ARCHITECTURAL_FINISH = {"wall", "partition", "column", "window", "door", "virtual", "open_boundary"}


def _opening_expected(contract, kind):
    expected = contract["counts"].get(kind)
    if expected is None:
        expected = sum(1 for x in contract["components"] if x["kind"] == kind)
    return expected


def _contract_json(contract):
    keys = ("room", "label", "shot", "style", "camera", "required_ids", "components", "boundaries",
            "counts", "finish_ledger", "consistency", "floor_finish", "floor_description")
    data = {k: contract[k] for k in keys}
    if "identifiable_counts" in contract:
        data["identifiable_counts"] = contract["identifiable_counts"]
    data["opening_counts"] = {kind: _opening_expected(contract, kind) for kind in ("window", "door")}
    return json.dumps(data, ensure_ascii=False, separators=(",", ":"))


def _prompt(contract):
    return """你是甲第 Agent 的建筑效果图自动复核器。附图第一张是白模基准，第二张是待复核效果图，二者是同一镜头。
只读图并填写结构化结果，不调用任何工具、不修改文件、不凭房名或想象补全画外内容。
以下冻结语义控制单是唯一判定口径：
""" + _contract_json(contract) + """

判定规则：
1. opening_counts 只核对 window 和 door。expected 取控制单 opening_counts。数量包含局部入镜的物理编号。仅能证明单框边的片段不要求出现整门洞。无法核实全部开口填 observed=-1 且 status=unknown。明确增删才判 conflict。
   有 surface 时按 parts 和真实相邻边 contacts 复核。scope=fragment 只考察可见面和材质延续，不因没有露出正面、分缝、对侧门框而判缺失。片段匹配不证明完整形态，不能凭几何或其他视角替当前效果图确认。
2. virtual_openings 必须覆盖控制单 boundaries 的每个编号。appearance=interior 表示确实作为室内开放空间、通口或连续墙面处理；window 表示被画成外窗、玻璃、窗框、窗台、窗帘、天空或树影；other 表示明显画成别的构造；无法辨认填 unknown。interior 才可 matched，window 必须 conflict。
3. components 必须覆盖控制单 components 的每个编号。visible 填 yes/no/unknown；status 仅在图中能明确判断缺失、位置/依附面错误、数量错误或主要材质违背台账时填 conflict，遮挡或小面积无法确认填 unknown。finish 填看到的主材观感；同一 finish_id 的细微纹理、明暗和品牌差异不算冲突。
4. violations 只报告有明确画面证据的问题。大型固定物、家电、门窗和清单外家具的额外出现必须报告 extra_component；清单内必需主体明显缺失报告 missing_component；开放边界被画成外窗报告 misclassified_boundary；位置或依附面明显偏离报告 position_drift/wrong_mount；主要装修材料与同一 finish_id 明显不符报告 finish_mismatch。小软装、器物和自然光影差异不报。
5. region 使用效果图的归一化坐标 [x0,y0,x1,y1]，0 至 100；没有明确区域填 [0,0,0,0]。correction 写成可直接指导局部重绘的具体动作。
6. summary 用一句中文概括是否可交付及主要依据。不要输出 Markdown 或额外字段。
"""


def _validate_reply(reply, contract):
    require(isinstance(reply, dict) and set(reply) == set(SCHEMA["required"]), "wrong audit fields")
    require(isinstance(reply["summary"], str) and reply["summary"].strip(), "missing audit summary")
    counts = {}
    for row in reply["opening_counts"]:
        require(isinstance(row, dict) and set(row) == {"kind", "expected", "observed", "status", "evidence"}
                and row["kind"] in ("window", "door") and row["kind"] not in counts
                and type(row["expected"]) is int and type(row["observed"]) is int
                and -1 <= row["observed"] <= 100 and row["expected"] >= 0
                and row["status"] in ("matched", "conflict", "unknown")
                and isinstance(row["evidence"], str), "invalid opening audit")
        counts[row["kind"]] = row
    for kind in ("window", "door"):
        expected = _opening_expected(contract, kind)
        if kind not in counts:
            counts[kind] = dict(kind=kind, expected=expected, observed=-1, status="unknown",
                                evidence="自动复核未返回该项")
        else:
            counts[kind]["expected"] = expected
            observed = counts[kind]["observed"]
            partial = contract.get("identifiable_counts", {}).get(kind, expected)
            if observed < 0 or (partial <= observed < expected and counts[kind]["status"] != "conflict"):
                counts[kind].update(status="unknown", observed=-1)
            else:
                counts[kind]["status"] = "matched" if observed == expected else "conflict"
    reply["opening_counts"] = [counts["window"], counts["door"]]
    expected_boundaries = {b["id"] for b in contract["boundaries"]}
    seen = {}
    for row in reply["virtual_openings"]:
        require(isinstance(row, dict) and set(row) == {"component_id", "appearance", "status", "evidence", "region"}
                and row["component_id"] in expected_boundaries and row["component_id"] not in seen
                and row["appearance"] in ("interior", "window", "other", "unknown")
                and row["status"] in ("matched", "conflict", "unknown")
                and isinstance(row["evidence"], str) and isinstance(row["region"], list) and len(row["region"]) == 4
                and all(type(x) in (int, float) and -1 <= x <= 101 for x in row["region"]), "invalid boundary audit")
        row["status"] = {"interior": "matched", "window": "conflict", "other": "conflict",
                         "unknown": "unknown"}[row["appearance"]]
        seen[row["component_id"]] = row
    for b in contract["boundaries"]:
        if b["id"] not in seen:
            seen[b["id"]] = dict(component_id=b["id"], appearance="unknown", status="unknown",
                                 evidence="自动复核未返回该边界", region=[0, 0, 0, 0])
    reply["virtual_openings"] = list(seen.values())
    expected_components = {x["id"]: x for x in contract["components"]}
    seen = {}
    for row in reply["components"]:
        require(isinstance(row, dict) and set(row) == {"component_id", "kind", "visible", "status", "finish", "evidence"}
                and row["component_id"] in expected_components and row["component_id"] not in seen
                and row["visible"] in ("yes", "no", "unknown")
                and row["status"] in ("matched", "conflict", "unknown")
                and isinstance(row["kind"], str) and isinstance(row["finish"], str) and isinstance(row["evidence"], str),
                "invalid component audit")
        seen[row["component_id"]] = row
    for cid, expected in expected_components.items():
        if cid in seen:
            require(seen[cid]["kind"] == expected["kind"], "component kind changed")
            if seen[cid]["visible"] == "no":
                seen[cid]["status"] = "conflict"
            elif seen[cid]["visible"] == "unknown" and seen[cid]["status"] == "matched":
                seen[cid]["status"] = "unknown"
        if cid not in seen:
            seen[cid] = dict(component_id=cid, kind=expected["kind"], visible="unknown", status="unknown",
                             finish="unknown", evidence="自动复核未返回该构件")
    reply["components"] = list(seen.values())
    valid_codes = set(SCHEMA["properties"]["violations"]["items"]["properties"]["code"]["enum"])
    for row in reply["violations"]:
        require(isinstance(row, dict) and set(row) == {"code", "component_id", "evidence", "correction", "region"}
                and row["code"] in valid_codes and isinstance(row["component_id"], str)
                and isinstance(row["evidence"], str) and isinstance(row["correction"], str)
                and isinstance(row["region"], list) and len(row["region"]) == 4
                and all(type(x) in (int, float) and -1 <= x <= 101 for x in row["region"]), "invalid violation")
    return reply


def _vision(folder, white, image, contract, codex_bin="codex"):
    white, image = Path(white).resolve(), Path(image).resolve()
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        schema = root/"schema.json"
        write(schema, SCHEMA)
        reply_path = root/"reply.json"
        cmd = [codex_bin, "exec", "--ignore-user-config", "--no-read-memories", "--no-subagents",
               "--skip-git-repo-check", "--ephemeral", "--sandbox", "read-only", "--disable", "shell_tool",
               "--effort", "low", "--verbosity", "low",
               "--output-schema", str(schema), "--json", "-C", tmp, "-o", str(reply_path),
               "-i", str(white), "-i", str(image), "-"]
        proc = subprocess.run(cmd, cwd=tmp, input=_prompt(contract).encode(), capture_output=True, timeout=300)
        require(proc.returncode == 0, "automatic vision audit failed: " + proc.stderr.decode(errors="replace")[-500:])
        require(reply_path.is_file(), "automatic vision audit returned no reply")
        reply = parse(read_file(reply_path))
    return _validate_reply(reply, contract)


def projection_check(tool, white, image):
    proc = subprocess.run([str(Path(tool).resolve()), "-white", str(white), "-old", str(image), "-new", str(image)],
                          capture_output=True, timeout=120)
    require(proc.returncode == 0, "projection check failed: " + proc.stderr.decode(errors="replace")[-300:])
    result = parse(proc.stdout)
    require(result["samples"] > 0 and all(0 <= result[k] <= 1 for k in ("after", "after_chance", "after_lift")),
            "invalid projection result")
    return result


def _blocking(contract, result, projection):
    by_id = {x["id"]: x for x in contract["components"]}
    shared = set(contract["consistency"]["shared_component_ids"])
    shared_kinds = set(contract["consistency"]["shared_kinds"])
    required = set(contract["required_ids"])
    violations = []
    for v in result["violations"]:
        x = deepcopy(v)
        kind = by_id.get(v["component_id"], {}).get("kind", "")
        if v["code"] in ALWAYS_BLOCKING:
            x["blocking"] = True
        elif v["code"] == "position_drift":
            x["blocking"] = v["component_id"] in required or v["component_id"] in shared
        elif v["code"] == "finish_mismatch":
            x["blocking"] = v["component_id"] in shared or kind in shared_kinds or kind in ARCHITECTURAL_FINISH or (
                v["component_id"] in required and kind in MAJOR_FINISH)
        else:
            x["blocking"] = False
        violations.append(x)
    for row in result["opening_counts"]:
        if row["status"] == "conflict":
            violations.append(dict(code="phantom_opening" if row["observed"] > row["expected"] else "missing_opening",
                                   component_id=row["kind"], evidence=row["evidence"],
                                   correction="恢复语义控制单规定的" + row["kind"] + "数量，不增删其他构件。",
                                   region=[0, 0, 100, 100], blocking=True))
    for row in result["virtual_openings"]:
        if row["status"] == "conflict" or row["appearance"] in ("window", "other"):
            violations.append(dict(code="misclassified_boundary", component_id=row["component_id"],
                                   evidence=row["evidence"],
                                   correction="将该区域恢复为室内开放边界或连续室内空间，移除窗框、玻璃、窗台、窗帘、天空和树影。",
                                   region=row["region"], blocking=True))
    for row in result["components"]:
        if row["status"] != "conflict":
            continue
        if not any(v["component_id"] == row["component_id"] and v["blocking"] for v in violations):
            code = "missing_component" if row["visible"] == "no" else "other"
            violations.append(dict(code=code, component_id=row["component_id"], evidence=row["evidence"],
                                   correction="按白模位置和装修台账恢复或校正该构件。",
                                   region=[0, 0, 100, 100], blocking=code in ALWAYS_BLOCKING))
    aspect_bad = projection.get("aspect_changed") or projection["after"] < 0.62 or projection["after_lift"] < 0.35
    if aspect_bad:
        violations.append(dict(code="projection_drift", component_id="whole-frame",
                               evidence=f"轮廓吻合 {projection['after']:.1%}，机会基线 {projection['after_chance']:.1%}",
                               correction="保持画幅和镜头，严格贴合白模的主要轮廓、墙角、柜体和家具边界。",
                               region=[0, 0, 100, 100], blocking=True))
    blocking = [v for v in violations if v["blocking"]]
    unknown = sum(x["status"] == "unknown" for x in result["components"]) + \
              sum(x["status"] == "unknown" for x in result["virtual_openings"])
    total = len(result["components"]) + len(result["virtual_openings"])
    unknown_ratio = unknown / total if total else 0.0
    scope = finish_surface.assessment(contract, result)
    compatible = (not violations and scope["subjects"]["pass"] and not scope["opening_needs_review"]
                  and unknown_ratio <= .65 and all(x["status"] != "conflict" for x in result["components"]))
    scope["view_compatible"] = compatible
    scope["full_evidence"] = (compatible and not scope["unresolved"] and not unknown
                              and not scope["fragment_ids"] and
                              all(x["status"] == "matched" for x in result["opening_counts"]))
    if blocking:
        decision = "correct"
    elif any(not v["blocking"] for v in violations) or any(
            x["status"] == "conflict" for x in result["components"] + result["virtual_openings"]):
        decision = "review"
    elif not compatible or scope["limited_openings"] or any(
            x["status"] == "unknown" for x in result["opening_counts"]):
        decision = "review"
    else:
        decision = "pass"
    return decision, violations, dict(unknown_ratio=unknown_ratio, blocking=len(blocking),
                                      projection_ok=not aspect_bad, **scope)


def _accepted(folder, row, file_name, audit_name, accepted_name=None):
    accepted_name = accepted_name or (row["id"]+"-accepted.json")
    write(folder/accepted_name, dict(id=row["id"], file=file_name,
          sha256=wb.sha(read_file(folder/file_name)), audit_sha256=wb.sha(read_file(folder/audit_name))))


def force_structural_unknown(contract, result, component_id, structural):
    """Let a failed deterministic construction gate veto visual confirmation."""
    if structural.get("pass") is True:
        return
    target = next(
        (row for row in result.get("components", [])
         if row.get("component_id") == component_id), None)
    require(target is not None, "local correction target missing from audit result")
    if target.get("visible") == "no" or target.get("status") == "conflict":
        return
    target["visible"] = "unknown"
    target["status"] = "unknown"
    target["evidence"] = (
        target.get("evidence", "") +
        "｜确定性构造检查未通过：" + "、".join(structural.get("reasons", []))
    ).strip("｜")
    component = next(
        (row for row in contract.get("components", [])
         if row.get("id") == component_id), None)
    if component is not None:
        for opening in result.get("opening_counts", []):
            if opening.get("kind") == component.get("kind") and opening["status"] != "conflict":
                opening["observed"] = -1
                opening["status"] = "unknown"
                opening["evidence"] = (
                    opening.get("evidence", "") +
                    "｜目标构件的确定性构造检查未通过，数量不能确认"
                ).strip("｜")
                break


def audit_shot(folder, digest, shot, projection_tool, image=None, label="initial", codex_bin="codex"):
    frozen = fc.jobs(folder, digest)
    requests = [(r, j) for r, j in frozen if r["id"] == shot]
    require(len(requests) == 1, "shot not in controlled batch")
    row, job = requests[0]
    contract = parse(read_file(folder/"contracts"/(shot+".json")))
    require(wb.sha(read_file(folder/"contracts"/(shot+".json"))) == row["contract_sha256"], "contract changed")
    if "material_passes" in job:
        protected = fc.material.validate_enhancement(folder, job)
        require(label == "initial" and (image is None or Path(image) == protected),
                "audit requires the protected material composite")
        image = protected
    if image is None:
        image = folder/(shot+"-result.png")
    else:
        image = Path(image)
    require(image.is_file() and not image.is_symlink() and image.parent == folder, "image outside batch")
    image_sha = wb.sha(read_file(image))
    local_manifest_path = folder/(shot+"-local-correction.json")
    local_manifest = None
    if local_manifest_path.exists() or local_manifest_path.is_symlink():
        require(local_manifest_path.is_file() and not local_manifest_path.is_symlink(),
                "local correction manifest must be a regular file")
        local_manifest = parse(read_file(local_manifest_path))
        require(local_manifest.get("version") in (
            "local-supplemental-correction-v1",
            "local-supplemental-correction-v2") and
                local_manifest.get("shot") == shot, "local correction manifest mismatch")
        require(local_manifest.get("output_file") == shot+"-local-corrected.png",
                "local correction manifest output mismatch")
    if label != "local-corrected":
        require(not image.name.casefold().endswith("-local-corrected.png") and
                not (local_manifest is not None and
                     image.name == local_manifest.get("output_file")),
                "local corrected image requires local-corrected label")
    if label == "local-corrected":
        require(local_manifest is not None, "local correction manifest required")
        require(image.name == local_manifest["output_file"] and
                image_sha == local_manifest.get("output_sha256"),
                "local-corrected audit must inspect the images bound by its manifest")
        structural = local_correct.evaluate_structural_gate(
            folder, digest, shot, local_manifest)
    else:
        structural = None
    white = folder/(shot+".png")
    result = _vision(folder, white, image, contract, codex_bin)
    metrics = projection_check(projection_tool, white, image)
    decision, violations, gate = _blocking(contract, result, metrics)
    if structural is not None:
        gate["deterministic_structural_check"] = structural.get("pass") is True
        if structural.get("pass") is not True:
            force_structural_unknown(
                contract, result, local_manifest["component_id"], structural)
            decision, violations, gate = _blocking(contract, result, metrics)
            gate["deterministic_structural_check"] = False
            gate.update(view_compatible=False, full_evidence=False)
            violations.append(dict(
                code="deterministic_structural_check_failed",
                component_id=local_manifest["component_id"],
                evidence=("确定性构造检查未通过：" +
                          "、".join(structural.get("reasons", []))),
                correction="保留未知，重新规划原镜头或补充几何证据，不据此签发接受回执。",
                region=local_manifest.get("redraw_option", {}).get(
                    "region", [0, 0, 100, 100]),
                blocking=False))
            if decision == "pass":
                decision = "review"
    audit = dict(version="finish-audit-v1", shot=shot, label=label, contract_sha256=row["contract_sha256"],
                 whitebox_sha256=row["whitebox_sha256"], image=image.name, image_sha256=image_sha,
                 projection=metrics, result=result, violations=violations, gate=gate,
                 structural_check=structural, decision=decision)
    name = shot+("-audit.json" if label == "initial" else "-"+label+"-audit.json")
    write(folder/name, audit)
    if decision == "pass" and label != "local-corrected":
        _accepted(folder, row, image.name, name)
    return audit


def _correction_prompt(contract, audit):
    violations = [v for v in audit["violations"] if v.get("blocking")]
    details = "\n".join(f"- [{v['code']}] {v['component_id']}：{v['evidence']}。修正动作：{v['correction']}；区域 {v['region']}。"
                        for v in violations)
    return (
        "请只调用一次 Codex 内置 image_gen 图像生成工具，对第二张当前效果图做一次针对性修正。"
        "第一张是唯一几何基准白模，第二张是当前结果。没有授权使用任何第三方服务、API或其他渲染方式。"
        "不要创建子任务、不要用命令行或脚本渲染，不用改工作区或复制图片。生图工具产生文件后仅告知我默认输出文件绝对路径，"
        "失败只回复原因，不重试。\n"
        "必须保持白模的视角、画幅、墙角、门窗位置、柜体轮廓、家具数量和遮挡顺序，只修正以下明确问题；"
        "不得移动镜头、改变构图或新增清单外物件。\n" + details + "\n\n完整语义控制单：\n" + contract["prompt"]
    )


def correct_shot(folder, digest, shot, projection_tool, codex_bin="codex"):
    frozen = fc.jobs(folder, digest)
    requests = [(r, j) for r, j in frozen if r["id"] == shot]
    require(len(requests) == 1, "shot not in controlled batch")
    row, job = requests[0]
    require("material_passes" not in job, "geometry corrections require a new 3D baseline")
    audit_path = folder/(shot+"-audit.json")
    audit = parse(read_file(audit_path))
    require(audit["decision"] == "correct", "only a clear conflict can enter automatic correction")
    contract = parse(read_file(folder/"contracts"/(shot+".json")))
    current = folder/(shot+"-result.png")
    if (folder/(shot+"-corrected.png")).exists():
        current = folder/(shot+"-corrected.png")
    current_data = read_file(current)
    current_sha = wb.sha(current_data)
    corr_root = folder/"corrections"
    if not corr_root.exists():
        corr_root.mkdir(mode=0o700)
    require(not corr_root.is_symlink(), "linked correction folder")
    corr = corr_root/shot
    require(not corr.exists() and not corr.is_symlink(), "correction attempt already exists")
    corr.mkdir(mode=0o700)
    shutil.copyfile(folder/(shot+".png"), corr/(shot+".png"))
    ref_name = shot+"-current.png"
    shutil.copyfile(current, corr/ref_name)
    refs = [dict(file=ref_name, sha256=current_sha)]
    correction_job = dict(id=shot, prompt=_correction_prompt(contract, audit), whitebox=shot+".png",
                          whitebox_sha256=row["whitebox_sha256"], references=refs,
                          contract_sha256=row["contract_sha256"])
    write(corr/(shot+".json"), correction_job)
    job_sha = wb.sha(read_file(corr/(shot+".json")))
    corr_row = dict(id=shot, job_sha256=job_sha, whitebox_sha256=row["whitebox_sha256"])
    receipt = codex_image.generate(corr, corr_row, correction_job, references=refs)
    result = corr/(shot+"-result.png")
    final_name = shot+"-corrected.png"
    require(not (folder/final_name).exists(), "corrected image already present")
    data = read_file(result)
    with (folder/final_name).open("xb") as target:
        target.write(data)
    write(folder/(shot+"-correction.json"), dict(
        shot=shot, source_image=current.name, source_sha256=current_sha, correction_job_sha256=job_sha,
        correction_receipt_sha256=wb.sha(read_file(corr/(shot+"-receipt.json"))),
        output_file=final_name, output_sha256=wb.sha(data), source_audit_sha256=wb.sha(read_file(audit_path))))
    corrected_audit = audit_shot(folder, digest, shot, projection_tool, image=folder/final_name,
                                 label="corrected", codex_bin=codex_bin)
    return corrected_audit


def status(folder, digest):
    rows = []
    for row, _ in fc.jobs(folder, digest):
        key = row["id"]
        audit = parse(read_file(folder/(key+"-audit.json"))) if (folder/(key+"-audit.json")).is_file() else None
        accepted = parse(read_file(folder/(key+"-accepted.json"))) if (folder/(key+"-accepted.json")).is_file() else None
        corrected = parse(read_file(folder/(key+"-corrected-audit.json"))) \
            if (folder/(key+"-corrected-audit.json")).is_file() else None
        resolved = parse(read_file(folder/(key+"-resolved-audit.json"))) \
            if (folder/(key+"-resolved-audit.json")).is_file() else None
        resolved_accepted = parse(read_file(folder/(key+"-resolved-accepted.json"))) \
            if (folder/(key+"-resolved-accepted.json")).is_file() else None
        followup = parse(read_file(folder/(key+"-followup-plan.json"))) \
            if (folder/(key+"-followup-plan.json")).is_file() else None
        local_manifest = parse(read_file(folder/(key+"-local-correction.json"))) \
            if (folder/(key+"-local-correction.json")).is_file() else None
        local_audit = parse(read_file(folder/(key+"-local-corrected-audit.json"))) \
            if (folder/(key+"-local-corrected-audit.json")).is_file() else None
        local_resolved = parse(read_file(folder/(key+"-local-corrected-resolved-audit.json"))) \
            if (folder/(key+"-local-corrected-resolved-audit.json")).is_file() else None
        local_accepted = parse(read_file(folder/(key+"-local-corrected-resolved-accepted.json"))) \
            if (folder/(key+"-local-corrected-resolved-accepted.json")).is_file() else None
        supplemental = []
        for item in (followup or {}).get("items", []):
            if (item.get("capture_request") or {}).get("type") != "additional_whitebox_shot":
                continue
            component = item["component_id"]
            base = folder/"supplemental"/component
            review_path = base/"capture-review.json"
            if review_path.is_file() and not review_path.is_symlink():
                import finish_capture as supplemental_evidence
                review, _ = supplemental_evidence.load_supplemental_review(
                    folder, item, parse(read_file(folder/"contracts"/(key+".json"))),
                    parse(read_file(folder/"batch.json")), key)
                supplemental.append(dict(
                    component_id=component, status=review["status"],
                    sufficient=review["sufficient"]))
            else:
                supplemental.append(dict(
                    component_id=component, status="not_rendered", sufficient=False))
        row = dict(id=key, initial=audit and audit["decision"], corrected=corrected and corrected["decision"],
                         accepted=accepted and accepted["file"], resolved=resolved and resolved["decision"],
                         resolved_accepted=resolved_accepted and resolved_accepted["file"],
                         followup=followup and followup["summary"],
                         supplemental=supplemental)
        if local_manifest:
            target_id = local_manifest.get("component_id")
            target = next((item for item in (local_resolved or {}).get("result", {}).get(
                "components", []) if item["component_id"] == target_id), None)
            row["local_correction"] = dict(
                component_id=target_id,
                image=local_manifest.get("output_file"),
                audit=local_audit and local_audit["decision"],
                resolved=local_resolved and local_resolved["decision"],
                accepted=local_accepted and local_accepted["file"],
                target_visible=target and target["visible"],
                target_status=target and target["status"])
        rows.append(row)
    return rows
