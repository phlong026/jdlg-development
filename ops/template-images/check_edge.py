#!/usr/bin/env python3
"""Verify an isolated TLS edge on loopback against its release, without sending public traffic."""

import argparse
import gzip
import hashlib
import json
import subprocess
import tempfile
from pathlib import Path


def verify(release, cert, port):
    if not 0 < port < 65536:
        raise ValueError('invalid local port')
    host = 'static.jiadilingguang.com'
    records = json.loads((release / 'manifest.json').read_text())
    if not records:
        raise ValueError('empty release')

    def request(uri, accept='image/*', encoding='gzip', extra=(), status=200, protocol=2, display=True):
        with tempfile.TemporaryDirectory() as work:
            headers, target = Path(work) / 'headers', Path(work) / 'out'
            subprocess.run(['curl', '-q', '-sS', '--max-time', '8', '--noproxy', '*', '--path-as-is',
                            '--http2' if protocol == 2 else '--http1.1',
                            '--connect-to', f'{host}:443:127.0.0.1:{port}', '--cacert', cert,
                            '-H', 'Sec-Fetch-Dest: ' + ('image' if display else ''), '-H', 'Accept: ' + accept, '-H', 'Accept-Encoding: ' + encoding, *extra,
                            '-D', headers, '-o', target, 'https://' + host + uri], check=True, timeout=10)
            lines = headers.read_text().splitlines()
            expect = 'HTTP/2' if protocol == 2 else 'HTTP/1.1'
            if lines[0].split()[:2] != [expect, str(status)]:
                raise ValueError(f'expected {expect} {status}, received {lines[0]}')
            response = dict(line.lower().split(': ', 1) for line in lines[1:] if ': ' in line)
            return response, b"" if status == 304 else target.read_bytes()

    def ensure(ok, failure):
        if not ok:
            raise ValueError(failure)

    for record in records:
        uri = record['path']
        meta, body = request(uri)
        compressed = meta.get('content-encoding') == 'gzip'
        ensure(len(body) == record['wire_bytes'], 'unexpected wire size')
        decoded = gzip.decompress(body) if compressed else body
        ensure(hashlib.sha256(decoded).hexdigest() == record['candidate_sha256'], 'image changed')
        ensure(meta['vary'] == 'sec-fetch-dest, accept-encoding' and 'must-revalidate' in meta['cache-control'], 'cache variants')
        ensure(meta['content-type'] == 'image/' + record['format'], 'content type')
        raw_meta, raw = request(uri, display=False)
        ensure('content-encoding' not in raw_meta and hashlib.sha256(raw).hexdigest() == record['original_sha256'], 'download changed')
        if body != raw:
            ensure(meta['etag'] != raw_meta['etag'], 'ETag collision')

    focus = next((r for r in records if r['wire_bytes'] < r['candidate_bytes']), records[0])
    uri = focus['path']
    data = (release / 'display' / uri[1:]).read_bytes()
    hit, _ = request(uri)
    request(uri, extra=['-H', 'If-None-Match: ' + hit['etag']], status=304)
    for encoding in ('', 'identity', 'br, gzip;q=0'):
        for version in (1, 2):
            headers, body = request(uri, encoding=encoding, protocol=version)
            ensure(body == data and 'content-encoding' not in headers, 'unsafe client negotiation')
    partial, body = request(uri, extra=['-H', 'Range: bytes=0-31'], status=206)
    ensure(body == data[:32] and 'content-encoding' not in partial and
           partial.get('content-range') == f'bytes 0-31/{len(data)}', 'wrong byte range')
    raw = (release / 'source' / uri[1:]).read_bytes()
    for accept in ('image/jpeg', '*/*', ''):
        download, body = request(uri, accept=accept, display=False, extra=['-H', 'Range: bytes=0-31'], status=206)
        ensure(body == raw[:32] and download['content-range'].endswith('/' + str(len(raw))), 'download range')
    headers, _ = request(uri, extra=['-I'])
    ensure(headers['etag'] == hit['etag'] and headers['content-length'] == str(focus['wire_bytes']), 'HEAD')
    for path in (uri + '?id=1', uri + '.gz', uri.replace('/', '//', 1), '/manifest.json', '/paths.conf', '/none'):
        request(path, status=404)
    for header in ('Authorization: Test', 'Cookie: test=1', 'Host: invalid.example'):
        request(uri, extra=['-H', header], status=404)
    request(uri, extra=['-X', 'POST'], status=405)
    print(json.dumps(dict(objects=len(records), gzip=sum(r['wire_bytes'] < r['candidate_bytes'] for r in records),
                          http1=True, http2=True, vary=True, conditional=True, range=True, head=True,
                          originals=True, rejects_nonpublic_requests=True)))


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('release', type=Path)
    parser.add_argument('cert', type=Path)
    parser.add_argument('port', type=int)
    options = parser.parse_args()
    verify(options.release, options.cert, options.port)
