import hashlib
import struct
import tempfile
import unittest
from copy import deepcopy
from pathlib import Path
from unittest.mock import patch

from harness import digest, read, write
from room_views import encoded
from structure import prepare, run, validate_reading


class StructureHostTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.strict, self.binary, self.packets, self.out = [
            self.root / name for name in ("strict.json", "spatial", "packets", "out.json")]
        self.binary.write_bytes(b"current engine")
        self.doc = dict(manifest={"without_replan.json": "a"*64}, tool_sha256="b"*64,
                        payload=[], evidence=[], rooms=[], runs=[], without_scene=[])
        for page, size in [("D1P1.png", (300, 200)), ("D1P2.png", (400, 250))]:
            image = self.root / page
            image.write_bytes(b"\x89PNG\r\n\x1a\n" + b"\0\0\0\rIHDR" + struct.pack(">II", *size))
            self.doc["manifest"][page] = digest(image)
        for rid, status in [("D1P1R1", "review"), ("D1P2R1", "ready"), ("D1P1R2", "conflict")]:
            plan = rid.partition("R")[0]
            label = "房间" + rid
            fields = dict(id=rid, plan_id=plan, page_sha256=self.doc["manifest"][plan+".png"],
                          label_sha256=hashlib.sha256(label.encode()).hexdigest(),
                          box=dict(x=.1, y=.25, width=.2, height=.5))
            self.doc["payload"].append(dict(fields, camera=dict(blockers=[]), replan=dict(locate={}, confirm={})))
            self.doc["evidence"].append(dict(id=rid, label=label, camera="第一次镜头定位"))
            report = dict(fields, status=status, issues=[], camera=dict(fov=90))
            if status == "ready":
                report["guidance"] = "原始指引"
            else:
                report["issues"] = [dict(status=status, code="camera_away", subject="door")]
            self.doc["rooms"].append(report)
        self.doc["without_replan"] = deepcopy(self.doc["rooms"])
        write(self.strict, self.doc)
        self.before = deepcopy(self.doc["rooms"])
        self.after = [dict(r, control=dict(mode="single", views=[r["camera"]])) for r in deepcopy(self.before)]
        self.after[0].update(status="ready", issues=[], guidance="复验通过")
        self.after[2]["control"] = dict(mode="hold", views=[])
        self.inputs = []
        mocked = patch("preflight.sandbox", side_effect=self.engine)
        mocked.start()
        self.addCleanup(mocked.stop)

    def engine(self, binary, rooms, mode):
        self.assertEqual((binary, mode), (self.binary, "--preflight"))
        self.inputs.append(deepcopy(rooms))
        return deepcopy(self.after if "structure" in rooms[0] else self.before)

    def prepare(self):
        prepare(self.strict, self.root, self.binary, self.packets)

    def answer(self):
        self.prepare()
        for role in ("detail", "survey2"):
            folder = self.packets / role
            rows = [dict(id="D1P1R1", facts=dict(clear_zones=[[1, 1, 299, 199]], screen="unknown",
                                                 partitions=[[[2, 3], [2, 101]]]), note="隔断端点可见"),
                    dict(id="D1P1R2", facts=dict(band=[80, 3, 220, 105], split_x=120, sink_side="right",
                                                 pair="shared" if role == "detail" else "unknown",
                                                 enclosure="glazing"), note="水槽在右侧")]
            write(folder / "answers.json", dict(role=role, packet_sha256=digest(folder / "packet.json"), rows=rows))

    def recheck(self):
        run(self.strict, self.packets, self.binary, self.out)

    def test_original_packets_full_pages_and_replay(self):
        self.answer()
        self.recheck()
        result = read(self.out)
        self.assertEqual(result["rooms"], self.after)
        self.assertEqual(result["without_structure"], self.before)
        self.assertEqual(result["tool_sha256"], digest(self.binary))
        self.assertEqual(result["manifest"]["without_structure.json"], digest(self.strict))
        self.assertEqual(self.inputs, [self.doc["payload"], self.doc["payload"], result["payload"]])
        self.assertNotIn("隔断端点可见", str(self.inputs))
        for key in ("without_replan", "runs", "without_scene"):
            self.assertEqual(result[key], self.doc[key])
        for page in ("D1P1.png", "D1P2.png"):
            self.assertEqual(digest(self.packets / "pages" / page), result["manifest"]["pages/"+page])
        self.assertEqual(result["payload"][1]["structure"], dict(width=400, height=250, detail={}, survey2={}))
        self.assertEqual(result["evidence"][1], self.doc["evidence"][1])
        for role in ("detail", "survey2"):
            folder = self.packets / role
            rows = [dict(id=r["id"], label=e["label"], page="D1P1.png", sha=r["page_sha256"], box=r["box"])
                    for r, e in zip(self.doc["payload"], self.doc["evidence"]) if r["id"] != "D1P2R1"]
            self.assertEqual((folder / "packet.json").read_bytes(),
                             encoded(dict(role=role, source=digest(self.strict), rows=rows)))
            for name in ("packet.json", "answers.json", "D1P1.png"):
                self.assertEqual(result["manifest"][role+"/"+name], digest(folder / name))
            for i, answer in zip((0, 2), read(folder / "answers.json")["rows"]):
                self.assertEqual(result["evidence"][i]["structure"][role], answer)
                self.assertEqual(result["payload"][i]["structure"][role], answer["facts"])
        for key in ("payload", "evidence"):
            for row in result[key]:
                row.pop("structure", None)
            self.assertEqual(result[key], self.doc[key])
        self.assertEqual(read(self.strict), self.doc)

    def test_both_steps_compare_the_complete_frozen_report(self):
        self.before[1]["camera"]["fov"] = True
        with self.assertRaises(ValueError):
            self.prepare()
        self.assertFalse(self.packets.exists())
        self.before = deepcopy(self.doc["rooms"])
        self.answer()
        self.before[0]["issues"][0]["subject"] = "other"
        with self.assertRaises(ValueError):
            self.recheck()
        self.assertFalse(self.out.exists())

    def test_source_engine_and_all_page_copies_are_bound(self):
        self.answer()
        for path in [self.strict, self.binary, self.packets / "survey2/packet.json",
                     self.packets / "pages/D1P1.png", self.packets / "pages/D1P2.png",
                     self.packets / "detail/D1P1.png", self.packets / "survey2/D1P1.png"]:
            with self.subTest(path=path):
                original = path.read_bytes()
                path.write_bytes(original + b" ")
                with self.assertRaises(ValueError):
                    self.recheck()
                path.write_bytes(original)
        self.assertTrue(all(batch == self.doc["payload"] for batch in self.inputs))
        self.assertFalse(self.out.exists())

    def test_wrong_labels_previous_structure_and_missing_source_page_are_rejected(self):
        for group, change in [("evidence", dict(label="错误标注")), ("payload", dict(structure={})),
                              ("payload", dict(camera={})), ("evidence", dict(structure={}))]:
            with self.subTest(group=group, change=change):
                doc = deepcopy(self.doc)
                doc[group][1].update(change)
                self.strict.write_bytes(encoded(doc))
                with self.assertRaises(ValueError):
                    self.prepare()
        self.strict.write_bytes(encoded(self.doc))
        (self.root / "D1P2.png").unlink()
        with self.assertRaises(ValueError):
            self.prepare()
        self.assertFalse(self.packets.exists())

    def test_invalid_readings_never_reach_enhanced_batch(self):
        self.answer()
        path = self.packets / "survey2/answers.json"
        source = read(path)
        bad = [dict(support="free"), dict(override="ready"), dict(screen=None), dict(pair="left"), dict(enclosure="glass"),
               dict(sink_side="shared"), dict(split_x=True), dict(split_x=300), dict(split_x=0),
               dict(band=[0, 0, 300, 1]), dict(band=[3, 3, 2, 4]), dict(band=[1, 1, 2, 1]),
               dict(clear_zones=[]), dict(clear_zones=[[0, 0, 1, 1]]*7), dict(clear_zones=[[0, 0, 1, 200]]),
               dict(clear_zones=[[0, 2.5, 3, 4]]), dict(partitions=[]), dict(partitions=[[[0, 0], [1, 1]]]*33),
               dict(partitions=[[[1, 1], [1, 1]]]), dict(partitions=[[[1, 1], [1, True]]]),
               dict(partitions=[[[1, 1]]]), dict(partitions=[[[1, -1], [1, 2]]])]
        for changes in [dict(id="D1P2R1"), dict(note="缺字"), dict(extra=True), *[dict(facts=f) for f in bad]]:
            with self.subTest(changes=changes):
                answer = deepcopy(source)
                answer["rows"][0].update(changes)
                path.write_bytes(encoded(answer))
                with self.assertRaises(ValueError):
                    self.recheck()
        self.assertTrue(all(batch == self.doc["payload"] for batch in self.inputs))
        self.assertFalse(self.out.exists())

    def test_each_fact_is_optional(self):
        for facts in [{}, dict(enclosure="railing"), dict(enclosure="solid"), dict(split_x=1),
                      dict(screen="opaque"), dict(screen="transparent"), dict(pair="separate"),
                      dict(sink_side="left"), dict(partitions=[[[0, 0], [299, 199]]])]:
            validate_reading(dict(id="one"), dict(id="one", facts=facts, note="图纸仍需核实"), (300, 200))

    def test_every_report_requires_control_and_ready_is_immutable(self):
        self.answer()
        original = deepcopy(self.after)
        for index, changes in [(0, dict(control=None)), (1, dict(guidance="换了指引")), (2, dict(control={})),
                               (0, dict(guidance="")), (2, dict(guidance="冲突不应有指引"))]:
            with self.subTest(changes=changes):
                self.after = deepcopy(original)
                self.after[index].update(changes)
                with self.assertRaises(ValueError):
                    self.recheck()
        self.assertFalse(self.out.exists())

    def test_control_mode_count_and_status_are_consistent(self):
        self.answer()
        for index, mode, count in [(0, "detail", 1), (0, "joint", 2), (0, "hold", 0),
                                   (0, "single", 0), (1, "single", 2), (2, "other", 0),
                                   (2, "single", 1), (2, "joint", 1), (2, "joint", 4),
                                   (2, "hold", 1), (2, "detail", 0), (2, "detail", 2),
                                   (2, "hold", None)]:
            with self.subTest(index=index, mode=mode, count=count):
                original = self.after[index]["control"]
                self.after[index]["control"] = dict(mode=mode, views=[{}]*count if count is not None else None)
                with self.assertRaises(ValueError):
                    self.recheck()
                self.after[index]["control"] = original
        self.assertFalse(self.out.exists())
        for mode, count in [("detail", 1), ("joint", 2), ("joint", 3), ("hold", 0)]:
            with self.subTest(mode=mode, count=count):
                self.after[2]["control"] = dict(mode=mode, views=[{}]*count)
                self.recheck()
                self.assertEqual(read(self.out)["rooms"], self.after)
                self.out.unlink()
