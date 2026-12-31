import tempfile
import unittest
from pathlib import Path

from harness import digest, read, write
from preflight import load_preflight, run


class PreflightHostTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        root = Path(temp.name)
        self.root = root
        inputs = root / "inputs"
        inputs.mkdir()
        self.image = inputs / "D1P1.jpg"
        self.image.write_bytes(b"original")
        self.packet = inputs / "rooms.json"
        write(self.packet, [dict(id="D1P1R1", label="主卧", plan_id="D1P1", facing="b",
                                 page_sha256=digest(self.image), box=dict(x=0, y=0, width=1, height=1))])
        for role, wall in [("plan", "a"), ("shot", "left")]:
            row = dict(id="D1P1R1", walls=["solid"] * 4, note="左侧可见完整窗线",
                       anchors=[dict(kind="window", wall=wall, count=1)])
            write(root / (role + ".answers.json"),
                  dict(role=role, packet_sha256=digest(self.packet), rooms=[row]))

    def test_bound_roles_no_raw_text_in_engine(self):
        payload, evidence, manifest = load_preflight(self.root)
        self.assertEqual(payload[0]["shot"]["anchors"][0]["wall"], "left")
        self.assertNotIn("note", str(payload))
        self.assertNotIn("主卧", str(payload))
        self.assertEqual(evidence[0]["label"], "主卧")
        self.assertEqual(manifest["rooms.json"], digest(self.packet))

    def test_no_stale_or_partial_answers(self):
        path = self.root / "plan.answers.json"
        for key, value in [("role", "shot"), ("rooms", []), ("packet_sha256", "a"*64)]:
            original = read(path)
            path.unlink()
            write(path, dict(original, **{key: value}))
            with self.assertRaises(ValueError):
                load_preflight(self.root)
            path.unlink()
            write(path, original)
        self.image.write_bytes(b"later")
        with self.assertRaises(ValueError):
            load_preflight(self.root)

    def test_no_unknown_text_or_missing_fields(self):
        path = self.root / "shot.answers.json"
        original = read(path)
        for extra in [dict(note=""), dict(id="D1P1R2"), dict(prompt="append"), dict(note=9)]:
            path.unlink()
            write(path, dict(original, rooms=[dict(original["rooms"][0], **extra)]))
            with self.assertRaises(ValueError):
                load_preflight(self.root)

    def test_no_write_on_short_reply(self):
        from unittest.mock import patch
        out = self.root / "out.json"
        with patch("preflight.sandbox", return_value=[]):
            with self.assertRaises(ValueError):
                run(self.root, self.image, out)
        self.assertFalse(out.exists())

    def test_malformed_guidance_or_issues_cannot_escape(self):
        from unittest.mock import patch
        payload, _, _ = load_preflight(self.root)
        for value in [True, ["x"], "   ", None, {"x": 1}]:
            for status in ("ready", "review"):
                report = dict(payload[0], status=status, issues=value if status == "review" else [])
                if status == "ready":
                    report["guidance"] = value
                out = self.root / "out.json"
                with patch("preflight.sandbox", return_value=[report]):
                    with self.assertRaises(ValueError):
                        run(self.root, self.image, out)
                self.assertFalse(out.exists())
