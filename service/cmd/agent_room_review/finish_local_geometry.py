"""Original-view editability, pixel permissions, control maps and structural checks."""
from io import BytesIO
import hashlib
import json
import math

from PIL import Image, ImageChops, ImageFilter

from harness import require


MIN_EDIT_FRACTION = 0.0015
MIN_EDIT_IN_FRAME = 0.88
MIN_EDIT_UNOCCLUDED = 0.60
MIN_INTERNAL_BOUNDARY_PIXELS = 16
BOUNDARY_BAND_RADIUS = 4
STRONG_DIFFERENCE = 10
STRONG_GRADIENT = 20.0
MIN_STRUCTURAL_STRONG_PIXELS = 16
MIN_STRUCTURAL_COHERENT_PIXELS = 12
MIN_STRUCTURAL_GAIN_PIXELS = 6
MIN_NEW_STRUCTURAL_COHERENT_PIXELS = 12
MIN_STRUCTURAL_CAPACITY_PIXELS = MIN_STRUCTURAL_STRONG_PIXELS

TARGET_COLOR = (255, 0, 168)
DISCRIMINATOR_COLORS = (
    (0, 190, 255),
    (255, 210, 0),
    (255, 128, 0),
    (160, 96, 255),
)
BOUNDARY_COLOR = (0, 255, 96)

_NEAREST = getattr(Image, "Resampling", Image).NEAREST
_LANCZOS = getattr(Image, "Resampling", Image).LANCZOS


def digest_bytes(raw):
    return hashlib.sha256(raw).hexdigest()


def digest_json(value):
    raw = json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(",", ":")).encode()
    return digest_bytes(raw)


def _check(name, passed, detail=None):
    return {"name": name, "pass": bool(passed), **(detail or {})}


def binary_mask(image):
    require(isinstance(image, Image.Image) and image.mode in ("1", "L"),
            "mask must be a grayscale image")
    return image.convert("L").point(lambda value: 255 if value > 127 else 0)


def decode_mask(raw, label="mask"):
    require(isinstance(raw, bytes) and raw, label + " is empty")
    try:
        image = Image.open(BytesIO(raw))
        image.load()
    except Exception as exc:
        raise ValueError("invalid " + label + " PNG") from exc
    require(image.mode in ("1", "L"), label + " must be grayscale")
    return binary_mask(image)


def encode_mask(mask):
    binary = binary_mask(mask)
    stream = BytesIO()
    binary.save(stream, format="PNG")
    return stream.getvalue()


def fit_mask(mask, size):
    binary = binary_mask(mask)
    size = tuple(size)
    if binary.size == size:
        return binary.copy()
    return binary.resize(size, _NEAREST)


def _mask_pixels(mask):
    return mask.histogram()[255]


def mask_pixels(mask):
    return _mask_pixels(binary_mask(mask))


def _inner_edge(mask):
    return ImageChops.subtract(mask, mask.filter(ImageFilter.MinFilter(3)))


def mask_metrics(mask):
    binary = binary_mask(mask)
    width, height = binary.size
    pixels = _mask_pixels(binary)
    require(pixels > 0, "mask is empty")
    bbox = binary.getbbox()
    edge = _inner_edge(binary)
    perimeter = _mask_pixels(edge)
    if width > 6 and height > 6:
        internal = _mask_pixels(edge.crop((3, 3, width - 3, height - 3)))
    else:
        internal = perimeter
    touches = []
    if bbox[0] == 0:
        touches.append("left")
    if bbox[1] == 0:
        touches.append("top")
    if bbox[2] == width:
        touches.append("right")
    if bbox[3] == height:
        touches.append("bottom")
    return {
        "width": width,
        "height": height,
        "pixels": pixels,
        "fraction": round(pixels / float(width * height), 8),
        "bbox": list(bbox),
        "bbox_width": bbox[2] - bbox[0],
        "bbox_height": bbox[3] - bbox[1],
        "perimeter_pixels": perimeter,
        "internal_boundary_pixels": internal,
        "touches_frame": touches,
    }


def _original_target_metrics(capture, index):
    try:
        rows = capture["selected"]["planner"]["original"]["targets"]
    except (KeyError, TypeError):
        return None
    if not isinstance(rows, list) or type(index) is not int:
        return None
    matches = [row for row in rows
               if isinstance(row, dict) and row.get("index") == index]
    return matches[0] if len(matches) == 1 else None


def edit_feasibility(shot, component_id, capture, target_mask,
                     discriminator_masks, expected_discriminator_ids=None,
                     surface=None):
    """Block local edits when the original camera lacks usable target evidence."""
    binary_target = binary_mask(target_mask)
    visible = mask_metrics(binary_target)
    selected = (capture or {}).get("selected") or {}
    target = selected.get("target") or (capture or {}).get("target") or {}
    target_index = target.get("index")
    original = _original_target_metrics(capture or {}, target_index)
    numeric = original is not None and all(
        name in original and type(original[name]) in (int, float) and math.isfinite(original[name])
        for name in ("pixels", "fraction", "in_frame", "unoccluded"))
    checks = []
    if surface is not None:
        require(isinstance(surface, dict) and type(surface.get("near_clipped")) is bool,
                "invalid original projection near-plane flag")
        checks.append(_check("target_clear_of_near_plane",
                             not surface["near_clipped"]))
    if not numeric:
        checks.append(_check("original_view_metrics", False,
                             {"required_fields": ["pixels", "fraction", "in_frame", "unoccluded"]}))
    else:
        fraction = float(original["fraction"])
        in_frame = float(original["in_frame"])
        unoccluded = float(original["unoccluded"])
        pixels_value = original.get("pixels")
        same_pixels = (
            type(pixels_value) in (int, float) and
            math.isfinite(float(pixels_value)) and
            float(pixels_value).is_integer() and
            abs(int(pixels_value) - visible["pixels"]) <= 1)
        same_fraction = abs(fraction - visible["fraction"]) <= 1e-6
        ranges_valid = (
            0 <= pixels_value <= visible["width"] * visible["height"] and
            same_pixels and same_fraction and
            0 <= fraction <= 1 and 0 <= in_frame <= 1 and
            0 <= unoccluded <= 1)
        checks.extend([
            _check("original_mask_matches_planner",
                   same_pixels and same_fraction,
                   {"mask_pixels": visible["pixels"], "planner_pixels": original.get("pixels"),
                    "mask_fraction": visible["fraction"], "planner_fraction": fraction}),
            _check("original_view_metric_ranges", ranges_valid,
                   {"pixels": pixels_value, "fraction": fraction,
                    "in_frame": in_frame, "unoccluded": unoccluded}),
            _check("target_fraction", visible["fraction"] >= MIN_EDIT_FRACTION,
                   {"observed": round(visible["fraction"], 8),
                    "planner_fraction": fraction,
                    "required": MIN_EDIT_FRACTION}),
            _check("target_in_frame", in_frame >= MIN_EDIT_IN_FRAME,
                   {"observed": round(in_frame, 6), "required": MIN_EDIT_IN_FRAME}),
            _check("target_unoccluded", unoccluded >= MIN_EDIT_UNOCCLUDED,
                   {"observed": round(unoccluded, 6), "required": MIN_EDIT_UNOCCLUDED}),
        ])
    checks.append(_check(
        "visible_boundary",
        visible["internal_boundary_pixels"] >= MIN_INTERNAL_BOUNDARY_PIXELS,
        {"observed": visible["internal_boundary_pixels"],
         "required": MIN_INTERNAL_BOUNDARY_PIXELS}))
    capacity = _mask_pixels(
        binary_target.filter(ImageFilter.MinFilter(5)).filter(
            ImageFilter.MinFilter(3)))
    checks.append(_check(
        "structural_capacity",
        capacity >= MIN_STRUCTURAL_CAPACITY_PIXELS,
        {"observed": capacity, "required": MIN_STRUCTURAL_CAPACITY_PIXELS}))
    expected = list(expected_discriminator_ids or [])
    missing = [item for item in expected if item not in (discriminator_masks or {})]
    checks.append(_check("discriminator_masks", not missing,
                         {"expected": expected, "missing": missing}))
    discriminator_metrics = {
        item: mask_metrics(mask) for item, mask in (discriminator_masks or {}).items()
    }
    feasible = all(row["pass"] for row in checks)
    reasons = [row["name"] for row in checks if not row["pass"]]
    return {
        "version": "original-view-editability-v1",
        "shot": shot,
        "component_id": component_id,
        "feasible": feasible,
        "status": "original_view_editable" if feasible else "blocked_original_view_insufficient",
        "reasons": reasons,
        "next_action": ("allow_bounded_local_edit" if feasible
                        else "requires_new_camera_shot_or_keep_unknown"),
        "checks": checks,
        "policy": {
            "min_fraction": MIN_EDIT_FRACTION,
            "min_in_frame": MIN_EDIT_IN_FRAME,
            "min_unoccluded": MIN_EDIT_UNOCCLUDED,
            "min_internal_boundary_pixels": MIN_INTERNAL_BOUNDARY_PIXELS,
            "min_structural_capacity_pixels": MIN_STRUCTURAL_CAPACITY_PIXELS,
        },
        "original_view_target": original,
        "visible_mask": visible,
        "structural_capacity_pixels": capacity,
        "discriminators": discriminator_metrics,
    }


def normalized_region_box(width, height, region):
    require(isinstance(region, list) and len(region) == 4 and
            all(type(value) in (int, float) and math.isfinite(value) for value in region) and
            0 <= region[0] < region[2] <= 100 and 0 <= region[1] < region[3] <= 100,
            "invalid redraw region")
    x0, y0, x1, y1 = region
    left = max(0, math.ceil(x0 * width / 100.0 - 0.5))
    right = min(width, math.floor(x1 * width / 100.0 - 0.5) + 1)
    top = max(0, math.ceil(y0 * height / 100.0 - 0.5))
    bottom = min(height, math.floor(y1 * height / 100.0 - 0.5) + 1)
    require(right > left and bottom > top, "redraw region contains no pixels")
    return left, top, right, bottom


def build_edit_permissions(target_mask, discriminator_masks, region,
                           other_masks=None, band_radius=BOUNDARY_BAND_RADIUS):
    """Exclude all other visible instances, even within the candidate band."""
    require(type(band_radius) is int and 0 <= band_radius <= 32,
            "boundary band radius must be between 0 and 32 pixels")
    target = binary_mask(target_mask)
    require(target.getbbox(), "empty target mask")
    width, height = target.size
    protected = Image.new("L", target.size)
    for mask in list((discriminator_masks or {}).values()) + list(other_masks or []):
        require(mask.size == target.size, "component masks must share the original view size")
        protected = ImageChops.lighter(protected, binary_mask(mask))
    require(not ImageChops.multiply(target, protected).getbbox(),
            "target and protected surface masks overlap")
    box = normalized_region_box(width, height, region)
    context = Image.new("L", (width, height), 0)
    context.paste(255, box)
    target_in_context = ImageChops.multiply(target, context)
    require(_mask_pixels(target_in_context) == _mask_pixels(target),
            "redraw region does not cover the target mask")
    target_edge = _inner_edge(target)
    # Grow one step at a time so a thin protected wall cannot be crossed.
    eligible = ImageChops.subtract(context, protected)
    allowed = target_in_context
    for _ in range(band_radius):
        allowed = ImageChops.multiply(allowed.filter(ImageFilter.MaxFilter(3)), eligible)
    boundary_band = ImageChops.subtract(allowed, target)
    return {
        "target_mask": target,
        "target_edge": target_edge,
        "boundary_band": boundary_band,
        "allowed_mask": allowed,
        "protected_mask": protected,
        "region": list(region),
        "pixel_region": list(box),
        "band_radius_pixels": band_radius,
    }


def permission_artifacts(permission):
    names = ("target_mask", "boundary_band", "allowed_mask", "protected_mask")
    blobs = {}
    artifacts = {}
    for name in names:
        image = permission[name]
        raw = encode_mask(image)
        blobs[name] = raw
        artifacts[name] = {
            "sha256": digest_bytes(raw),
            "pixels": _mask_pixels(image),
            "bbox": list(image.getbbox()) if image.getbbox() else None,
        }
    meta = {
        "version": "local-edit-permission-v2",
        "mask_size": list(permission["target_mask"].size),
        "normalized_region": permission["region"],
        "pixel_region": permission["pixel_region"],
        "band_radius_pixels": permission["band_radius_pixels"],
        "allowed_pixels": artifacts["allowed_mask"]["pixels"],
        "boundary_pixels": artifacts["boundary_band"]["pixels"],
        "protected_pixels": artifacts["protected_mask"]["pixels"],
        "artifacts": artifacts,
    }
    return meta, blobs


def _paste_tint(canvas, mask, color, alpha):
    canvas.paste(color + (255,), mask=mask.point(lambda value: alpha if value else 0))


def _paste_outline(canvas, mask, color, alpha=255):
    edge = _inner_edge(mask)
    canvas.paste(color + (255,), mask=edge.point(lambda value: alpha if value else 0))


def render_control_map(whitebox, target_id, target_mask, discriminator_masks, boundary_band):
    """Render one original-camera-aligned mask and boundary control image."""
    require(isinstance(whitebox, Image.Image) and whitebox.mode in ("RGB", "RGBA"),
            "original whitebox must be RGB")
    target = fit_mask(target_mask, whitebox.size)
    discriminators = {
        item: fit_mask(mask, whitebox.size)
        for item, mask in (discriminator_masks or {}).items()
    }
    band = fit_mask(boundary_band, whitebox.size)
    canvas = whitebox.convert("RGBA")
    _paste_tint(canvas, band, BOUNDARY_COLOR, 58)
    for index, (item, mask) in enumerate(discriminators.items()):
        color = DISCRIMINATOR_COLORS[index % len(DISCRIMINATOR_COLORS)]
        _paste_tint(canvas, mask, color, 76)
        _paste_outline(canvas, mask, color)
    _paste_tint(canvas, target, TARGET_COLOR, 82)
    _paste_outline(canvas, target, TARGET_COLOR)
    _paste_outline(canvas, band, BOUNDARY_COLOR, 190)
    output = canvas.convert("RGB")
    stream = BytesIO()
    output.save(stream, format="PNG")
    raw = stream.getvalue()
    legend = [{
        "role": "target", "component_id": target_id, "rgb": list(TARGET_COLOR),
        "pixels": _mask_pixels(target), "mask_sha256": digest_bytes(encode_mask(target)),
    }]
    for index, (item, mask) in enumerate(discriminators.items()):
        legend.append({
            "role": "discriminator", "component_id": item,
            "rgb": list(DISCRIMINATOR_COLORS[index % len(DISCRIMINATOR_COLORS)]),
            "pixels": _mask_pixels(mask), "mask_sha256": digest_bytes(encode_mask(mask)),
        })
    legend.append({
        "role": "boundary_band", "rgb": list(BOUNDARY_COLOR),
        "pixels": _mask_pixels(band), "mask_sha256": digest_bytes(encode_mask(band)),
    })
    return raw, {
        "version": "original-camera-control-map-v1",
        "whitebox_size": list(whitebox.size),
        "output_sha256": digest_bytes(raw),
        "legend": legend,
    }


def _largest_connected(points):
    remaining = set(points)
    largest = 0
    while remaining:
        start = remaining.pop()
        stack, size = [start], 1
        while stack:
            x, y = stack.pop()
            for dx in (-1, 0, 1):
                for dy in (-1, 0, 1):
                    if not (dx or dy):
                        continue
                    neighbour = (x + dx, y + dy)
                    if neighbour in remaining:
                        remaining.remove(neighbour)
                        stack.append(neighbour)
                        size += 1
        largest = max(largest, size)
    return largest


def _edge_masks(gray, mask):
    binary = binary_mask(mask)
    # A gradient centre must have its complete 3x3 neighbourhood inside the
    # evaluated region. Otherwise the edge of the mask itself looks like a
    # newly painted construction line.
    centres = binary.filter(ImageFilter.MinFilter(3))
    bbox = centres.getbbox()
    if not bbox:
        empty = Image.new("L", gray.size, 0)
        return empty, empty, [], [], 0, 0, 0
    pixels = gray.load()
    mask_pixels = centres.load()
    width, height = gray.size
    left, top = max(2, bbox[0]), max(2, bbox[1])
    right, bottom = min(width - 2, bbox[2]), min(height - 2, bbox[3])
    strong = set()
    values = []
    for y in range(top, bottom):
        for x in range(left, right):
            if not mask_pixels[x, y]:
                continue
            gx = ((pixels[x + 1, y - 1] + 2 * pixels[x + 1, y] + pixels[x + 1, y + 1]) -
                  (pixels[x - 1, y - 1] + 2 * pixels[x - 1, y] + pixels[x - 1, y + 1]))
            gy = ((pixels[x - 1, y + 1] + 2 * pixels[x, y + 1] + pixels[x + 1, y + 1]) -
                  (pixels[x - 1, y - 1] + 2 * pixels[x, y - 1] + pixels[x + 1, y - 1]))
            magnitude = math.hypot(gx, gy) / 4.0
            values.append(magnitude)
            if magnitude >= STRONG_GRADIENT:
                strong.add((x, y))
    coherent_pixels = set()
    for x, y in strong:
        neighbors = sum(
            (x + dx, y + dy) in strong
            for dx in (-1, 0, 1) for dy in (-1, 0, 1) if dx or dy)
        if neighbors >= 2:
            coherent_pixels.add((x, y))
    ordered = sorted(values)
    strong_image = Image.new("L", gray.size, 0)
    coherent_image = Image.new("L", gray.size, 0)
    strong_load = strong_image.load()
    coherent_load = coherent_image.load()
    for x, y in strong:
        strong_load[x, y] = 255
    for x, y in coherent_pixels:
        coherent_load[x, y] = 255
    largest = _largest_connected(coherent_pixels)
    return (strong_image, coherent_image, values, ordered,
            len(strong), len(coherent_pixels), largest)


def _edge_stats_from_parts(
        values, ordered, strong_pixels, coherent_pixels,
        largest_coherent_component):
    return {
        "pixels": len(values),
        "strong_pixels": strong_pixels,
        "coherent_pixels": coherent_pixels,
        "largest_coherent_component_pixels": largest_coherent_component,
        "mean_gradient": round(sum(values) / len(values), 4) if values else 0.0,
        "p95_gradient": round(ordered[int(.95 * (len(ordered) - 1))], 4) if ordered else 0.0,
        "max_gradient": round(ordered[-1], 4) if ordered else 0.0,
    }


def _edge_stats(gray, mask):
    (_, _, values, ordered, strong_count, coherent_count,
     largest_component) = _edge_masks(gray, mask)
    return _edge_stats_from_parts(
        values, ordered, strong_count, coherent_count, largest_component)


def _largest_component_in_mask(mask):
    image = binary_mask(mask)
    bbox = image.getbbox()
    if not bbox:
        return 0
    remaining = {
        (x, y)
        for y in range(bbox[1], bbox[3])
        for x in range(bbox[0], bbox[2])
        if image.getpixel((x, y))
    }
    return _largest_connected(remaining)


def _changed_mask(first, second, threshold):
    diff = ImageChops.difference(first, second)
    red, green, blue = diff.split()
    maximum = ImageChops.lighter(ImageChops.lighter(red, green), blue)
    return maximum.point(lambda value: 255 if value >= threshold else 0)


def changed_mask(first, second, threshold=1):
    return _changed_mask(first, second, threshold)


def whitebox_scale_probe(whitebox, target_mask, output_size):
    """Use identical before/after reference images to isolate scale sensitivity."""
    require(whitebox.size == target_mask.size,
            "reference and projection mask sizes differ")
    rows = []
    boundary = Image.new("L", whitebox.size)
    sizes = (whitebox.size, tuple(output_size), (whitebox.width * 2, whitebox.height * 2))
    for size in dict.fromkeys(sizes):
        reference = whitebox.resize(size, _LANCZOS)
        native_core = fit_mask(target_mask, size).filter(ImageFilter.MinFilter(5))
        if not native_core.getbbox():
            native_core = fit_mask(target_mask, size)
        native = _edge_stats(reference.convert("L"), native_core)
        gate = structural_check(reference, reference, reference,
                                target_mask, target_mask, boundary)
        projected = gate["target_core"]["after"]
        rows.append(dict(
            size=list(size),
            native_largest_pixels=native["largest_coherent_component_pixels"],
            projection_largest_pixels=projected["largest_coherent_component_pixels"],
            unchanged_edit_pass=gate["pass"]))
    return rows


def approved_composite(source, generated, allowed_mask):
    """Mask before interpolation and enforce exact output permissions afterwards."""
    require(generated.width * source.height == generated.height * source.width,
            "generated local edit changed aspect ratio")
    allowed = fit_mask(allowed_mask, source.size)
    if generated.size != source.size:
        # Pillow resizes RGBA with premultiplied alpha. Raw pixels on a
        # neighbor must not contribute to a filtered pixel on the target.
        masked = generated.copy()
        masked.putalpha(fit_mask(allowed_mask, generated.size))
        masked = masked.resize(source.size, _LANCZOS)
        covered = masked.getchannel("A").point(lambda v: 255 if v else 0)
        allowed = ImageChops.multiply(allowed, covered)
        generated = masked.convert("RGB")
    return Image.composite(generated, source, allowed)


def structural_check(source, generated, final, allowed_mask, target_mask, boundary_mask):
    """Measure geometry on the camera grid and permissions on every output pixel."""
    require(isinstance(source, Image.Image) and source.mode == "RGB" and
            isinstance(final, Image.Image) and final.mode == "RGB" and
            isinstance(generated, Image.Image) and generated.mode == "RGB",
            "structural check requires RGB images")
    require(source.size == final.size, "source and final size mismatch")
    target = binary_mask(target_mask)
    boundary = binary_mask(boundary_mask)
    require(allowed_mask.size == target.size == boundary.size and target.getbbox(),
            "invalid projection mask sizes or empty target")
    require(not ImageChops.multiply(target, boundary).getbbox() and
            not ImageChops.difference(binary_mask(allowed_mask),
                                      ImageChops.lighter(target, boundary)).getbbox(),
            "inconsistent edit permission masks")
    require(source.width * target.height == source.height * target.width,
            "source and projection aspect ratios differ")
    approved = approved_composite(source, generated, allowed_mask)
    allowed = fit_mask(allowed_mask, source.size)

    changed = _changed_mask(source, final, 1)
    strong_changed = _changed_mask(source, final, STRONG_DIFFERENCE)
    outside = ImageChops.multiply(changed, ImageChops.invert(allowed))
    inside = ImageChops.multiply(changed, allowed)
    strong_inside = ImageChops.multiply(strong_changed, allowed)
    raw_changed = _changed_mask(source, generated.resize(source.size, _LANCZOS), 1)
    raw_outside = ImageChops.multiply(raw_changed, ImageChops.invert(allowed))

    core = target.filter(ImageFilter.MinFilter(5))
    core_fallback = _mask_pixels(core) == 0
    if core_fallback:
        core = target
    # Resampling the mask to arbitrary output sizes changes the physical
    # width of a Sobel step, the erosion and connected-component thresholds.
    before_gray = source.convert("L").resize(target.size, _LANCZOS)
    generated_gray = approved.convert("L").resize(target.size, _LANCZOS)
    (_, before_coherent, before_values, before_ordered,
     before_strong_count, before_coherent_count,
     before_largest_component) = _edge_masks(before_gray, core)
    (_, after_coherent, after_values, after_ordered,
     after_strong_count, after_coherent_count,
     after_largest_component) = _edge_masks(generated_gray, core)
    target_before = _edge_stats_from_parts(
        before_values, before_ordered,
        before_strong_count, before_coherent_count,
        before_largest_component)
    target_after = _edge_stats_from_parts(
        after_values, after_ordered,
        after_strong_count, after_coherent_count,
        after_largest_component)
    # Pixels already coherent next to an old edge are not evidence of a new
    # construction line; exclude one pixel of dilation around the old support.
    old_support = before_coherent.filter(ImageFilter.MaxFilter(3))
    new_coherent = ImageChops.subtract(after_coherent, old_support)
    new_coherent_pixels = _mask_pixels(new_coherent)
    new_largest_component = _largest_component_in_mask(new_coherent)
    boundary_before = _edge_stats(before_gray, boundary)
    boundary_after = _edge_stats(generated_gray, boundary)
    target_gain = target_after["coherent_pixels"] - target_before["coherent_pixels"]
    boundary_gain = boundary_after["coherent_pixels"] - boundary_before["coherent_pixels"]

    target_pass = (not core_fallback and
                   target_after["strong_pixels"] >= MIN_STRUCTURAL_STRONG_PIXELS and
                   target_after["coherent_pixels"] >= MIN_STRUCTURAL_COHERENT_PIXELS and
                   target_after["largest_coherent_component_pixels"] >=
                   MIN_STRUCTURAL_COHERENT_PIXELS and
                   target_gain >= MIN_STRUCTURAL_GAIN_PIXELS and
                   new_coherent_pixels >= MIN_STRUCTURAL_GAIN_PIXELS and
                   new_largest_component >=
                   MIN_NEW_STRUCTURAL_COHERENT_PIXELS)
    checks = [
        _check("native_projection_resolution",
               min(source.width, generated.width) >= target.width),
        _check("final_matches_approved_raw_edit",
               ImageChops.difference(final, approved).getbbox() is None),
        _check("final_unchanged_outside_allowed",
               _mask_pixels(outside) == 0,
               {"observed": _mask_pixels(outside), "required": 0}),
        _check("final_changed_inside_allowed",
               _mask_pixels(inside) > 0 and _mask_pixels(strong_inside) > 0,
               {"changed_pixels": _mask_pixels(inside),
                "strong_changed_pixels": _mask_pixels(strong_inside)}),
        _check("new_structural_edge_support", target_pass,
               {"target_core": target_pass}),
    ]
    reasons = [row["name"] for row in checks if not row["pass"]]
    passed = not reasons
    return {
        "version": "local-structural-check-v2",
        "projection_size": list(target.size),
        "output_size": list(source.size),
        "pass": passed,
        "status": ("structural_evidence_present" if passed
                   else "insufficient_structural_evidence"),
        "reasons": reasons,
        "checks": checks,
        "permission": {
            "allowed_pixels": _mask_pixels(allowed),
            "changed_inside_allowed_pixels": _mask_pixels(inside),
            "strong_changed_inside_allowed_pixels": _mask_pixels(strong_inside),
            "outside_allowed_changed_pixels": _mask_pixels(outside),
            "raw_outside_allowed_changed_pixels": _mask_pixels(raw_outside),
        },
        "target_core": {
            "pixels": _mask_pixels(core),
            "fallback_to_full_mask": core_fallback,
            "before": target_before,
            "after": target_after,
            "coherent_gain": target_gain,
            "new_coherent_pixels": new_coherent_pixels,
            "new_largest_coherent_component_pixels": new_largest_component,
            "pass": target_pass,
        },
        "boundary_band": {
            "pixels": _mask_pixels(boundary),
            "before": boundary_before,
            "after": boundary_after,
            "coherent_gain": boundary_gain,
            "permission_only": True,
        },
        "policy": {
            "strong_difference": STRONG_DIFFERENCE,
            "strong_gradient": STRONG_GRADIENT,
            "min_strong_pixels": MIN_STRUCTURAL_STRONG_PIXELS,
            "min_coherent_pixels": MIN_STRUCTURAL_COHERENT_PIXELS,
            "min_coherent_gain_pixels": MIN_STRUCTURAL_GAIN_PIXELS,
            "min_new_coherent_pixels": MIN_STRUCTURAL_GAIN_PIXELS,
            "min_new_coherent_component_pixels":
                MIN_NEW_STRUCTURAL_COHERENT_PIXELS,
        },
    }
