import hashlib
import struct
import tempfile
import unittest
from copy import deepcopy
from pathlib import Path
from unittest.mock import patch

from harness import digest, read, write
from replan import prepare, run
from room_views import encoded


class ReplanHostTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.strict, self.binary, self.packets, self.out = [
            self.root / name for name in ("strict.json", "spatial", "packets", "out.json")]
        self.binary.write_bytes(b"current tool")
        self.page = self.root / "D1P1.png"
        self.page.write_bytes(b"\x89PNG\r\n\x1a\n" + b"\0"*4 + b"IHDR" + struct.pack(">II", 300, 200))
        self.doc = dict(manifest={self.page.name: digest(self.page)}, tool_sha256="a"*64,
                        payload=[], evidence=[], rooms=[], runs=[{"note": "原始共享段"}], without_scene=[])
        for i, status in enumerate(("review", "ready", "conflict"), 1):
            label = "房间" + str(i)
            fields = dict(id="D1P1R"+str(i), plan_id="D1P1", page_sha256=digest(self.page),
                          label_sha256=hashlib.sha256(label.encode()).hexdigest(),
                          box=dict(x=.1, y=.25, width=.2, height=.5))
            self.doc["payload"].append(dict(fields, facing="b", camera=dict(fov=90, blockers=[]),
                                                plan=dict(walls=["solid"]*4)))
            self.doc["evidence"].append(dict(id=fields["id"], label=label, plan="原始纸面记录"))
            report = dict(fields, status=status, issues=[])
            if status == "ready":
                report["guidance"] = "已通过"
            else:
                report["issues"] = [dict(status=status, code="camera_away", subject="door")]
            self.doc["rooms"].append(report)
        write(self.strict, self.doc)
        self.inputs = []
        self.before = deepcopy(self.doc["rooms"])
        self.after = deepcopy(self.before)
        self.after[0].update(status="ready", issues=[], guidance="复验通过", replan={"trace": []})
        mocked = patch("preflight.sandbox", side_effect=self.engine)
        mocked.start()
        self.addCleanup(mocked.stop)

    def engine(self, binary, rooms, mode):
        self.assertEqual((binary, mode), (self.binary, "--preflight"))
        self.inputs.append(deepcopy(rooms))
        return deepcopy(self.after if "replan" in rooms[0] else self.before)

    def prepare(self):
        prepare(self.strict, self.root, self.binary, self.packets)

    def answer(self):
        self.prepare()
        for role in ("locate", "confirm"):
            folder = self.packets / role
            rows = [dict(id="D1P1R1", facts=dict(left="mixed" if role == "locate" else "solid",
                                                 bath_door=[98, 106], screen="unknown"), note="原图左边有墙"),
                    dict(id="D1P1R3", facts={}, note="图上无法确定")]
            write(folder / "answers.json", dict(role=role, packet_sha256=digest(folder / "packet.json"), rows=rows))

    def recheck(self):
        run(self.strict, self.packets, self.binary, self.out)

    def test_blind_packets_and_reproducible_recheck(self):
        self.answer()
        self.recheck()
        result = read(self.out)
        for role in ("locate", "confirm"):
            folder = self.packets / role
            rows = [dict(id=r["id"], label=e["label"], page=self.page.name, sha=digest(self.page), box=r["box"])
                    for r, e in zip(self.doc["payload"], self.doc["evidence"]) if r["id"] != "D1P1R2"]
            self.assertEqual((folder / "packet.json").read_bytes(),
                             encoded(dict(role=role, source=digest(self.strict), rows=rows)))
            for name in ("answers.json", "packet.json", self.page.name):
                self.assertEqual(result["manifest"][role+"/"+name], digest(folder / name))
            for i, answer in zip((0, 2), read(folder / "answers.json")["rows"]):
                self.assertEqual(result["evidence"][i]["replan"][role], answer)
                self.assertEqual(result["payload"][i]["replan"][role], answer["facts"])
        self.assertEqual(self.inputs, [self.doc["payload"], self.doc["payload"], result["payload"]])
        self.assertNotIn("原图左边有墙", str(self.inputs))
        self.assertEqual(result["tool_sha256"], digest(self.binary))
        self.assertEqual(result["manifest"]["without_replan.json"], digest(self.strict))
        self.assertEqual(result["without_replan"], self.before)
        self.assertEqual(result["rooms"], self.after)
        for key in ("runs", "without_scene"):
            self.assertEqual(result[key], self.doc[key])
        for key in ("payload", "evidence"):
            self.assertEqual(result[key][1], self.doc[key][1])
            for row in result[key]:
                row.pop("replan", None)
            self.assertEqual(result[key], self.doc[key])
        self.assertEqual(read(self.strict), self.doc)

    def test_stale_baseline_in_either_step(self):
        self.before[0]["issues"][0]["code"] = "other"
        with self.assertRaises(ValueError):
            self.prepare()
        self.assertFalse(self.packets.exists())
        self.before = deepcopy(self.doc["rooms"])
        self.answer()
        self.before[1]["guidance"] = "旧版意见"
        with self.assertRaises(ValueError):
            self.recheck()
        self.assertFalse(self.out.exists())

    def test_original_bytes_and_both_page_copies_are_bound(self):
        self.answer()
        for path in [self.strict, self.packets / "locate/packet.json",
                     self.packets / "confirm/D1P1.png", self.packets / "locate/D1P1.png"]:
            original = path.read_bytes()
            path.write_bytes(original + b" ")
            with self.assertRaises(ValueError):
                self.recheck()
            path.write_bytes(original)
        self.assertFalse(self.out.exists())

    def test_changed_source_page_or_label_rejected(self):
        self.doc["evidence"][0]["label"] = "别的房间"
        self.strict.write_bytes(encoded(self.doc))
        with self.assertRaises(ValueError):
            self.prepare()
        self.doc["evidence"][0]["label"] = "房间1"
        self.strict.write_bytes(encoded(self.doc))
        self.page.write_bytes(b"wrong page")
        with self.assertRaises(ValueError):
            self.prepare()

    def test_unknown_fields_bad_points_and_mixed_rooms_never_reach_tool(self):
        self.answer()
        path = self.packets / "confirm/answers.json"
        source = read(path)
        invalid = [dict(prompt="extra"), dict(left="corridor"), dict(fixture=1), dict(screen=None),
                   dict(lower=["mixed"]), dict(bath_door="unknown"), dict(bath_door=[100, True]),
                   dict(suite_door=[1, 2, 3]), dict(wet_door=[-1, 2]), dict(cabinet_point=[300, 2]),
                   dict(wardrobe_point=[100, 200]), dict(bath_door=[1.5, 2]),
                   dict(entry_zone="corridor"), dict(desk_screen_start=[300, 199]),
                   dict(desk_screen_end=[1]), dict(bath_jamb_start=[0, 200]), dict(bath_jamb_end=False)]
        for patch_row in [dict(id="D1P1R2"), dict(note=""), dict(extra="text"), *[dict(facts=f) for f in invalid]]:
            with self.subTest(row=patch_row):
                answer = deepcopy(source)
                answer["rows"][0].update(patch_row)
                path.write_bytes(encoded(answer))
                with self.assertRaises(ValueError):
                    self.recheck()
        self.assertTrue(all(rooms == self.doc["payload"] for rooms in self.inputs))
        self.assertFalse(self.out.exists())

    def test_all_point_types_and_wall_directions_are_forwarded(self):
        self.answer()
        path = self.packets / "locate/answers.json"
        answer = read(path)
        facts = dict(upper="solid", lower="mixed", right="solid", left="unknown",
                     bath_door=[1, 2], wet_door=[0, 0], suite_door=[299, 199],
                     cabinet_point=[1, 199], wardrobe_point=[299, 0], entry_zone="around_end",
                     bath_jamb_start=[1, 1], bath_jamb_end=[2, 1],
                     desk_screen_start=[1, 2], desk_screen_end=[2, 2])
        answer["rows"][0]["facts"] = facts
        path.write_bytes(encoded(answer))
        self.recheck()
        self.assertEqual(read(self.out)["payload"][0]["replan"]["locate"], facts)

    def test_empty_fixture_conflicts_with_known_equipment_only(self):
        self.answer()
        path = self.packets / "locate/answers.json"
        answer = read(path)
        equipment = dict(sink="center", wardrobe="left", gym_order="treadmill_first", laundry="shared_left",
                         wet_partition="internal", cabinet_point=[0, 0], wardrobe_point=[1, 1], wet_door=[2, 2])
        for key, value in equipment.items():
            with self.subTest(field=key):
                answer["rows"][0]["facts"] = {"fixture": "empty", key: value}
                path.write_bytes(encoded(answer))
                with self.assertRaises(ValueError):
                    self.recheck()
                self.assertFalse(self.out.exists())
        answer["rows"][0]["facts"] = dict(fixture="empty", sink="unknown", entry_zone="unknown")
        path.write_bytes(encoded(answer))
        self.recheck()
        self.assertEqual(read(self.out)["payload"][0]["replan"]["locate"], answer["rows"][0]["facts"])

    def test_frozen_scene_requires_explicit_blockers_even_for_ready_rooms(self):
        for camera in [None, {}, {"blockers": None}, {"blockers": False}]:
            with self.subTest(camera=camera):
                room = self.doc["payload"][1]
                if camera is None:
                    del room["camera"]
                else:
                    room["camera"] = camera
                self.strict.write_bytes(encoded(self.doc))
                with self.assertRaises(ValueError):
                    self.prepare()
                self.assertFalse(self.packets.exists())

    def test_ready_report_must_be_identical(self):
        self.answer()
        self.after[1]["guidance"] = "仍通过但已更改镜位"
        with self.assertRaises(ValueError):
            self.recheck()
        self.assertFalse(self.out.exists())

    def test_ready_neighbor_read_only_witness(self):
        self.before[2]["issues"] = [dict(status="conflict", code="anchor_extra", subject="door")]
        self.doc["rooms"] = self.before
        self.doc["payload"][2]["plan"] = dict(walls=["open", "solid", "solid", "solid"],
                                               neighbors=[dict(wall="a", id="D1P1R2")])
        self.strict.write_bytes(encoded(self.doc))
        self.prepare()
        expected = [r["id"] for r in self.doc["payload"]]
        for role in ("locate", "confirm"):
            folder = self.packets / role
            packet = read(folder / "packet.json")
            self.assertEqual([r["id"] for r in packet["rows"]], expected)
            rows = [dict(id=rid, facts=dict(door="corridor"), note="走道处有房门") for rid in expected]
            write(folder / "answers.json", dict(role=role, packet_sha256=digest(folder / "packet.json"), rows=rows))
        self.recheck()
        result = read(self.out)
        self.assertEqual(result["payload"][1]["replan"]["locate"], {"door": "corridor"})
        self.assertEqual(result["rooms"][1], self.before[1])

    def test_other_conflicts_or_sides_do_not_enlist_witnesses(self):
        from replan import baseline
        self.doc["rooms"] = self.before
        for code, subject, wall, edge in [("anchor_extra", "bed", "a", "open"),
                                           ("anchor_side", "door", "a", "open"),
                                           ("anchor_extra", "door", "b", "open"),
                                           ("anchor_extra", "door", "a", "solid")]:
            with self.subTest(code=code, subject=subject, wall=wall, edge=edge):
                self.before[2]["issues"] = [dict(status="conflict", code=code, subject=subject)]
                self.doc["payload"][2]["plan"] = dict(walls=[edge]*4, neighbors=[dict(wall=wall, id="D1P1R2")])
                self.strict.write_bytes(encoded(self.doc))
                _, _, _, rows = baseline(self.strict, self.binary)
                self.assertEqual([r["id"] for r in rows], ["D1P1R1", "D1P1R3"])

    def test_no_ready_regression(self):
        self.answer()
        del self.after[1]["guidance"]
        self.after[1].update(status="review", issues=self.before[0]["issues"])
        with self.assertRaises(ValueError):
            self.recheck()
        self.assertFalse(self.out.exists())
