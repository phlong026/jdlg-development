"""Turn insufficient local image evidence into capture and bounded redraw plans."""
from copy import deepcopy
import math

from harness import require
from finish_surface import OPENINGS


DESIRED_FRACTION = .02
MAX_DESIRED_FRACTION = .06
CONTEXT_PAD = 12.0


def _box(raw):
    return (isinstance(raw, list) and len(raw) == 4 and
            all(type(x) in (int, float) for x in raw) and
            all(math.isfinite(float(x)) for x in raw) and
            raw[2] > raw[0] and raw[3] > raw[1])


def _context(box):
    return [round(max(0, box[0] - CONTEXT_PAD), 4),
            round(max(0, box[1] - CONTEXT_PAD), 4),
            round(min(100, box[2] + CONTEXT_PAD), 4),
            round(min(100, box[3] + CONTEXT_PAD), 4)]


def _overlap(a, b, context):
    x0, y0 = max(context[0], b[0]), max(context[1], b[1])
    x1, y1 = min(context[2], b[2]), min(context[3], b[3])
    if x1 <= x0 or y1 <= y0:
        return 0.0
    return round((x1 - x0) * (y1 - y0), 6)


def _material_tokens(finish_id):
    parts = [part for part in str(finish_id or "").lower().split("_") if part]
    return set(parts[1:]) if len(parts) > 1 else set(parts)


def _discriminators(contract, target, context):
    if "contacts" in target:
        return target["contacts"][:4]
    shared_tokens = _material_tokens(target.get("finish_id", ""))
    rows = []
    for item in contract["components"]:
        if item["id"] == target["id"] or not _box(item.get("box")):
            continue
        overlap = _overlap(target["box"], item["box"], context)
        if overlap <= 0:
            continue
        shared = bool(shared_tokens & _material_tokens(item.get("finish_id", "")))
        same_kind = item["kind"] == target["kind"]
        structural = item["kind"] in {
            "wall", "partition", "column", "door", "window", "cabinet",
            "wardrobe", "counter", "island", "basin", "fridge",
        }
        if not (shared or same_kind or structural):
            continue
        rows.append((not shared, not same_kind, -overlap, item["id"], item))
    rows.sort()
    return [row[-1] for row in rows[:4]]


def _directions(box):
    rows = []
    if box[0] <= 2:
        rows.append("left")
    if box[1] <= 2:
        rows.append("top")
    if box[2] >= 98:
        rows.append("right")
    if box[3] >= 98:
        rows.append("bottom")
    return rows


def _evidence_needs(kind):
    return {
        "door": ["独立门套或门框的可见转折", "门套厚度、侧边或顶部收口", "与相邻同材质隔断、柜体或其他门洞的可辨边界"],
        "window": ["独立窗框、玻璃或洞口边界", "窗框厚度与墙面收口", "与室内开放边界或同材质隔断的可辨边界"],
        "cabinet": ["柜门表面的材质与分缝", "柜体侧边、底边或收口厚度", "与相邻台盆柜、台面、隔断或其他柜体的分界"],
        "wardrobe": ["柜门表面的材质与分缝", "柜体侧边、底边或收口厚度", "与相邻墙面或其他柜体的分界"],
        "fridge": ["独立嵌入式家电面板轮廓", "面板分缝、踢脚或收口", "与相邻柜体或隔墙的分界"],
    }.get(kind, ["目标构件的可见轮廓", "主要饰面与收口构造", "与相邻同类或同材质构件的分界"])


def _redraw_instruction(component, box, discriminators, present, has_mask):
    cid = component["id"]
    finish = component.get("finish", "")
    near = "、".join(row["id"] for row in discriminators) or "相邻构件"
    scope = "白模掩膜内" if has_mask else "白模投影区域内"
    lead = ("仅在补充证据确认白模中的几何存在后，对画面区域 "
            f"{box} 做一次受限局部修正。目标为 {cid}（{component['kind']}），饰面要求为“{finish}”。")
    if component["kind"] == "door":
        action = (f"只补画白模所示画内可见的独立门套或门框片段，使厚度、转折和收口与 {near} "
                  "清楚分界。保持原相机、开口数量和其他构件，不新增门扇、玻璃或画外结构。")
    elif component["kind"] in ("cabinet", "wardrobe"):
        action = (f"只补画目标柜体在{scope}的画内可见部分，补足柜门表面、细窄分缝和收口，"
                  f"并与 {near} 保持清楚分界。不得延伸到画外，不补造被遮挡或不可见部分。")
    elif component["kind"] == "window":
        action = (f"只补画白模所示画内可见的独立窗框、玻璃或洞口片段，保持窗框厚度和收口，"
                  f"并与 {near} 分界。不得新增清单外外窗或画外结构。")
    else:
        action = (f"只补画{scope}实际可见的目标片段，使轮廓、主材和收口与白模及台账相符，"
                  f"并与 {near} 分界。不得根据清单补造画外、遮挡后或缺少证据的部分。")
    guard = ("当前局部结论为 unknown，重绘必须等待补充拍摄或源几何证据确认。" if present == "unknown"
             else "当前局部结论为 contradicted，重绘前仍需补充证据确认冲突原因。")
    return lead + action + guard


def _capture(contract, component, focus, discriminators):
    box = component.get("box")
    kinds = _evidence_needs(component["kind"])
    required_surface = None
    if component.get("surface") and component["kind"] in ("door", "window", "cabinet", "wardrobe", "fridge"):
        required_surface = "opening" if component["kind"] in ("door", "window") else "front"
        kinds = (["能辨认两侧立框，或立框与顶框或窗台的交接"] if required_surface == "opening"
                 else ["从可见正面核实面板与收口"])
    if not _box(box):
        return dict(
            type="source_or_geometry_evidence_check",
            active=True,
            status="proposed_not_executed",
            subject_ids=[component["id"]],
            discriminator_ids=[row["id"] for row in discriminators],
            evidence_needs=kinds,
            reason="目标没有可用的画幅投影区域，无法仅靠局部裁剪补足证据。",
            acceptance_criteria=[
                "补充源图、建筑构造资料或白模几何证据必须先确认目标存在及其空间位置。",
                "确认前不得生成新的效果图或把该构件计入已确认数量。",
            ],
        )
    fraction = max(0.0, float(component.get("fraction", 0.0)))
    goal = fraction if fraction >= MAX_DESIRED_FRACTION else max(
        DESIRED_FRACTION, min(MAX_DESIRED_FRACTION, fraction * 2))
    scale = round(math.sqrt(goal / fraction), 3) if fraction > 0 else None
    directions = _directions(box)
    return dict(
        type="additional_whitebox_shot",
        **({"required_surface": required_surface} if required_surface else {}),
        active=True,
        status="proposed_not_rendered",
        subject_ids=[component["id"]],
        discriminator_ids=[row["id"] for row in discriminators],
        evidence_needs=kinds,
        framing=dict(
            directions=directions,
            direction_meaning="向目标当前贴靠的画幅边收拢视线并把目标移入安全区，不表示直接平移相机。",
            target_box=box,
            safe_margin_percent=10,
            target_fraction_current=round(fraction, 6),
            target_fraction_goal=round(goal, 4),
            minimum_frame_scale=scale,
            require_unclipped=True,
            allow_directional_fallback=True,
            require_visible_boundary_with=[row["id"] for row in discriminators],
        ),
        planner_inputs=dict(
            room=contract["room"], camera=deepcopy(contract["camera"]),
            target_ids=[component["id"]],
            context_ids=[row["id"] for row in discriminators],
        ),
        acceptance_criteria=[
            (f"优先把目标入镜占比提升到 {goal:.1%} 以上并移入 10%–90% 安全区域；"
             "如果受房间、站姿、镜头或角度约束无法完整移入，至少解除一个原始问题边，"
             "并显式记录尚未满足的严格安全区条件，只作为受限几何证据。"),
            "目标可见比例达到 75% 以上，至少有一项能够与相邻构件区分的构造边界清楚可见。",
            "遵守原白模可站立机位、墙体和门洞通行约束，重新规划后必须重新验算，不直接修改现有相机。",
        ],
        reason=(focus or {}).get("reply", {}).get("evidence") or component.get("evidence", "局部证据不足"),
    )


def _redraw(component, focus, discriminators, mask, mask_sha256=None):
    box = component.get("box")
    if component.get("scope") in ("fragment", "unobservable"):
        return None
    if not _box(box) or component["kind"] in ("virtual", "open_boundary"):
        return None
    present = (focus or {}).get("reply", {}).get("present", "unknown")
    return dict(
        option_id="local-edit-" + component["id"],
        status=("blocked_until_capture_confirms_geometry" if present == "unknown"
                else "candidate_after_geometry_confirmation"),
        region=_context(box),
        mask=mask,
        mask_sha256=mask_sha256,
        instruction=_redraw_instruction(component, _context(box), discriminators, present, bool(mask)),
        preserve=[
            "原始相机、透视和画幅边界",
            "区域外全部像素与构图",
            "门窗开口数量、清单内其他构件及其饰面",
            "白模投影位置与实际可见范围",
        ],
        prerequisites=[
            "先完成补充拍摄或源几何证据确认目标确实存在且位置正确",
            "如启用重绘，必须由用户单独授权，不在建议阶段调用 ImageGen",
        ],
        acceptance_checks=[
            ("重绘后按同一掩膜复核，目标必须返回 confirmed。" if mask
             else "重绘后按同一白模投影区域复核，目标必须返回 confirmed。"),
            "构件数量回算与白模控制单一致，仍为 unknown 或 contradicted 时不得接受。",
            "相邻构件保持 matched，且没有新增清单外门窗、柜体或大型构件。",
        ],
    )


def build_plan(row, contract, resolution, masks=None, mask_hashes=None,
               resolved_audit_sha256=None):
    masks = masks or {}
    mask_hashes = mask_hashes or {}
    require(isinstance(contract.get("components"), list) and
            isinstance(resolution.get("result", {}).get("components"), list),
            "followup needs frozen contract and result")
    require(row.get("id") == resolution.get("shot"), "followup shot mismatch")
    result_by_id = {item["component_id"]: item for item in resolution["result"]["components"]}
    violations = {v["component_id"] for v in resolution["result"].get("violations", [])}
    focused = {item["component_id"]: item for item in resolution.get("focused", [])}
    items = []
    for component in contract["components"]:
        result = result_by_id.get(component["id"])
        missing_scope = (component.get("scope") == "unobservable" or
                         (component.get("scope") == "fragment" and
                          (component.get("required") or component["kind"] in OPENINGS)))
        if (not missing_scope and component["id"] not in violations and result
                and result.get("visible") == "yes" and result.get("status") == "matched"):
            continue
        focus = focused.get(component["id"])
        discriminators = []
        if _box(component.get("box")):
            discriminators = _discriminators(contract, component, _context(component["box"]))
        reply = (focus or {}).get("reply")
        present = reply.get("present", "unknown") if reply else "unknown"
        reasons = list((focus or {}).get("target", {}).get("reasons", []))
        if "main_audit_unknown" not in reasons and not reply:
            reasons.append("main_audit_unknown")
        if discriminators:
            reasons.append("projected_surface_contact" if "contacts" in component
                           else "nearby_material_or_structure_overlap")
        impact = ("blocks_full_pass" if resolution.get("decision") != "pass"
                  else "disclosed_unknown_needs_followup")
        items.append(dict(
            component_id=component["id"],
            kind=component["kind"],
            finish_id=component.get("finish_id", ""),
            finish=component.get("finish", ""),
            box=component.get("box"),
            reason_codes=sorted(set(reasons)),
            decision_impact=impact,
            current_review=dict(
                present=present,
                extent=(reply or {}).get("extent", "unknown"),
                evidence=(reply or {}).get("evidence") or (result or {}).get("evidence", ""),
            ),
            recommended_sequence=[
                "request_additional_evidence",
                "confirm_geometry_and_discriminators",
                "optional_authorized_local_redraw",
                "rerun_local_audit_and_count",
            ],
            capture_request=_capture(contract, component, focus, discriminators),
            redraw_option=_redraw(component, focus, discriminators, masks.get(component["id"]),
                                  mask_hashes.get(component["id"])),
        ))
        if component.get("scope") == "fragment":
            items[-1].update(surface=component["surface"], owner_rooms=component["rooms"],
                             recommended_sequence=["check_same_id_in_other_views",
                                                   "request_distinguishing_surface_if_needed"])
            items[-1]["reason_codes"].append("insufficient_visible_surface")
        elif component.get("scope") == "unobservable":
            items[-1]["recommended_sequence"] = ["check_source_geometry", "replan_original_camera"]
    capture_count = sum(bool(item["capture_request"]) for item in items)
    redraw_count = sum(bool(item["redraw_option"]) for item in items)
    plan = dict(
        version="evidence-followup-v1",
        shot=row["id"],
        room=contract["room"],
        label=contract["label"],
        decision=resolution.get("decision"),
        image=resolution.get("image"),
        image_sha256=resolution.get("image_sha256"),
        contract_sha256=resolution.get("contract_sha256"),
        execution=dict(performed=False, imagegen_calls=0, whitebox_render_calls=0),
        summary=dict(
            unresolved_components=len(items),
            capture_requests=capture_count,
            redraw_options=redraw_count,
            automatic_actions=0,
        ),
        items=items,
    )
    if resolved_audit_sha256:
        plan["resolved_audit_sha256"] = resolved_audit_sha256
    return plan
