import unittest
from copy import deepcopy
from pathlib import Path
from unittest.mock import patch

from PIL import Image

import finish_studio_pair as pair


class ConsecutiveStudioTests(unittest.TestCase):
    def setUp(self):
        self.base = dict(id="place-V1-J1",room="place",camera={"FOV":78},contract_sha256="ledger",
                         whitebox_sha256="frozen",job_sha256="origin")
        self.row = dict(self.base,source_whitebox_sha256="frozen",whitebox_sha256="new clay",
                        frozen_job_sha256="origin",job_sha256="new job",scene_ready=True)

    def test_changed_scene_reuses_only_the_same_camera_and_source(self):
        pair.check_view(self.base,self.row,True)
        for field in ("room","id","camera","source_whitebox_sha256","contract_sha256","frozen_job_sha256"):
            altered=deepcopy(self.row)
            altered[field]="swapped"
            with self.assertRaises(ValueError):
                pair.check_view(self.base,altered,True)
        with self.assertRaises(ValueError):
            pair.check_view(self.base,dict(self.row,scene_ready=False),True)
        with self.assertRaises(ValueError):
            pair.check_view(self.base,self.row,False)

    def test_no_repeated_image_can_be_used_as_a_new_trial(self):
        old = {"one":dict(sha256="a"),"two":dict(sha256="b")}
        new = {"one":dict(sha256="c"),"two":dict(sha256="d")}
        pair.check_outputs(old,new)
        with self.assertRaises(ValueError):
            pair.check_outputs(old,dict(new,two=dict(sha256="a")))
        with self.assertRaises(ValueError):
            pair.check_outputs(old,{"one":new["one"]})

    def test_required_subjects_cannot_disappear_from_masks_or_inventory(self):
        row = dict(parts=["desk", "lamp"])
        items = [dict(id=i, required=True, scope="identifiable") for i in row["parts"]]
        masks = {"desk":"x", "lamp":"y"}
        pair.check_required(row, dict(components=items), masks)
        for subjects, files in ((items[:1], masks), (items, {"desk":"x"}),
                                ([items[0], dict(items[1], scope="unobservable")], masks)):
            with self.assertRaises(ValueError):
                pair.check_required(row, dict(components=subjects), files)

    def test_earlier_reference_cannot_be_a_copy_of_the_current_clay_batch(self):
        with self.assertRaisesRegex(ValueError, "duplicate clay"):
            pair.compare(".", "frozen", ".", "old", ".", "trial", ".", ".", ".", "trial")
        with self.assertRaisesRegex(ValueError, "duplicate clay"):
            pair.check_clay({"one": "x", "two": "y"}, {"one": "x", "two": "y"})
        pair.check_clay({"one": "x", "two": "y"}, {"one": "x", "two": "z"})

    def test_plain_studio_does_not_pair_an_engineering_clay_with_detailed_ids(self):
        key = self.base["id"]
        plain = dict(self.row, whitebox_sha256=self.base["whitebox_sha256"])
        with patch.object(pair.studio, "jobs", return_value={key: (plain, {})}), \
                patch.object(pair, "read_file", return_value=b'{"prepared_sha256":"test"}'):
            args = (Path("."), "batch", {key: self.base}, "test")
            self.assertEqual(pair._bound(*args), {key: "frozen"})
            with self.assertRaisesRegex(ValueError, "derived scene"):
                pair._bound(*args, require_scene=True)

    def test_moving_a_chair_tracks_its_own_physical_index_not_the_new_occupant(self):
        frozen = Image.new("I", (3, 1))
        frozen.putdata([4097, 4097, 2])
        earlier = Image.new("I", (3, 1))
        earlier.putdata([2, 0, 4097])
        mask = Image.new("L", frozen.size)
        mask.putdata([255, 255, 0])
        index, actual = pair.calibrated_mask(frozen, mask, earlier)
        self.assertEqual(index, 4097)
        self.assertEqual(actual.tobytes(), bytes([0, 0, 255]))
        for bad in ([255, 0, 0], [255, 0, 255], [0, 0, 0]):
            mask.putdata(bad)
            with self.assertRaises(ValueError):
                pair.calibrated_mask(frozen, mask, earlier)
