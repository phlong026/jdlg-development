"""Plan, render and independently review supplementary whitebox evidence shots."""
import math
import subprocess
import tempfile
from pathlib import Path

from harness import parse, require, write
from order_review import read_file
import finish_surface
import whitebox as wb


MIN_UNOCCLUDED = .75
MIN_DISCRIMINATOR_FRACTION = .005
MIN_DISCRIMINATOR_UNOCCLUDED = .50
FRAME_EDGES = ("left", "top", "right", "bottom")


def _check(name, passed, detail):
    return {"name": name, "pass": bool(passed), **detail}


def _camera_pose(camera, original):
    def vectors(value):
        require(isinstance(value, dict), "invalid capture camera")
        eye, look, fov = value.get("Eye"), value.get("Look"), value.get("FOV")
        require(all(isinstance(point, list) and len(point) == 3 and
                    all(type(number) in (int, float) and math.isfinite(number)
                        for number in point)
                    for point in (eye, look)) and
                type(fov) in (int, float) and math.isfinite(fov),
                "invalid capture camera")
        return eye, look, float(fov)

    eye, look, fov = vectors(camera)
    original_eye, original_look, _ = vectors(original)

    def angles(start, end):
        dx, dy, down = end[0]-start[0], end[1]-start[1], start[2]-end[2]
        return (math.atan2(dy, dx),
                math.atan2(down, math.hypot(dx, dy)) * 180 / math.pi)

    yaw, pitch = angles(eye, look)
    original_yaw, _ = angles(original_eye, original_look)
    yaw_delta = abs(math.remainder(yaw-original_yaw, 2*math.pi) * 180 / math.pi)
    within = (1.1 <= eye[2] <= 1.65 and 56 <= fov <= 96 and
              abs(pitch) <= 20.0001 and yaw_delta <= 60.0001)
    return within, dict(pitch_deg=round(pitch, 4), yaw_delta_deg=round(yaw_delta, 4),
                        eye_height=eye[2], fov=fov)


def _safe_token(value):
    return (isinstance(value, str) and 0 < len(value) <= 128 and
            all(ch.isascii() and (ch.isalnum() or ch in "_-") for ch in value))


def _safe_relative(value):
    require(isinstance(value, str) and value and not Path(value).is_absolute(),
            "capture artifact path must be relative")
    path = Path(value)
    require(path.as_posix() == value and ".." not in path.parts,
            "capture artifact path escapes output")
    return path


def _png_size(raw):
    require(len(raw) >= 24 and raw[:8] == b"\x89PNG\r\n\x1a\n" and
            raw[12:16] == b"IHDR", "capture artifact is not PNG")
    return int.from_bytes(raw[16:20], "big"), int.from_bytes(raw[20:24], "big")


def _floor_for(report, room):
    matches = [floor for floor in report.get("floors", []) if room in floor.get("rooms", [])]
    require(len(matches) == 1, "room must belong to exactly one floor")
    return matches[0]


def capture_rooms(floor, room, owners):
    connected = {other for link in floor.get("links", []) if link.get("passage")
                 and link["kind"] in ("door", "virtual") and room in link["rooms"]
                 for other in link["rooms"] if other != room}
    return [room] + sorted(connected.intersection(owners))


def build_capture_request(plan_item, contract, batch, report_path, obj_path,
                          standing_rooms=None, shot_id=None):
    """Build the complete geometry-only request from frozen, hashed evidence."""
    component_id = plan_item.get("component_id")
    request = plan_item.get("capture_request") or {}
    require(_safe_token(component_id), "invalid capture component")
    require(request.get("type") == "additional_whitebox_shot",
            "capture plan does not request a whitebox shot")
    require(request.get("subject_ids") == [component_id],
            "one capture item must target one physical component")
    require(_safe_token(contract.get("room")), "invalid contract room")
    shot_id = contract.get("shot") if shot_id is None else shot_id
    require(_safe_token(shot_id), "invalid contract shot")
    room = contract["room"]
    inputs = request.get("planner_inputs") or {}
    require(inputs.get("room") == room and inputs.get("camera") == contract.get("camera") and
            inputs.get("target_ids") == [component_id],
            "capture plan disagrees with the frozen shot contract")
    framing = request.get("framing") or {}
    current = framing.get("target_fraction_current")
    goal = framing.get("target_fraction_goal")
    require(all(type(value) in (int, float) and 0 <= value <= 1 for value in (current, goal)) and
            current <= goal, "invalid capture target fractions")
    minimum_scale = framing.get("minimum_frame_scale")
    if minimum_scale is None:
        minimum_scale = 1.0 if current <= 0 else max(1.0, math.sqrt(goal/current))
    require(type(minimum_scale) in (int, float) and math.isfinite(minimum_scale) and
            1 <= minimum_scale <= 100, "invalid capture minimum frame scale")
    edges = framing.get("directions", [])
    require(isinstance(edges, list) and len(edges) == len(set(edges)) and
            all(edge in FRAME_EDGES for edge in edges), "invalid capture edge request")

    report_path = Path(report_path)
    obj_path = Path(obj_path)
    report_raw = read_file(report_path)
    obj_raw = read_file(obj_path)
    require(wb.sha(report_raw) == batch.get("review_sha256"),
            "capture report is not the frozen joint review")
    report = parse(report_raw)
    floor = _floor_for(report, room)
    require(_safe_token(floor.get("id")), "invalid floor identifier")
    require(Path(floor.get("obj", "")).name == obj_path.name,
            "capture OBJ does not match the room floor")
    by_id = {row["id"]: row for row in floor.get("components", [])}
    require(len(by_id) == len(floor.get("components", [])), "repeated floor component id")
    target = by_id.get(component_id)
    require(target and target.get("index", 0) > 0, "target missing from floor geometry")
    required_surface = request.get("required_surface")
    if contract.get("version") == "finish-contract-v2":
        require(batch["meshes"][floor["id"]] == wb.sha(obj_raw), "capture mesh changed")
        expected = ("opening" if target["kind"] in finish_surface.OPENINGS else
                    "front" if target["kind"] in finish_surface.PANELS else None)
        require(required_surface == expected, "capture surface requirement changed")
    discriminator_ids = request.get("discriminator_ids", [])
    require(isinstance(discriminator_ids, list) and len(discriminator_ids) <= 7 and
            len(discriminator_ids) == len(set(discriminator_ids)) and
            component_id not in discriminator_ids and
            all(_safe_token(value) for value in discriminator_ids),
            "invalid capture discriminator coverage")
    discriminators = []
    for identifier in discriminator_ids:
        row = by_id.get(identifier)
        require(row and row.get("index", 0) > 0,
                "discriminator missing from floor geometry")
        discriminators.append(dict(id=identifier, index=row["index"]))

    rooms = list(standing_rooms) if standing_rooms is not None else [room]
    if required_surface and standing_rooms is None:
        rooms = capture_rooms(floor, room, target.get("rooms", []))
    require(rooms and len(rooms) == len(set(rooms)) and
            all(_safe_token(value) for value in rooms) and
            all(value in floor.get("rooms", []) for value in rooms) and room in rooms,
            "standing rooms must be unique rooms on the target floor and include the original room")
    return dict(
        id=f"{shot_id}--{component_id}",
        report=str(report_path.resolve()),
        report_sha256=wb.sha(report_raw),
        obj=str(obj_path.resolve()),
        obj_sha256=wb.sha(obj_raw),
        floor=floor["id"],
        original_room=room,
        original_camera=contract["camera"],
        target=dict(id=component_id, index=target["index"],
                    **({"required_surface": required_surface} if required_surface else {})),
        discriminators=discriminators,
        standing_rooms=rooms,
        target_fraction_current=float(current),
        target_fraction_goal=float(goal),
        minimum_frame_scale=float(minimum_scale),
        problem_edges=edges,
    )


def validate_capture(capture, plan_item, request_raw, out):
    """Check every generated artifact before the independent review consumes it."""
    request = parse(request_raw)
    component_id = plan_item["component_id"]
    planned = plan_item["capture_request"]
    expected_ids = [component_id, *planned.get("discriminator_ids", [])]
    require(capture.get("version") == "whitebox-capture-v1",
            "unexpected capture version")
    require(capture.get("component_id") == component_id and
            capture.get("id") == request.get("id") and
            capture.get("request_sha256") == wb.sha(request_raw) and
            capture.get("floor") == request.get("floor") and
            capture.get("report_sha256") == request.get("report_sha256") and
            capture.get("obj_sha256") == request.get("obj_sha256") and
            capture.get("original_room") == request.get("original_room") and
            capture.get("original_camera") == request.get("original_camera") and
            capture.get("effect_imagegen_calls") == 0,
            "capture does not answer the frozen geometry request")
    selected = capture.get("selected")
    require(isinstance(selected, dict) and
            capture.get("camera") == selected.get("camera") and
            capture.get("viewing_room") == selected.get("viewing_room") and
            capture.get("viewing_room") in request.get("standing_rooms", []),
            "capture camera mismatch")
    target = selected.get("target") or {}
    discriminators = selected.get("discriminators") or []
    require(target.get("id") == component_id and
            target.get("index") == request["target"]["index"] and
            [(row.get("id"), row.get("index")) for row in discriminators] ==
            [(row["id"], row["index"]) for row in request.get("discriminators", [])] and
            [row.get("id") for row in discriminators] == expected_ids[1:],
            "capture subject coverage mismatch")

    def artifact(row, expected=None, directory=None):
        require(isinstance(row, dict), "capture artifact missing")
        name = _safe_relative(row.get("file"))
        if expected is not None:
            require(name.as_posix() == expected, "unexpected capture artifact name")
        raw = read_file(directory / name if directory is not None else out / name)
        require(wb.sha(raw) == row.get("sha256"), "capture artifact changed")
        width, height = _png_size(raw)
        require(width > 0 and height > 0, "empty capture PNG")
        return raw

    whitebox = artifact(capture.get("whitebox"), "whitebox.png")
    evidence = artifact(capture.get("evidence"), "evidence.png")
    require(_png_size(whitebox) == _png_size(evidence), "capture image size mismatch")
    masks = capture.get("masks", [])
    require([row.get("id") for row in masks] == expected_ids,
            "capture mask coverage mismatch")
    for identifier, row in zip(expected_ids, masks):
        artifact(row, f"masks/{identifier}.png")
    return capture


def execute_capture(plan_item, contract, batch, report_path, obj_path, tool, out,
                    standing_rooms=None, shot_id=None):
    """Plan, render and locally review one supplementary shot without an image model."""
    out = Path(out)
    require(not out.exists() and not out.is_symlink(), "new capture output required")
    tool = Path(tool)
    require(tool.is_file() and not tool.is_symlink(), "capture planner binary required")
    request = build_capture_request(
        plan_item, contract, batch, report_path, obj_path, standing_rooms=standing_rooms,
        shot_id=shot_id)
    request_raw = wb.encode(request)
    tool_sha256 = wb.sha(read_file(tool))
    out.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=out.parent) as tmp:
        root = Path(tmp)
        request_path = root/"request.json"
        with request_path.open("xb") as stream:
            stream.write(request_raw)
        staged = root/"capture"
        try:
            result = subprocess.run(
                [str(tool.resolve()), "-request", str(request_path), "-out", str(staged)],
                capture_output=True, timeout=120)
        except (OSError, subprocess.TimeoutExpired) as exc:
            raise ValueError("supplementary whitebox planner could not run") from exc
        require(result.returncode == 0,
                "supplementary whitebox planner failed: " +
                result.stderr.decode(errors="replace")[:300])
        capture = parse(read_file(staged/"capture.json"))
        validate_capture(capture, plan_item, request_raw, staged)
        require(wb.sha(read_file(tool)) == tool_sha256,
                "capture planner binary changed during execution")
        with (staged/"capture-request.json").open("xb") as stream:
            stream.write(request_raw)
        review = review_capture(plan_item, capture)
        review["request_sha256"] = wb.sha(request_raw)
        review["capture_tool_sha256"] = tool_sha256
        write(staged/"capture-review.json", review)
        staged.rename(out)
    return review


def review_capture(plan_item, capture):
    require(capture.get("component_id") == plan_item.get("component_id"),
            "capture answered another component")
    request = plan_item["capture_request"]
    require(request.get("type") == "additional_whitebox_shot",
            "capture plan does not request a whitebox shot")
    framing = request["framing"]
    goal = float(framing["target_fraction_goal"])
    current = float(framing["target_fraction_current"])
    problem_edges = list(framing.get("directions", []))
    selected = capture["selected"]
    target = selected["target"]
    fraction = float(target["fraction"])
    unoccluded = float(target["unoccluded"])
    touched = list(target.get("touches_frame") or [])
    resolved = [edge for edge in problem_edges if edge not in touched]
    gain = fraction / current if current > 0 else None
    linear_gain = math.sqrt(gain) if gain is not None else None
    rounded_gain = round(gain, 3) if gain is not None else None
    rounded_linear = round(linear_gain, 3) if linear_gain is not None else None
    if problem_edges:
        improvement = dict(passed=bool(resolved), expected="至少消除一个原始贴边方向",
                           original=problem_edges, touched=touched, resolved=resolved,
                           frame_scale=rounded_gain, linear_scale=rounded_linear)
    else:
        required = framing.get("minimum_frame_scale")
        if required is None:
            required = 1.0 if current <= 0 else max(1.0, math.sqrt(goal/current))
        improved = fraction >= goal if linear_gain is None else linear_gain >= float(required)
        improvement = dict(passed=improved,
                           expected="无原始贴边问题时达到规划的最小线性放大倍数",
                           original=[], touched=touched, resolved=[],
                           frame_scale=rounded_gain, linear_scale=rounded_linear,
                           required_linear_scale=float(required))
    discriminators = selected.get("discriminators") or []
    discriminator_pass = all(
        row.get("visible") and
        float(row.get("fraction", 0)) >= MIN_DISCRIMINATOR_FRACTION and
        float(row.get("unoccluded", 0)) >= MIN_DISCRIMINATOR_UNOCCLUDED
        for row in discriminators
    )
    camera_changed = capture.get("camera") != capture.get("original_camera")
    within_pose, pose_detail = _camera_pose(
        capture.get("camera"), capture.get("original_camera"))
    checks = [
        _check("target_size", fraction >= goal,
               dict(observed=round(fraction, 6), required=goal, current=round(current, 6))),
        _check("target_visible", unoccluded >= MIN_UNOCCLUDED,
               dict(observed=round(unoccluded, 4), required=MIN_UNOCCLUDED)),
        _check("discriminators", discriminator_pass,
               dict(observed=discriminators, required_fraction=MIN_DISCRIMINATOR_FRACTION,
                    required_unoccluded=MIN_DISCRIMINATOR_UNOCCLUDED)),
        _check("bad_edge_improvement", improvement.pop("passed"), improvement),
        _check("camera_changed", camera_changed,
               dict(original=capture.get("original_camera"), selected=capture.get("camera"))),
        _check("pose_constraints", selected.get("standing") is True and within_pose,
               dict(standing=selected.get("standing"),
                    within_lens_and_angle=within_pose,
                    reported_within_lens_and_angle=selected.get("within_lens_and_angle"),
                    **pose_detail)),
    ]
    if request.get("required_surface"):
        surface = target.get("surface") or {}
        kind = plan_item["kind"]
        parts = surface.get("parts") or {}
        valid = (surface.get("near_clipped") is False and bool(parts) and
                 set(parts) <= finish_surface.PARTS and
                 all(type(n) is int and n > 0 for n in parts.values()) and
                 sum(parts.values()) == target.get("pixels") and
                 finish_surface.scope(kind, surface) == "identifiable" and
                 selected.get("accepted", True) is True)
        checks.append(_check("required_surface", valid,
                             dict(required=request["required_surface"], observed=parts)))
    sufficient = all(row["pass"] for row in checks)
    box = target.get("box")
    safe_area = (isinstance(box, list) and len(box) == 4 and
                 box[0] >= 10 and box[1] >= 10 and box[2] <= 90 and box[3] <= 90)
    residual = [edge for edge in touched]
    return dict(
        version="capture-evidence-review-v1",
        component_id=plan_item["component_id"],
        kind=plan_item["kind"],
        sufficient=sufficient,
        status="geometry_evidence_ready" if sufficient else "needs_replan",
        checks=checks,
        target=target,
        discriminators=discriminators,
        selected_camera=capture.get("camera"),
        framing=dict(
            plan_required_unclipped=bool(framing.get("require_unclipped")),
            safe_area_met=safe_area,
            residual_touches=residual,
            policy=("directional_gain_and_visible_boundaries"
                    if framing.get("require_unclipped") and not safe_area
                    else "planned_framing"),
            note=("规划要求完整移入安全区；当前补充镜头未满足该严格条件，"
                  "但已消除至少一个原始问题边并扩大目标入画，只作为受限的几何证据，"
                  "不视为完全重构图通过。"
                  if framing.get("require_unclipped") and not safe_area else ""),
        ),
        supplemental_whitebox=capture.get("whitebox"),
        masks=capture.get("masks", []),
        original_effect_evidence=dict(
            status="unchanged_unknown",
            original=plan_item.get("current_review", {}).get("present", "unknown"),
            reason="补充白模只证明新视角中的几何与构件边界，不向原效果图增加像素证据。",
        ),
        next_action=("await_separate_effect_generation_authorization" if sufficient
                     else "replan_supplementary_whitebox"),
        execution=dict(effect_imagegen_calls=0, original_effect_modified=False),
    )


def load_supplemental_review(folder, plan_item, contract, batch, shot):
    """Reload and recompute one stored supplemental capture and its review."""
    component = plan_item["component_id"]
    base = Path(folder)/"supplemental"/component
    review_path = base/"capture-review.json"
    if not review_path.is_file() or review_path.is_symlink():
        return None
    request_raw = read_file(base/"capture-request.json")
    request = parse(request_raw)
    expected_request = build_capture_request(
        plan_item, contract, batch, request.get("report"), request.get("obj"),
        standing_rooms=request.get("standing_rooms"), shot_id=shot)
    require(request == expected_request,
            "supplemental request no longer matches the frozen shot")
    capture = parse(read_file(base/"capture.json"))
    validate_capture(capture, plan_item, request_raw, base)
    review = parse(read_file(review_path))
    require(review.get("component_id") == component,
            "supplemental review belongs to another component")
    tool_sha = review.get("capture_tool_sha256")
    require(isinstance(tool_sha, str) and len(tool_sha) == 64 and
            all(ch in "0123456789abcdef" for ch in tool_sha),
            "invalid supplemental capture tool digest")
    expected = review_capture(plan_item, capture)
    expected["request_sha256"] = wb.sha(request_raw)
    expected["capture_tool_sha256"] = tool_sha
    require(review == expected, "supplemental review no longer matches capture")
    return review, dict(
        directory=base, request=request, capture=capture, request_sha256=wb.sha(request_raw),
        review_sha256=wb.sha(read_file(review_path)))
