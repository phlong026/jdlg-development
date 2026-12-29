#!/usr/bin/env python3
"""Build a read-only edge release from a public catalog and approved local objects."""

import argparse
import gzip
import hashlib
import json
import os
import re
import tempfile
import time
from pathlib import Path

from encode import encode, MAX_BYTES

ORIGIN = 'https://static.jiadilingguang.com'
THUMB = re.compile(r'/(?:ai_assets/)?derived_images/templates/[a-zA-Z0-9_-]{1,64}/[a-f0-9]{40}_list_thumb\.jpg')
FULL = re.compile(r'/ai_assets/reference/[0-9]{1,20}/[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}\.(?:jpg|png)')


def public_assets(catalog):
    """Use only named thumbnail and gallery fields from the public square response."""
    if catalog.get('code') != 0:
        raise ValueError('expected a successful template page')
    result = {}
    for card in catalog['data']['list']:
        if (card.get('status') != 'published' or card.get('publish_scope') != 'square'
                or card.get('is_free') is not True or card.get('price') != 0
                or type(card.get('price')) not in (float, int)):
            continue
        thumb = card.get('thumbnail')
        if isinstance(thumb, str) and thumb.startswith(ORIGIN) and THUMB.fullmatch(thumb[len(ORIGIN):]):
            result[thumb] = 'thumb'
        images = card.get('images', [])
        if isinstance(images, str):
            images = json.loads(images)
        if isinstance(images, list):
            for url in images:
                if isinstance(url, str) and url.startswith(ORIGIN) and FULL.fullmatch(url[len(ORIGIN):]):
                    result[url] = 'full'
    return result


def precompress(path):
    data = path.read_bytes()
    packed = gzip.compress(data, compresslevel=9, mtime=0)
    # Avoid spending client CPU on the very small gains typical of photographs.
    if len(data) - len(packed) < max(512, len(data) * .02):
        return len(data)
    if gzip.decompress(packed) != data:
        raise ValueError('bad gzip round trip')
    sidecar = path.with_name(path.name + '.gz')
    sidecar.write_bytes(packed)
    stamp = path.stat().st_mtime_ns
    os.utime(sidecar, ns=(stamp, stamp))
    return len(packed)


def grant(catalog, approved, release, observed):
    """Renew only unchanged, still-public objects. Expired or unlisted paths are denied."""
    allowed = public_assets(catalog)
    records = json.loads((release / 'manifest.json').read_text())
    # Nginx $msec starts with Unix seconds. Select the current 100-second
    # bucket and the next two. An unreconciled node stops serving within 300 s.
    start = int(observed) // 100
    lines = ['map $msec $catalog_fresh {', '    default 0;']
    for interval in range(start, start + 3):
        lines.append(f'    ~^{interval}[0-9][0-9][.] 1;')
    lines.extend(['}', 'map $uri $listed_image {', '    default 0;'])
    for record in records:
        uri = record['path']
        url = ORIGIN + uri
        if allowed.get(url) == record['kind'] and approved.get(url) == record['original_sha256']:
            lines.append(f'    {uri} 1;')
    with tempfile.TemporaryDirectory(dir=release) as staging:
        result = Path(staging) / 'grants.conf'
        result.write_text('\n'.join(lines + ['}', '']))
        result.chmod(0o644)
        result.replace(release / 'grants.conf')


def package(catalog, approved, store, output, observed=None):
    observed = time.time() if observed is None else observed
    if os.path.lexists(output):
        raise FileExistsError(output)
    allowed = public_assets(catalog)
    if not isinstance(approved, dict) or not approved or approved.keys() - allowed.keys():
        raise ValueError('selection must be a nonempty subset of eligible public template images')
    manifest, locations = [], []
    with tempfile.TemporaryDirectory(dir=output.parent) as work:
        release = Path(work) / 'release'
        for url, digest in sorted(approved.items()):
            if not isinstance(digest, str) or not re.fullmatch('[a-f0-9]{64}', digest):
                raise ValueError('expected a lowercase SHA-256 digest')
            source = store / digest
            if source.is_symlink() or not source.is_file():
                raise ValueError('local object must be a regular file')
            uri = url[len(ORIGIN):]
            original, display = (release / kind / uri[1:] for kind in ('source', 'display'))
            for path in (original, display):
                path.parent.mkdir(parents=True, exist_ok=True)
            with source.open('rb') as stream:
                data = stream.read(MAX_BYTES + 1)
            if len(data) > MAX_BYTES or hashlib.sha256(data).hexdigest() != digest:
                raise ValueError('incorrect source size or digest')
            original.write_bytes(data)
            item = encode(str(original), str(display))
            if item['format'] != ('jpeg' if uri.endswith('.jpg') else 'png'):
                raise ValueError('extension and image type disagree')
            if allowed[url] == 'thumb' and item['width'] > 480:
                raise ValueError('unexpected thumbnail width')
            display.chmod(0o644)
            item.update(path=uri, kind=allowed[url], wire_bytes=precompress(display))
            manifest.append(item)
            locations.append('location = ' + uri + ' { include /etc/nginx/template-object.conf; }\n')
        (release / 'paths.conf').write_text(''.join(locations))
        (release / 'manifest.json').write_text(json.dumps(manifest, indent=2) + '\n')
        grant(catalog, approved, release, observed)
        # A private umask while assembling must not prevent an unprivileged edge worker reading files.
        for node in release.rglob('*'):
            node.chmod(0o755 if node.is_dir() else 0o644)
        release.chmod(0o755)
        release.rename(output)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--refresh', action='store_true', help='only renew the release allowlist')
    for name in ('catalog', 'approved', 'store', 'output'):
        parser.add_argument(name, type=Path)
    args = parser.parse_args()
    observed = args.catalog.stat().st_mtime
    if not 0 <= time.time() - observed <= 90:
        parser.error('expected a fresh public catalog collected within the last 90 seconds')
    catalog = json.loads(args.catalog.read_text())
    approved = json.loads(args.approved.read_text())
    if args.refresh:
        grant(catalog, approved, args.output, observed)
    else:
        package(catalog, approved, args.store, args.output, observed)
