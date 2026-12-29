import hashlib
import json
import subprocess
import tempfile
import unittest
from pathlib import Path

import build


class TestImageRelease(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.url = 'https://static.jiadilingguang.com/ai_assets/derived_images/templates/upload/' + 'f' * 40 + '_list_thumb.jpg'
        self.photo = 'https://static.jiadilingguang.com/ai_assets/reference/4/12345678-1234-4321-abc0-0123456789ab.jpg'
        self.item = dict(id=1, status='published', publish_scope='square', is_free=True,
                         price=0, thumbnail=self.url, images=json.dumps([self.photo]))
        self.payload = dict(code=0, data=dict(list=[self.item]))
        self.out = self.root / 'output'

    def fixture(self, url, size='480x320'):
        data = subprocess.check_output(['ffmpeg', '-v', 'error', '-f', 'lavfi', '-i',
                                       'testsrc2=size=' + size, '-frames:v', '1', '-q:v', '4',
                                       '-f', 'mjpeg', '-'], timeout=15)
        digest = hashlib.sha256(data).hexdigest()
        (self.root / digest).write_bytes(data)
        return {url: digest}

    def test_only_explicitly_approved_free_public_objects(self):
        self.assertEqual(build.public_assets(self.payload), {self.url: 'thumb', self.photo: 'full'})
        for key, val in [('is_free', False), ('is_free', 1), ('price', 3), ('price', None),
                         ('status', 'hidden'), ('publish_scope', 'private')]:
            with self.subTest(key=key):
                row = dict(self.item, **{key: val})
                self.assertFalse(build.public_assets(dict(code=0, data=dict(list=[row]))))
        for url in [self.photo + '?k=x', self.photo + '#f', self.photo + '?', self.photo.replace('static.', 'evil.'),
                    self.photo.replace('/4/', '/%2e%2e/'), self.photo.replace('/4/', '/4/../'),
                    self.photo.replace('reference', 'private'), self.url.replace('upload', 'a b')]:
            self.item.update(thumbnail=url, images=[url])
            self.assertFalse(build.public_assets(self.payload), url)

    def test_bytes_verified_before_publication(self):
        allow = self.fixture(self.url)
        for invalid in [{}, {self.photo + '?token=fake': 'a'*64}, {self.url: '../f'}]:
            with self.assertRaises(ValueError):
                build.package(self.payload, invalid, self.root, self.out)
            self.assertFalse(self.out.exists())
        (self.root / allow[self.url]).write_bytes(b'bad data')
        with self.assertRaises(ValueError):
            build.package(self.payload, allow, self.root, self.out)
        self.assertFalse(self.out.exists())

    def test_release_keeps_sources_and_excludes_unselected_images(self):
        allow = self.fixture(self.photo, '1200x800')
        build.package(self.payload, allow, self.root, self.out)
        self.assertEqual((self.out / 'paths.conf').read_text().count('location = '), 1)
        self.assertNotIn('thumb', (self.out / 'paths.conf').read_text())
        record, = json.loads((self.out / 'manifest.json').read_text())
        self.assertEqual(record['original_sha256'], allow[self.photo])
        self.assertLess(record['wire_bytes'], record['original_bytes'])
        for group in ['source', 'display']:
            path = self.out / group / self.photo.split('/', 3)[3]
            self.assertTrue(path.is_file())
            if group == 'source':
                self.assertEqual(path.read_bytes(), (self.root / allow[self.photo]).read_bytes())
        with self.assertRaises(FileExistsError):
            build.package(self.payload, allow, self.root, self.out)

    def test_expiry_and_withdrawal_do_not_depend_on_reencoding(self):
        approved = self.fixture(self.url)
        build.package(self.payload, approved, self.root, self.out)
        path = self.out / 'grants.conf'
        self.assertIn(self.url[len(build.ORIGIN):], path.read_text())
        for change in ({'price': 8, 'is_free': False}, {'status':'withdrawn'},
                       {'publish_scope':'private'}, {'thumbnail':self.url + '?signed'}):
            catalog = dict(code=0, data=dict(list=[dict(self.item, **change)]))
            build.grant(catalog, approved, self.out, 1798400123)
            content = path.read_text()
            self.assertNotIn(self.url[len(build.ORIGIN):], content)
            self.assertIn('~^17984003', content)
            self.assertNotIn('~^17984004', content)
        for stale in ({}, {self.url:'1'*64}):
            build.grant(self.payload, stale, self.out, 1798400123)
            self.assertNotIn(self.url[len(build.ORIGIN):], path.read_text())

    def test_rejects_oversized_thumbnail_even_with_a_plausible_name(self):
        allow = self.fixture(self.url, '640x320')
        with self.assertRaises(ValueError):
            build.package(self.payload, allow, self.root, self.out)
        self.assertFalse(self.out.exists())


if __name__ == '__main__':
    unittest.main()
