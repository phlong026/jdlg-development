"""Exercise the audit entry guard offline. Stop before any browser can start."""
import os
from pathlib import Path
import runpy
import sys
from tempfile import TemporaryDirectory
from types import ModuleType
from unittest import TestCase
from unittest.mock import patch


class BrowserBoundary(Exception):
    pass


def stop_before_browser():
    raise BrowserBoundary


class AdminAuditOrigin(TestCase):
    def run_entry(self, url, expected):
        entry = Path(__file__).resolve().parents[1] / 'background/e2e/mobile_admin_audit.py'
        stub = ModuleType('playwright.sync_api')
        stub.sync_playwright = stop_before_browser
        with TemporaryDirectory() as folder, patch.dict(os.environ, E2E_WEB=url), \
                patch.dict(sys.modules, {'playwright.sync_api': stub}), \
                patch.object(sys, 'argv', [str(entry), folder]), self.assertRaises(expected) as failure:
            runpy.run_path(str(entry))
        if expected is SystemExit:
            self.assertIn('只允许本机地址', str(failure.exception))

    def test_local_preview_urls_reach_browser_boundary(self):
        for address in ['http://localhost:5187', 'http://127.0.0.1:5187/', 'https://[::1]/admin', 'http://127.0.0.2']:
            with self.subTest(address=address):
                self.run_entry(address, BrowserBoundary)

    def test_nonlocal_origins_and_embedded_credentials_do_not_start_browser(self):
        for address in ['https://preview.invalid/localhost', 'https://localhost.example.invalid/',
                        'https://preview.invalid/?site=127.0.0.1', 'https://user@localhost/',
                        'file://localhost/path', '//localhost/']:
            with self.subTest(address=address):
                self.run_entry(address, SystemExit)
