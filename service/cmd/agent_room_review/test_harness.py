import tempfile
import unittest
from copy import deepcopy
from pathlib import Path
from unittest.mock import patch

import harness
from boundaries import boundary_packets
from harness import collect, decode, digest, make_packets, parse, write


class HarnessTests(unittest.TestCase):
    def setUp(self):
        self.item = dict(id="D1P1R1", label="A", kind="room_render", status="completed",
                         plan_id="D1P1", box=dict(x=0.1, y=0.2, width=0.5, height=0.4))
        self.receipt = dict(pages=[1], targets=[dict(ID="D1P1R1", Label="A", SHA256="a"*64)],
                            room_replay=dict(items=[self.item]))
        self.cards = {"D1P1R1": [
            dict(key="门洞", kind="structure", facing="", plan="平面题", render="视图题",
                 plan_choices=["有", "无"], render_choices=["有", "无"])
        ]}

    def packets(self):
        return make_packets(self.receipt, self.cards, {"D1P1": "b"*64})

    def test_blind(self):
        packets = self.packets()
        self.assertNotIn("平面题", str(packets["render"]))
        self.assertNotIn("视图题", str(packets["plan"]))
        self.assertNotIn("box", str(packets["review"]))
        self.assertNotEqual(packets["render"], packets["review"])

    def test_missing_and_duplicate_room(self):
        with self.assertRaisesRegex(ValueError, "question coverage"):
            make_packets(self.receipt, {}, {})
        self.receipt["room_replay"]["items"].append(self.item)
        with self.assertRaisesRegex(ValueError, "duplicate rooms"):
            self.packets()

    def test_duplicate_keys(self):
        with self.assertRaises(ValueError):
            parse('{"a": 1,"a":2}')

    def test_invalid_box(self):
        self.item["box"]["width"] = 1
        with self.assertRaises(ValueError):
            self.packets()

    def test_reject_stale_wrong_room_and_extra(self):
        packet = self.packets()["render"]
        doc = dict(role="render", packet_sha256="d", rooms=[
            dict(id="D1P1R1", answers=[dict(choice="A", evidence="可见完整入口")])
        ])
        for kind in ("sha", "room", "extra", "role", "invalid", "evidence", "missing"):
            bad = deepcopy(doc)
            row = bad["rooms"][0]
            if kind == "sha":
                bad["packet_sha256"] = "x"
            elif kind == "room":
                row["id"] = "D1P1R2"
            elif kind == "extra":
                row["answers"] *= 2
            elif kind == "role":
                bad["role"] = "review"
            elif kind == "invalid":
                row["answers"][0]["choice"] = "Y"
            elif kind == "evidence":
                row["answers"][0]["evidence"] = ""
            else:
                bad["rooms"].clear()
            with self.assertRaises(ValueError, msg=kind):
                decode(packet, "d", bad)
        self.assertEqual(decode(packet, "d", doc)[0][0]["value"], "有")

    def test_boundary_does_not_depend_on_room_label_or_answers(self):
        self.assertEqual(boundary_packets(self.packets())["wall"]["rooms"], [])
        self.cards["D1P1R1"][0].update(key="未知房型", plan_choices=["室内", "室外"],
                                     render_choices=["室内", "室外"])
        extra = boundary_packets(self.packets())
        self.assertEqual([r["id"] for r in extra["wall"]["rooms"]], ["D1P1R1"])
        self.assertNotIn("平面题", str(extra["edge"]))
        self.assertNotIn("视图题", str(extra["wall"]))

    def test_plan_page_substitution(self):
        with tempfile.TemporaryDirectory() as tmp:
            case = Path(tmp)
            blind = case/"blind"
            blind.mkdir()
            (case/"input.pdf").write_bytes(b"original document")
            self.receipt["input_sha256"] = digest(case/"input.pdf")
            write(case/"receipt.json", self.receipt)
            write(case/"questions.json", self.cards)
            manifest = {p.name: digest(p) for p in case.iterdir() if p.is_file()}
            (blind/"D1P1.png").write_bytes(b"page 1")
            manifest["D1P1.png"] = digest(blind/"D1P1.png")
            write(blind/"manifest.json", manifest)
            (blind/"D1P1.png").write_bytes(b"page 2")
            with self.assertRaisesRegex(ValueError, "page changed"):
                collect(case, blind)

    def test_shower_end_is_included(self):
        self.cards["D1P1R1"][0].update(plan="尽端有无窗", plan_choices=["有窗", "无窗"],
                                     render="尽端墙", render_choices=["实墙与壁龛", "有窗", "连续实墙", "玻璃门"])
        for role, packet in boundary_packets(self.packets()).items():
            self.assertEqual(len(packet["rooms"]), 1, role)

    def test_comparison_preserves_full_batch_and_evidence(self):
        inputs = [dict(id=r, facts=[dict(edge={"kind": "span"})]) for r in ("A", "B")]
        records = [dict(id=r["id"], observations=["source"]) for r in inputs]

        def tool(binary, rooms):
            return [dict(id=r["id"], extra="edge" in r["facts"][0]) for r in rooms]

        with patch.object(harness, "collect", return_value=(inputs, records, {"test": "ok"})), \
                patch.object(harness, "geometry", side_effect=tool), \
                patch.object(harness, "digest", return_value="fixed"), patch.object(harness, "write") as save:
            harness.review(None, None, None, "out", compare=True)
        data = save.call_args.args[1]
        self.assertEqual([r["id"] for r in data["rooms"]], ["A", "B"])
        self.assertEqual(data["manifest"], {"test": "ok"})
        self.assertTrue(all(r["extra"] and r["observations"] for r in data["rooms"]))
        self.assertFalse(any(r["extra"] for r in data["without_boundaries"]))
