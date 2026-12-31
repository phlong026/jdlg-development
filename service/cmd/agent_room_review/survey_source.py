"""Reproduce the measured sheet and the worker's sheet from one pinned PDF.

This host-only importer accepts neither a visual-similarity claim nor an alias
between hashes. Both derivatives have to be reproduced, including their bytes.
"""
import copy
from io import BytesIO
import math
from pathlib import Path
import struct
import subprocess
from tempfile import TemporaryDirectory

from pypdf import PdfReader

from harness import require
from order_review import read_file
from whitebox import sha


def page_key(key):
    doc, sep, n = key.partition("P")
    require(sep and doc.startswith("D") and 1 <= len(doc[1:]) <= 3 and
            1 <= len(n) <= 3 and key.isascii() and doc[1:].isdigit() and n.isdigit() and
            doc[1] != "0" and n[0] != "0" and int(n) <= 500, "invalid document/page key")
    return doc, int(n)


def poppler(pdf, number, edge):
    """Use the original full-sheet Poppler recipe, with no rescaling of a PNG."""
    require(type(edge) is int and 256 <= edge <= 8192, "invalid sheet resolution")
    with TemporaryDirectory() as tmp:
        prefix = Path(tmp)/"page"
        subprocess.run(["pdftoppm", "-singlefile", "-png", "-scale-to", str(edge),
                        "-f", str(number), "-l", str(number), str(pdf.resolve()), str(prefix)],
                       check=True, timeout=45, capture_output=True)
        return read_file(prefix.with_suffix(".png"))


def _sheet(data):
    require(24 <= len(data) <= 32 << 20 and data[:16] == b"\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR",
            "worker page must be a full PNG")
    size = list(struct.unpack(">II", data[16:24]))
    require(0 < min(size) and max(size) <= 8192 and math.prod(size) <= 32000000, "invalid sheet size")
    return dict(size=size, sha256=sha(data))


def _paper(p):
    media, crop = list(map(float,p.mediabox)), list(map(float,p.cropbox))
    angle = p.rotation
    require(media == crop and all(map(math.isfinite,media)) and angle % 90 == 0 and p.user_unit == 1,
            "unverified crop, rotation or unit; measure on the saved worker page")
    width,height = media[2]-media[0],media[3]-media[1]
    if angle % 180:
        width,height = height,width
    require(min(width,height)>0, "empty sheet")
    return dict(box=media,rotation=angle%360,dimensions=[width,height])


def _check_ratio(paper, size):
    span = paper["dimensions"]
    require(all(abs(v*max(size)/max(span)-n) <= 1 for n,v in zip(size,span)),
            "page aspect changed")


def register(documents, surveys, worker_pages, measured_dir, worker_tool=None):
    """Map DnPm to a PDF and two renders. worker_tool executes --source-page in Linux."""
    require(worker_pages.is_dir() and not worker_pages.is_symlink() and 1 <= len(surveys) <= 20 and
            set(documents)=={page_key(k)[0] for k in surveys}, "different document set")
    bindings = {}
    with TemporaryDirectory() as tmp:
        for key,(path,digest) in documents.items():
            require(path.stat().st_size <= 20 << 20, "PDF too large")
            raw = read_file(path)
            require(sha(raw)==digest,"source PDF changed")
            # Keep the exact bytes for both renderers even if an operator
            # replaces the input file during the survey.
            pdf = Path(tmp)/(key+".pdf")
            pdf.write_bytes(raw)
            reader = PdfReader(BytesIO(raw))
            require(not reader.is_encrypted and 1 <= len(reader.pages) <= 500,"unavailable source")
            for fid, expected in surveys.items():
                doc,number = page_key(fid)
                if doc != key:
                    continue
                require(number <= len(reader.pages),"missing page")
                paper = _paper(reader.pages[number-1])
                page = worker_pages/(fid+".png")
                alternate = page.with_suffix(".jpg")
                require(not (alternate.exists() or alternate.is_symlink()) and page.is_file() and
                        page.stat().st_size <= 32 << 20,"missing or ambiguous page")
                worker = read_file(page)
                current = _sheet(worker)
                _check_ratio(paper,current["size"])
                old = worker if current == expected else poppler(pdf,number,max(expected["size"]))
                require(_sheet(old)==expected,"survey does not belong to this page")
                _check_ratio(paper,expected["size"])
                if worker_tool is None:
                    rebuilt = poppler(pdf,number,max(current["size"]))
                else:
                    rebuilt = subprocess.run([str(worker_tool.resolve()),"--source-page",str(number)],
                                             input=raw,timeout=60,check=True,capture_output=True).stdout
                require(worker == rebuilt,"worker page was replaced or split differently")
                bindings[fid] = dict(document_sha256=digest,number=number,paper=paper,survey=expected,
                                     worker=current,renderer="read_document" if worker_tool else "poppler")
                (Path(tmp)/(fid+".png")).write_bytes(old)
            require(read_file(path)==raw,"document changed during import")
        measured_dir.mkdir(mode=0o700)
        for fid in bindings:
            name = fid+".png"
            (measured_dir/name).write_bytes(read_file(Path(tmp)/name))
    return bindings


def project(point, binding):
    # Both renderers set DPI using the long edge. The last short-edge
    # pixel can be partial. Do not stretch the last row independently.
    old,new = (binding[k]["size"] for k in ("survey","worker"))
    require(len(point)==2 and all(type(p) is int and 0<=p<n for p,n in zip(point,old)),
            "point outside survey")
    result = [round(p*max(new)/max(old)) for p in point]
    require(all(0<=p<n for p,n in zip(result,new)), "projected point outside saved page")
    return result


def project_room(original, binding):
    """Construct a new observation. Revalidate every field in the Go delivery gate."""
    row = copy.deepcopy(original)
    survey,worker = binding["survey"],binding["worker"]
    require(row["page_sha256"] == survey["sha256"],"wrong survey for room")
    row["page_sha256"] = worker["sha256"]
    def dimensions(value):
        require([value["width"],value["height"]]==survey["size"],"different measurement frame")
        value["width"],value["height"] = worker["size"]
    def point(p):
        return project(p,binding)
    def rect(r):
        return point(r[:2])+point(r[2:])
    def lines(items):
        return [[point(a),point(b)] for a,b in items]
    camera = row["camera"]
    for key in ("polygon","origins"):
        camera[key] = [point(p) for p in camera[key]]
    for target in camera["targets"]:
        target["point"] = point(target["point"])
    camera["blockers"] = lines(camera["blockers"])
    for run in row.get("shared",[]):
        dimensions(run)
        run["start"],run["end"] = point(run["start"]),point(run["end"])
    for reading in row.get("replan",{}).values():
        for key,p in reading.items():
            if isinstance(p,list):
                reading[key] = point(p)
    structure = row["structure"]
    dimensions(structure)
    for key in ("detail","survey2"):
        facts = structure[key] = copy.deepcopy(original["structure"][key])
        if "partitions" in facts:
            facts["partitions"] = lines(facts["partitions"])
        if "clear_zones" in facts:
            facts["clear_zones"] = [rect(r) for r in facts["clear_zones"]]
        if "band" in facts:
            facts["band"] = rect(facts["band"])
        if "split_x" in facts:
            facts["split_x"] = point([facts["split_x"],0])[0]
    return row
