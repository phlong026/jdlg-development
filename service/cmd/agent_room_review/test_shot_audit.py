"""Synthetic visual readings only. No customer plans or real generation."""
import tempfile
import unittest
from pathlib import Path
from copy import deepcopy

from harness import digest, read, write
from shot_audit import prepare, score


class ShotAuditTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.base = Path(tmp.name)
        self.out = self.base/"blind"
        self.spec = []
        self.images = {}
        for n in (1,2):
            fields = {}
            for mode in ("white","old","new"):
                key = mode if mode=="old" else mode+str(n)
                f = self.base/(key+".png")
                f.write_bytes(b"\x89PNG\r\n\x1a\n"+key.encode())
                fields[mode] = f
                self.images[digest(f)] = key
            self.spec.append(dict(id=f"V{n}",room="PrivateRoom",parts=[11,11+n],subjects=["desk","window" if n==1 else "table"],**fields))
        prepare(self.spec,self.out)

    def answer(self,change=lambda role,key,row:None):
        for role in ("first","second"):
            d = self.out/role
            packet = read(d/"packet.json")
            self.assertNotIn("PrivateRoom",str(packet))
            self.assertEqual(len(packet["rows"]),5)
            rows = []
            for q in packet["rows"]:
                key = self.images[digest(d/q["file"])]
                self.assertEqual(set(q["subjects"]),{"desk","window","table"})
                r = dict(id=q["id"],vanishing="left",windows=1,doors=0,
                         items={"desk":[70,60,"right"],"window":[25,30,"back"],"table":[10,90,"free"]},
                         finishes={"desk":"wood"},note="左有纵深，书桌在右")
                change(role,key,r)
                rows.append(r)
            write(d/"answers.json",dict(role=role,packet_sha256=digest(d/"packet.json"),rows=rows))

    def test_joint_single_old_two_views(self):
        self.answer()
        result = score(self.spec,self.out)
        self.assertEqual(result["summary"]["old_images"],1)
        self.assertEqual(result["summary"]["rooms"],1)
        self.assertEqual(result["summary"]["after"],result["summary"]["compared"])
        self.assertEqual(result["joint"][0]["status"],"aligned")
        self.assertEqual(result["joint"][0]["shared"],["desk"])
        self.assertTrue(all(row["after"]["status"]=="aligned" for row in result["rows"]))

    def test_shift_and_opposite_order(self):
        def change(role,key,row):
            if key=="old":
                row["vanishing"]="right"
                row["items"]["desk"]=[5,68,"left"]
                row["doors"]=1
        self.answer(change)
        result = score(self.spec,self.out)
        before = result["rows"][0]["before"]
        self.assertEqual(before["status"],"drift")
        self.assertGreater(result["summary"]["after"],result["summary"]["before"])
        self.assertGreaterEqual(before["conflicts"],5)
        self.assertIn("不同机位"," ".join(result["rows"][0]["explain"]))

    def test_failure_to_see_not_treated_as_wrong_architecture(self):
        def change(role,key,row):
            if key=="new1":
                row["items"]["desk"] = "?"
                row["finishes"] = {}
        self.answer(change)
        result = score(self.spec,self.out)
        after = result["rows"][0]["after"]
        self.assertEqual(after["status"],"uncertain")
        self.assertEqual(after["conflicts"],0)
        self.assertLess(after["compared"],after["total"])
        self.assertLess(result["summary"]["compared"],result["summary"]["total"])
        self.assertEqual(result["joint"][0]["status"],"uncertain")

    def test_reader_disagreement_and_finish_conflict(self):
        def change(role,key,row):
            if role=="second" and key=="new1":
                row["items"]["window"] = [71,23,"right"]
            if key=="new2":
                row["finishes"]["desk"] = "dark"
        self.answer(change)
        result = score(self.spec,self.out)
        self.assertEqual(result["rows"][0]["after"]["status"],"uncertain")
        self.assertEqual(result["joint"][0]["status"],"drift")

    def test_no_credit_for_missing_target(self):
        def change(role,key,row):
            if key=="new1":
                row["items"]["desk"] = 0
                row["finishes"] = {}
        self.answer(change)
        result = score(self.spec,self.out)
        self.assertEqual(result["rows"][0]["after"]["status"],"drift")
        self.assertGreater(result["rows"][0]["after"]["conflicts"],0)

    def test_wrong_binding_and_changed_image(self):
        self.answer()
        for field in ("id","room","subjects","white"):
            bad=deepcopy(self.spec)
            bad[0][field] = dict(id="V3", room="Other", subjects=["window"],white=bad[1]["white"])[field]
            with self.assertRaises(ValueError):
                score(bad,self.out)
        path = self.out/"first"
        (path/read(path/"packet.json")["rows"][0]["file"]).write_bytes(b"changed")
        with self.assertRaises(ValueError):
            score(self.spec,self.out)

    def test_duplicate_result_cannot_count_as_two_jobs(self):
        self.spec[1]["new"]=self.spec[0]["new"]
        with self.assertRaises(ValueError):
            prepare(self.spec,self.base/"bad")

    def test_bad_answer(self):
        self.answer()
        path = self.out/"first"/"answers.json"
        base = read(path)
        for change in (dict(windows=True),dict(vanishing="north"),dict(items={}),
                       dict(items=dict(desk=[False,22,"free"],window=0,table=0))):
            bad = deepcopy(base)
            bad["rows"][0].update(change)
            path.unlink()
            write(path,bad)
            with self.assertRaises(ValueError):
                score(self.spec,self.out)

    def test_two_distinct_desks_are_not_one_landmark(self):
        self.spec[1]["parts"][0] = 52
        self.out=self.base/"mixed"
        prepare(self.spec,self.out)
        self.answer()
        report = score(self.spec,self.out)
        self.assertEqual(report["joint"][0]["shared"],[])
        self.assertFalse(report["joint"][0]["connected"])
        self.assertEqual(report["rows"][0]["after"]["ambiguous"],["desk"])

    def test_two_readers_cannot_certify_a_shared_anchor_that_moved(self):
        def move(role,key,row):
            if key=="new2":
                row["items"]["desk"]=[3,20,"left"]
        self.answer(move)
        report = score(self.spec,self.out)
        self.assertEqual(report["joint"][0]["status"],"drift")

    def test_two_absences_or_unknown_depth_are_never_positive_matches(self):
        def obscure(role,key,row):
            row["items"]["desk"] = 0
            row["finishes"] = {}
            row["vanishing"] = "?"
        self.answer(obscure)
        report = score(self.spec,self.out)
        for item in report["rows"]:
            checks = {q["key"]:q["result"] for q in item["after"]["checks"]}
            self.assertEqual(checks["desk.seen"],"unknown")
            self.assertEqual(checks["vanishing"],"unknown")

    def test_stale_or_swapped_answers_fail(self):
        self.answer()
        path = self.out/"first"/"answers.json"
        path.write_bytes((self.out/"second"/"answers.json").read_bytes())
        with self.assertRaises(ValueError):
            score(self.spec,self.out)
