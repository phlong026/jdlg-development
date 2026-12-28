#!/usr/bin/env python3
"""Freeze or recheck a private page_book fixture against a separate finish receipt.

Keep the receipt and the printed manifest digest outside the private archive.
A new rendering is never inferred to be the expected historical document.
"""
import argparse
import json
import os
import shutil
import sys
import tempfile
from pathlib import Path

import page_book


def regular(path):
    if path.is_symlink() or not path.is_file():
        raise ValueError("required archive file missing or linked")
    return path


def copy(source, dest):
    shutil.copyfile(regular(source), dest)
    dest.chmod(0o600)


def read(path):
    return json.loads(regular(path).read_text(encoding="utf-8"))


def page_names(total):
    return {f"page-{n}.{kind}" for n in range(1, total + 1) for kind in ("json", "pdf", "png")}


def check_book(folder, expected):
    if page_book.digest_file(regular(folder / "booklet.pdf")) != expected["sha256"]:
        raise ValueError("original booklet SHA-256 differs from the external receipt")
    receipt = folder / "booklet.json"
    if receipt.is_symlink() or receipt.exists() and page_book.canonical(read(receipt)) != page_book.canonical(expected):
        raise ValueError("original booklet receipt differs from the external receipt")


def manifest(folder):
    """Pin all artifact bytes, including page receipts and localised inputs."""
    if not folder.is_dir() or folder.is_symlink() or (folder / "assets").is_symlink():
        raise ValueError("invalid private archive directory")
    files = {}
    for path in folder.rglob("*"):
        if path == folder / "assets" and path.is_dir():
            continue
        files[path.relative_to(folder).as_posix()] = page_book.digest_file(regular(path))
    return page_book.digest_bytes(page_book.canonical(files))


def verify(folder, expected, pin, pdftoppm):
    if manifest(folder) != pin:
        raise ValueError("private archive differs from the external manifest digest")
    check_book(folder, expected)
    data = read(folder / "input.json")
    assets = (folder / "assets").resolve()
    for index, name in enumerate(sorted(data["assets"])):
        item = data["assets"][name]
        if item["path"] != f"assets/{index}":
            raise ValueError("invalid archive asset path")
        item["path"] = str(regular(assets / str(index)))
    page_book.render.validate(data)
    entries = page_book.page_contract(data)
    names = page_names(len(entries))
    if names != {p.name for p in folder.glob("page-*")}:
        raise ValueError("unexpected or incomplete archive page set")
    for number, entry in enumerate(entries, 1):
        receipt = read(folder / f"page-{number}.json")
        if (receipt.get("total") != len(entries) or receipt.get("kind") != entry["kind"]
                or receipt.get("title") != entry["title"]):
            raise ValueError(f"page {number} disagrees with the frozen outline")
    # finish writes its output. It must run in a disposable copy even on failure.
    with tempfile.TemporaryDirectory() as temp:
        for name in names:
            copy(folder / name, Path(temp) / name)
        result = page_book.finish(data, Path(temp), assets, pdftoppm)
        if page_book.canonical(result) != page_book.canonical(expected):
            raise ValueError("reassembled book differs from the external receipt")
    if manifest(folder) != pin:
        raise ValueError("private archive changed during verification")
    return result


def freeze(source, archive, expected, pdftoppm):
    if archive.exists() or archive.is_symlink():
        raise FileExistsError("archive destination must be new")
    check_book(source, expected)
    data = read(source / "input.json")
    page_book.render.validate(data)
    assets = source / "assets"
    if assets.is_symlink():
        raise ValueError("linked asset directory")
    page_book.validate_asset_root(data, assets.resolve())
    names = page_names(len(page_book.page_contract(data)))
    if names != {p.name for p in source.glob("page-*")}:
        raise ValueError("unexpected or incomplete original page set")
    with tempfile.TemporaryDirectory(dir=archive.parent) as temp:
        stage = Path(temp) / "private"
        stage.mkdir(mode=0o700)
        (stage / "assets").mkdir(mode=0o700)
        for index, name in enumerate(sorted(data["assets"])):
            item = data["assets"][name]
            relative = f"assets/{index}"
            copy(Path(item["path"]), stage / relative)
            item["path"] = relative
        (stage / "input.json").write_bytes(page_book.canonical(data))
        (stage / "input.json").chmod(0o600)
        for name in names | {"booklet.pdf"}:
            copy(source / name, stage / name)
        if (source / "booklet.json").exists():
            copy(source / "booklet.json", stage / "booklet.json")
        pin = manifest(stage)
        verify(stage, expected, pin, pdftoppm)
        # Reserve a new name. Never replace an earlier run, even an empty one.
        archive.mkdir(mode=0o700)
        stage.rename(archive)
        return pin


def proof_bytes(pin, expected):
    proof = {"manifest_sha256": pin, "finish": expected}
    return (json.dumps(proof, sort_keys=True, ensure_ascii=False) + "\n").encode("utf-8")


def freeze_replay(source, dest, reference, pdftoppm):
    """Seal one completed private replay while its original work directory still exists."""
    root = dest.parent
    if (not root.is_absolute() or root.is_symlink() or not root.is_dir()
            or root.stat().st_mode & 0o077):
        raise ValueError("use an independent private replay archive root")
    if (not reference.is_absolute() or reference.name != "booklet.json"
            or reference.parent.name != "pages-checked" or dest.name not in ("continuous", "resume")
            or reference.parent.parent.name != dest.name):
        raise ValueError("archive does not match the replay mode")
    if not source.is_absolute() or source.is_symlink() or not source.is_dir():
        raise ValueError("invalid replay source")
    protected = [source, reference.parents[2]]
    if os.environ.get("JDLG_REPLAY_FIXTURE"):
        protected.append(Path(os.environ["JDLG_REPLAY_FIXTURE"]))
    resolved = root.resolve()
    for path in protected:
        other = path.resolve()
        if resolved == other or resolved in other.parents or other in resolved.parents:
            raise ValueError("replay archive must be separate from input, output and temporary pages")
    if dest.exists() or dest.is_symlink():
        raise FileExistsError("replay archive already exists")
    if regular(reference).read_bytes() != regular(source / "booklet.json").read_bytes():
        raise ValueError("replay finish receipt does not match the source")
    with tempfile.TemporaryDirectory(dir=root) as temp:
        stage = Path(temp) / "replay"
        stage.mkdir(mode=0o700)
        copy(reference, stage / "booklet.json")
        expected = read(stage / "booklet.json")
        pin = freeze(source, stage / "archive", expected, pdftoppm)
        proof = proof_bytes(pin, expected)
        proof_path = stage / "archive.json"
        proof_path.write_bytes(proof)
        proof_path.chmod(0o600)
        dest.mkdir(mode=0o700)
        stage.rename(dest)
    return proof


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("--archive", required=True, type=Path)
    cli.add_argument("--reference", required=True, type=Path, help="external page_book finish JSON")
    cli.add_argument("--pdftoppm", default=shutil.which("pdftoppm"))
    mode = cli.add_mutually_exclusive_group(required=True)
    mode.add_argument("--freeze-from", type=Path, help="input.json, assets, original pages and booklet")
    mode.add_argument("--freeze-replay", type=Path, help="save a completed replay with its external receipt and pin")
    mode.add_argument("--verify-pin", help="previously recorded external manifest SHA-256")
    args = cli.parse_args()
    if args.freeze_replay is not None:
        sys.stdout.buffer.write(freeze_replay(args.freeze_replay, args.archive, args.reference, args.pdftoppm))
        return
    expected = read(args.reference)
    pin = args.verify_pin
    if args.freeze_from is not None:
        pin = freeze(args.freeze_from, args.archive, expected, args.pdftoppm)
    else:
        verify(args.archive, expected, pin, args.pdftoppm)
    sys.stdout.buffer.write(proof_bytes(pin, expected))


if __name__ == "__main__":
    main()
