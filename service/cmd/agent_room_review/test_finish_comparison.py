import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

from PIL import Image

import finish_comparison as comparison
import finish_replay
from harness import digest, read, write
from test_finish_replay import SHOT, freeze


class FinishComparison(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.old, self.control = self.root/"history", self.root/"control"
        self.new, self.out = self.root/"new", self.root/"comparison"
        self.new.mkdir()
        self.candidate = self.new/(SHOT+"-result.png")
        Image.new("RGB", (80, 60), "blue").save(self.candidate)
        old_sha = freeze(self.old, False)
        self.prepared_sha = freeze(self.control, True)
        self.tool = self.root/"projection"
        self.tool.write_bytes(b"projection tool")
        self.previous = self.root/"replay"/"report.json"
        verify = patch("codex_image.verify")
        verify.start()
        self.addCleanup(verify.stop)
        with patch("finish_audit.projection_check", return_value=dict(
                samples=30, after=.75, after_chance=.25, after_lift=.5, aspect_changed=False)):
            finish_replay.replay(self.old, old_sha, self.control, self.prepared_sha,
                                 self.tool, self.previous.parent)

    def project(self, args, capture_output, timeout):
        self.assertEqual(args[1::2], ["-white", "-old", "-new"])
        self.assertEqual(Path(args[4]), self.old/(SHOT+"-result.png"))
        self.assertEqual(Path(args[6]), self.candidate)
        if Path(args[2]).name.endswith("__F-2.png"):
            return subprocess.CompletedProcess(args, 1, b"", b"insufficient contours in white\n")
        with Image.open(self.candidate) as new:
            result = dict(samples=30, before=.75, before_chance=.25, before_lift=.5,
                          after=.875, after_chance=.5, after_lift=.375,
                          white_size=[40, 30], old_size=[40, 30], new_size=list(new.size),
                          aspect_changed=new.width != 80, method="directional-contour-v1")
        return subprocess.CompletedProcess(args, 0, json.dumps(result).encode(), b"")

    def compare(self, report=None, out=None):
        with patch("finish_comparison.subprocess.run", side_effect=self.project):
            return comparison.compare(self.control, self.prepared_sha, report or self.previous,
                                      self.old, self.new, self.tool, out or self.out)

    def test_studio_requires_the_reviewed_batch_and_real_candidate_binding(self):
        stream = self.new/"studio.json"
        ref = self.new/(SHOT+"__studio.png")
        Image.new("RGB", (40, 30), "green").save(ref)
        row = read(self.control/"batch.json")["rows"][0]
        row["passes"] = {"__studio": dict(file=ref.name, sha256=digest(ref))}
        write(stream,dict(prepared_sha256=self.prepared_sha,rows=[row]))
        with self.assertRaises(ValueError):
            self.compare()
        with patch("finish_comparison.subprocess.run",side_effect=self.project), \
                patch("finish_studio.verify", return_value=[dict(shot=SHOT,sha256="wrong")]) as verify:
            def run():
                return comparison.compare(self.control,self.prepared_sha,self.previous,self.old,
                                          self.new,self.tool,self.out,studio_sha=digest(stream))
            with self.assertRaises(ValueError):
                run()
            self.assertFalse(self.out.exists())
            verify.return_value = [dict(shot=SHOT,sha256=digest(self.candidate))]
            project = self.project

            def switch_direction(args, **kwargs):
                projected = project(args, **kwargs)
                if Path(args[2]) == ref:
                    data = json.loads(projected.stdout)
                    data.update(after=.625, after_lift=.125)
                    projected.stdout = json.dumps(data).encode()
                return projected

            with patch("finish_comparison.subprocess.run", side_effect=switch_direction):
                result = run()
            self.assertEqual(result["studio_sha256"],digest(stream))
            self.assertEqual(result["policy"]["new_image_binding"],"native studio originals")
            self.assertEqual(result["summary"]["all"]["delta_pp"], 12.5)
            self.assertEqual(result["summary"]["studio_reference"]["delta_pp"], -12.5)
            self.assertEqual(result["shots"][0]["studio_projection"]["delta_pp"], -12.5)
            self.assertEqual(result["shots"][0]["studio_reference_sha256"], digest(ref))

    def test_two_generations_share_reference_but_alignment_is_not_confirmation(self):
        before = [digest(p) for p in (self.previous, self.candidate)]
        with patch("codex_image.generate") as generate, patch("finish_audit._vision") as vision:
            result = self.compare()
        generate.assert_not_called()
        vision.assert_not_called()
        self.assertEqual(before, [digest(p) for p in (self.previous, self.candidate)])
        self.assertEqual(list(self.out.iterdir()), [self.out/"report.json"])
        self.assertEqual(read(self.out/"report.json"), result)
        self.assertEqual(result["policy"]["acceptance_receipts"], 0)
        shot = result["shots"][0]
        self.assertEqual(shot["new_sha256"], digest(self.candidate))
        self.assertEqual(shot["projection"]["delta_pp"], 12.5)
        self.assertEqual(result["summary"]["all"]["lift_delta_pp"], -12.5)
        self.assertEqual(result["summary"]["same_aspect"]["count"], 1)
        self.assertNotIn("studio_reference", result["summary"])
        self.assertEqual(result["summary"]["by_kind"]["cabinet"]["measured"], 0)
        desk, cabinet = shot["components"]
        self.assertTrue(desk["required"])
        self.assertEqual(desk["projection"]["chance_delta_pp"], 25)
        self.assertEqual(desk["mask_sha256"], digest(self.control/"masks"/(SHOT+"__F-1.png")))
        self.assertEqual(cabinet["scope"], "fragment")
        self.assertEqual(cabinet["surface"]["parts"], {"side": 300})
        self.assertIsNone(cabinet["projection"])
        self.assertEqual(cabinet["reason"], "insufficient_contours")
        self.assertNotIn("decision", shot)
        with self.assertRaises(ValueError):
            self.compare()

    def test_non_reference_aspect_is_reported_but_excluded_from_matched_frames(self):
        Image.new("RGB", (90, 60), "blue").save(self.candidate)
        original = digest(self.candidate)
        result = self.compare()
        shot = result["shots"][0]
        self.assertTrue(shot["projection"]["aspect_changed"])
        self.assertAlmostEqual(shot["new_aspect_error_pct"], 12.5)
        self.assertEqual(result["summary"]["same_aspect"]["measured"], 0)
        self.assertIsNone(result["summary"]["same_aspect"]["delta_pp"])
        self.assertEqual(digest(self.candidate), original)

    def test_history_camera_hash_or_inventory_mismatch_blocks_publication(self):
        for i, change in enumerate((dict(camera={}), dict(image_sha256="0"*64),
                                    dict(shot="X-V1"), dict(historical_audit_sha256="1"*64),
                                    dict(whitebox_sha256="2"*64), dict(image="other.png"))):
            with self.subTest(change=change):
                source = read(self.previous)
                source["shots"][0].update(change)
                path = self.previous.parent/f"wrong-{i}.json"
                write(path, source)
                with self.assertRaises(ValueError):
                    self.compare(report=path)
                self.assertFalse(self.out.exists())

    def test_missing_or_changed_inputs_and_protected_output_rejected(self):
        for root in (self.old, self.control, self.new, self.previous.parent):
            with self.subTest(root=root), self.assertRaises(ValueError):
                self.compare(out=root/"forbidden")
        for path in (self.old/(SHOT+"-result.png"), self.control/"masks"/(SHOT+"__F-1.png"),
                     self.candidate):
            with self.subTest(path=path):
                data = path.read_bytes()
                if path == self.candidate:
                    path.unlink()
                else:
                    path.write_bytes(data+b"x")
                with self.assertRaises(ValueError):
                    self.compare()
                self.assertFalse(self.out.exists())
                path.write_bytes(data)

    def test_tool_failure_is_not_treated_as_missing_local_detail(self):
        initial = self.project

        def fail_local(args, **kwargs):
            if "__" in Path(args[2]).name:
                return subprocess.CompletedProcess(args, 1, b"", b"invalid image")
            return initial(args, **kwargs)

        self.project = fail_local
        with self.assertRaisesRegex(ValueError, "invalid image"):
            self.compare()
        self.assertFalse(self.out.exists())

    def test_unmeasurable_new_frame_has_no_numeric_score_but_keeps_its_shape(self):
        Image.new("RGB", (90, 60), "blue").save(self.candidate)
        self.project = lambda args, **kwargs: subprocess.CompletedProcess(
            args, 1, b"", b"insufficient contours in new\n")
        result = self.compare()
        shot = result["shots"][0]
        self.assertIsNone(shot["projection"])
        self.assertEqual(shot["reason"], "insufficient_contours")
        self.assertEqual(shot["new_size"], [90, 60])
        self.assertAlmostEqual(shot["new_aspect_error_pct"], 12.5)
        self.assertEqual(result["summary"]["aspect_changed"], 1)
        self.assertEqual(result["summary"]["all"]["measured"], 0)
        self.assertIsNone(result["summary"]["components"]["after"])

    def test_only_measured_anchors_contribute_to_weighted_lift(self):
        rows = [dict(projection=dict(samples=n, before=.5, before_chance=.2, before_lift=.3,
                                     after=value, after_chance=.8, after_lift=value-.8))
                for n, value in ((20, .1), (60, .9))]
        result = comparison._aggregate(rows + [dict(projection=None)])
        self.assertEqual((result["count"], result["measured"], result["samples"]), (3, 2, 80))
        self.assertAlmostEqual(result["after"], .7)
        self.assertAlmostEqual(result["lift_delta_pp"], -40)

    def test_changes_during_comparison_cannot_bind_the_wrong_image_hash(self):
        initial = self.project

        def changed(args, **kwargs):
            self.candidate.write_bytes(self.candidate.read_bytes()+b" ")
            return initial(args, **kwargs)

        self.project = changed
        with self.assertRaisesRegex(ValueError, "input changed"):
            self.compare()
        self.assertFalse(self.out.exists())
