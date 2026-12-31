"""Offline world-space passes and bounded detail transfer for finish jobs."""
from io import BytesIO
from pathlib import Path
import subprocess
import tempfile

from PIL import Image, ImageChops, ImageDraw, ImageFilter

from harness import parse, require
from order_review import read_file
import whitebox as wb


PASSES = ("base", "depth", "normal", "material", "instance", "detail")
SIZE = (wb.POLICY["width"], wb.POLICY["height"])
# Never broaden this allowlist from a free-form model reply.
DETAIL_KINDS = {"sofa", "chair", "bed", "bench", "table", "desk", "cabinet", "wardrobe",
                "island", "counter", "basin"}


def select_ids(ids, allowed):
    table = [0] * 65536
    for k in allowed:
        require(type(k) is int and 0 < k < 65536, "invalid physical index")
        table[k] = 255
    return ids.convert("I").point(table, "L")


def detail_mask(ids, materials, normals, depth, allowed):
    """Protect seams and silhouettes, including self-occlusion inside one ID."""
    keep = select_ids(ids, allowed)
    if not keep.getbbox():
        return keep
    # Compare both bytes so two physical IDs with identical low bytes stay distinct.
    for channel in (ids, materials):
        wide = channel.convert("I")
        for shift in (0, 8):
            table = [(i >> shift) & 255 for i in range(65536)]
            keep = _smooth_part(keep, wide.point(table, "L"), 0)
    # Split millimetre depth into overlapping low/high bits to cover the full 16-bit range.
    wide = depth.convert("I")
    for shift in (6, 8):
        layer = wide.point([(i >> shift) & 255 for i in range(65536)], "L")
        keep = _smooth_part(keep, layer, 1)
    for layer in normals.convert("RGB").split():
        keep = _smooth_part(keep, layer, 12)
    ImageDraw.Draw(keep).rectangle((0, 0, ids.width - 1, ids.height - 1), outline=0)
    return keep.filter(ImageFilter.MinFilter(5))


def _smooth_part(keep, layer, limit):
    delta = ImageChops.subtract(layer.filter(ImageFilter.MaxFilter(3)),
                                layer.filter(ImageFilter.MinFilter(3)))
    return ImageChops.multiply(keep, delta.point(lambda n: 255 if n <= limit else 0))


def enhance(base, candidate, allowed):
    """Transfer only fine luminance detail, not geometry, colors or a new layout."""
    require(allowed.size == base.size and allowed.mode == "L" and
            candidate.width * base.height == candidate.height * base.width, "unaligned detail layers")
    # Keep both sides of the filter inside the authorized surface. An external
    # feature must not turn into an internal line during resampling.
    source_mask = allowed.resize(candidate.size, Image.Resampling.NEAREST)
    signal = ImageChops.multiply(candidate.convert("L"), source_mask).resize(base.size, Image.Resampling.BOX)
    detail = ImageChops.subtract(signal, signal.filter(ImageFilter.BoxBlur(2)), offset=128)
    detail = detail.point(lambda p: max(116, min(140, p)))
    detail = Image.composite(detail, Image.new("L", base.size, 128), allowed.filter(ImageFilter.MinFilter(7)))
    return Image.merge("RGB", tuple(ImageChops.add(ch, detail, offset=-128)
                                    for ch in base.convert("RGB").split()))


def verify(folder, job):
    passes = job["material_passes"]
    require(set(passes) == set(PASSES), "missing render channel")
    for name, binding in passes.items():
        expected = job["id"] + "__" + name + ".png"
        require(binding["file"] == expected and
                wb.sha(read_file(folder/expected)) == binding["sha256"], "render channel changed")


def _read_png(path, size=SIZE):
    raw = read_file(path)
    with Image.open(BytesIO(raw)) as im:
        require(im.format == "PNG" and (size is None or im.size == size), "unexpected render size or format")
        return im.copy()


def render(tool, request, out, raw, contracts):
    """Compare all visible instance masks and bind every output, in one fresh staging tree."""
    metadata = {}
    with tempfile.TemporaryDirectory(dir=out) as tmp:
        proc = subprocess.run([str(Path(tool).resolve()), "-out-dir", tmp], input=wb.encode(request),
                              capture_output=True, timeout=180)
        require(proc.returncode == 0, "material renderer failed: " + proc.stderr.decode(errors="replace")[:300])
        results = parse(proc.stdout)
        require([r["id"] for r in results] == [s["id"] for s in request["shots"]], "missing rendered view")
        for result in results:
            key = result["id"]
            for name in PASSES[:-1]:
                file = key+"__"+name+".png"
                require(not (out/file).exists(), "duplicate render")
                (Path(tmp)/file).rename(out/file)
            metadata[key] = _check_frame(out, result, raw[key], contracts[key])
    return metadata


def _check_frame(folder, meta, raw, contract):
    key = meta["id"]
    channels = {s: _read_png(folder/(key+"__"+s+".png")) for s in PASSES[:-1]}
    ids = channels["instance"]
    require(all(channels[s].mode in ("I", "I;16") for s in ("instance", "depth", "material"))
            and meta["depth_unit"] == "mm" and meta["normal_space"] == "world_xyz_viewer_facing",
            "unrecognized material channels")
    nonzero = [0] + [255] * 65535
    foreground = ids.convert("I").point(nonzero, "L")
    require(meta["background_pixels"] == foreground.histogram()[0], "background mismatch")
    for layer in ("depth", "material"):
        coverage = channels[layer].convert("I").point(nonzero, "L")
        require(coverage.tobytes() == foreground.tobytes(), "channel coverage mismatch")
    normal = channels["normal"].convert("RGB")
    require(normal.convert("L").point(lambda n: 255 if n else 0).tobytes() == foreground.tobytes(),
            "normal coverage mismatch")
    approved = {item["id"] for item in contract["components"]
                if item["scope"] == "identifiable" and item["kind"] in DETAIL_KINDS}
    indices = set()
    for v in raw["visible"]:
        source = _read_png(folder/"masks"/(key+"__"+v["id"]+".png"))
        mask = select_ids(ids, {v["index"]})
        require(source.convert("L").tobytes() == mask.tobytes() and
                mask.histogram()[255] == v["pixels"], "instance differs from semantic mask")
        if v["id"] in approved:
            indices.add(v["index"])
    detail = detail_mask(ids, channels["material"], normal, channels["depth"], indices)
    detail.save(folder/(key+"__detail.png"))
    bindings = {}
    for name in PASSES:
        file = key+"__"+name+".png"
        bindings[name] = dict(file=file, sha256=wb.sha(read_file(folder/file)))
    return dict(meta, passes=bindings, eligible_pixels=detail.histogram()[255],
                eligible_instances=sorted(indices), verified_masks=len(raw["visible"]))


def compose(folder, job, receipt):
    verify(folder, job)
    key = job["id"]
    source = folder/(key+"-result.png")
    require(receipt["id"] == key and receipt["file"] == source.name and
            receipt.get("job_sha256") == wb.sha(read_file(folder/(key+".json"))) and
            receipt.get("whitebox_sha256") == job["whitebox_sha256"] and
            receipt.get("references") == job.get("references") ==
            [job["material_passes"][name] for name in ("base", "detail")] and
            receipt["output_sha256"] == wb.sha(read_file(source)), "unbound material candidate")
    base = _read_png(folder/(key+"__base.png")).convert("RGB")
    mask = _read_png(folder/(key+"__detail.png"))
    candidate = _read_png(source, None)
    result = enhance(base, candidate, mask)
    require(ImageChops.difference(result, base).getbbox(), "no usable detail in selected region")
    return result


def validate_enhancement(folder, job):
    import codex_image
    receipt = parse(read_file(folder/(job["id"]+"-receipt.json")))
    codex_image.verify(folder, dict(id=job["id"], job_sha256=wb.sha(read_file(folder/(job["id"]+".json"))),
                                    whitebox_sha256=job["whitebox_sha256"]), receipt)
    path = folder/(job["id"]+"-enhanced.png")
    expected = compose(folder, job, receipt)
    require(_read_png(path).convert("RGB").tobytes() == expected.tobytes(), "unverified enhancement")
    return path
