import json
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from harness import digest, read, write
from preflight import load_preflight, run


class OrderReviewTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.orders = self.root / "orders"
        self.out = self.root / "result.json"
        inputs = self.root / "inputs"
        inputs.mkdir()
        self.image = inputs / "D1P1.jpg"
        self.image.write_bytes(b"original")
        (inputs / "D1P2.png").write_bytes(b"unused")
        self.binary = self.root / "geometry"
        self.binary.write_bytes(b"test binary")
        target = dict(id="D1P1R1", label="厨房", plan_id="D1P1", facing="a",
                      page_sha256=digest(self.image), box=dict(x=0, y=0, width=1, height=1))
        write(inputs / "rooms.json", [target])
        for role, a, d in (("plan", "a", "d"), ("shot", "front", "left")):
            anchors = [dict(kind=k, wall=w, count=1, position="start")
                       for k, w in (("window", d), ("sink", a), ("dryer", a), ("washer", a), ("cooktop", d))]
            observation = dict(id=target["id"], walls=["solid"] * 4, anchors=anchors, note="独立观察记录")
            write(self.root / (role + ".answers.json"),
                  dict(role=role, packet_sha256=digest(inputs / "rooms.json"), rooms=[observation]))
        rooms, _, _ = load_preflight(self.root)
        issues = [dict(status="review", code="position_estimate", subject="window"),
                  dict(status="review", code="order_unknown", subject="washer/dryer")]
        self.report = dict(rooms[0], status="review", issues=issues)
        self.readings = [[["washer", "dryer"], ["sink"]], [["window"], ["cooktop"]]]

    def prepare(self):
        with patch("preflight.sandbox", return_value=[self.report]) as engine:
            run(self.root, self.binary, self.root / "before.json", prepare_orders=self.orders)
            self.assertEqual(engine.call_count, 1)

    def answer(self):
        self.prepare()
        for role in ("layout", "verify"):
            folder = self.orders / role
            rows = [dict(id="D1P1R1", wall=w, relation="ordered", groups=g, evidence=role + "的原图证据")
                    for w, g in zip(("a", "d"), self.readings)]
            write(folder / "answers.json",
                  dict(role=role, packet_sha256=digest(folder / "packet.json"), rows=rows))

    def collect(self, second=None):
        with patch("preflight.sandbox", side_effect=[[self.report], [self.report] if second is None else second]) as engine:
            run(self.root, self.binary, self.out, orders=self.orders)
        self.assertEqual(engine.call_count, 2)
        self.assertNotIn("orders", engine.call_args_list[0].args[1][0])
        result = read(self.out)
        self.assertEqual(engine.call_args.args[1], result["payload"])
        self.assertNotIn("原图证据", str(result["payload"]))
        return result

    def reject(self):
        with patch("preflight.sandbox", return_value=[self.report]) as engine:
            with self.assertRaises(ValueError):
                run(self.root, self.binary, self.out, orders=self.orders)
        self.assertEqual(engine.call_count, 1)
        self.assertFalse(self.out.exists())

    def test_prepare_reproducible_minimal_packets_without_overwrite(self):
        self.prepare()
        with patch("preflight.sandbox", return_value=[self.report]):
            run(self.root, self.binary, self.out)
            self.assertEqual(read(self.out), read(self.root / "before.json"))
            with self.assertRaises((ValueError, FileExistsError)):
                run(self.root, self.binary, self.root / "other.json", prepare_orders=self.orders)
        self.assertFalse((self.root / "other.json").exists())
        for role in ("layout", "verify"):
            folder = self.orders / role
            self.assertEqual({p.name for p in folder.iterdir()}, {"packet.json", self.image.name})
            self.assertEqual(digest(folder / self.image.name), digest(self.image))
            rows = [dict(id="D1P1R1", label="厨房", box=self.report["box"], page=self.image.name,
                         sha=digest(self.image), wall=w, items=items)
                    for w, items in (("a", ["dryer", "sink", "washer"]), ("d", ["cooktop", "window"]))]
            sources = {"rooms.json": digest(self.root / "inputs/rooms.json"),
                       "plan.answers.json": digest(self.root / "plan.answers.json"),
                       "shot.answers.json": digest(self.root / "shot.answers.json")}
            self.assertEqual((folder / "packet.json").read_bytes(),
                             json.dumps(dict(role=role, sources=sources, rows=rows), ensure_ascii=False, indent=2).encode())

    def test_other_issues_and_unpositioned_anchors_are_not_candidates(self):
        self.report["issues"].append(dict(status="review", code="position_unknown", subject="sink"))
        self.prepare()
        self.assertEqual(read(self.orders / "layout/packet.json")["rows"], [])
        self.assertFalse((self.orders / "layout" / self.image.name).exists())
        self.report["issues"].pop()
        path = self.root / "plan.answers.json"
        value = read(path)
        del value["rooms"][0]["anchors"][0]["position"]
        path.write_text(json.dumps(value))
        with patch("preflight.sandbox", return_value=[self.report]):
            run(self.root, self.binary, self.out, prepare_orders=self.root / "other")
        rows = read(self.root / "other/layout/packet.json")["rows"]
        self.assertEqual([row["wall"] for row in rows], ["a"])

    def test_both_ordered_readings_forwarded_even_if_they_disagree(self):
        self.answer()
        path = self.orders / "verify/answers.json"
        value = read(path)
        value["rows"][1]["groups"].reverse()
        path.write_text(json.dumps(value))
        result = self.collect()
        self.assertEqual(result["payload"][0]["orders"], [
            dict(wall="a", layout=self.readings[0], verify=self.readings[0]),
            dict(wall="d", layout=self.readings[1], verify=self.readings[1][::-1])])
        for role in ("layout", "verify"):
            for file in ("packet.json", "answers.json"):
                self.assertEqual(result["manifest"][role + "/" + file], digest(self.orders / role / file))
            self.assertEqual(result["evidence"][0]["orders"][0][role]["evidence"], role + "的原图证据")

    def test_single_offset_or_unknown_retains_evidence_but_omits_orders(self):
        self.answer()
        for i, (role, relation) in enumerate((("layout", "offset"), ("verify", "unknown"))):
            path = self.orders / role / "answers.json"
            value = read(path)
            value["rows"][i].update(relation=relation, groups=[])
            path.write_text(json.dumps(value))
        result = self.collect()
        self.assertNotIn("orders", result["payload"][0])
        self.assertEqual(result["evidence"][0]["orders"][0]["layout"]["relation"], "offset")
        self.assertEqual(result["evidence"][0]["orders"][1]["verify"]["relation"], "unknown")

    def test_reject_modified_packet_even_if_answer_is_rebound_or_copy_changed(self):
        self.answer()
        folder = self.orders / "verify"
        packet, answer = folder / "packet.json", folder / "answers.json"
        raw, original = packet.read_bytes(), answer.read_bytes()
        for modified in (raw + b"\n", raw.replace(b"washer", b"window"), (self.orders / "layout/packet.json").read_bytes()):
            packet.write_bytes(modified)
            answer.write_text(json.dumps(dict(read(answer), packet_sha256=digest(packet))))
            self.reject()
        packet.write_bytes(raw)
        answer.write_bytes(original)
        (folder / self.image.name).write_bytes(b"replaced page")
        self.reject()

    def test_strict_answers_and_groups(self):
        self.answer()
        path = self.orders / "layout/answers.json"
        original = read(path)
        row, other = original["rows"]
        changes = [dict(role="verify"), dict(extra=True), dict(packet_sha256="0" * 64),
                   dict(rows=[row]), dict(rows=[other, row]), dict(rows=[row, row])]
        for change in (dict(wall="b"), dict(id="D1P1R9"), dict(prompt="bad"), dict(evidence=" "),
                       dict(evidence=123), dict(evidence="隐蔽\n换行"), dict(relation="other"),
                       dict(relation="unknown"), dict(relation="offset"), dict(groups=[]),
                       dict(groups=[["washer"], ["dryer"]]), dict(groups=[["dryer", "washer"], ["sink"]]),
                       dict(groups=[["sink", "dryer"], ["washer"]]), dict(groups=[["washer"], ["dryer"], ["sink"], ["sink"]]),
                       dict(groups=[["washer"], ["dryer"], ["window"]]), dict(groups=[["washer"], ["dryer"], [3]]),
                       dict(groups=[["washer", "dryer"], "sink"]), dict(groups=None)):
            changes.append(dict(rows=[dict(row, **change), other]))
        for change in changes:
            with self.subTest(change=change):
                path.write_text(json.dumps(dict(original, **change)))
                self.reject()
        path.write_text(json.dumps(original).replace('{"role":', '{"role":"layout","role":', 1))
        self.reject()

    def test_reject_ambiguous_or_linked_order_page(self):
        self.answer()
        folder = self.orders / "layout"
        extra = folder / "D1P1.png"
        extra.write_bytes(self.image.read_bytes())
        self.reject()
        extra.unlink()
        copied = folder / self.image.name
        copied.unlink()
        copied.symlink_to(self.image)
        self.reject()

    def test_no_packet_created_for_existing_output_or_conflicting_modes(self):
        self.out.write_bytes(b"keep")
        with patch("preflight.sandbox", return_value=[self.report]):
            with self.assertRaises(ValueError):
                run(self.root, self.binary, self.out, prepare_orders=self.orders)
            with self.assertRaises(ValueError):
                run(self.root, self.binary, self.root / "unused", prepare_orders=self.orders, orders=self.root)
        self.assertEqual(self.out.read_bytes(), b"keep")
        self.assertFalse(self.orders.exists())

    def test_second_pass_validated_before_output(self):
        self.answer()
        missing_id = self.report.copy()
        del missing_id["id"]
        for reports in ([], [dict(self.report, page_sha256="0"*64)], [dict(self.report, guidance="违规指引")],
                        [missing_id], [None], 1):
            with self.subTest(reports=reports), self.assertRaises(ValueError):
                self.collect(reports)
            self.assertFalse(self.out.exists())

    def test_one_unresolved_wall_blocks_entire_room_with_repeated_windows(self):
        # A single disputed window can also select a second wall with a window.
        # Its offset segment must not disappear when the first wall is resolved.
        for role, side in (("plan", "a"), ("shot", "front")):
            path = self.root / (role + ".answers.json")
            data = read(path)
            anchors = data["rooms"][0]["anchors"]
            anchors[:] = [a for a in anchors if a["kind"] not in ("washer", "dryer")]
            anchors.append(dict(kind="window", wall=side, count=1,
                                position="middle" if role == "plan" else "end"))
            path.write_text(json.dumps(data))
        self.report["issues"] = [dict(status="review", code="position_estimate", subject="window")]
        self.readings[0] = [["sink"], ["window"]]
        self.answer()
        path = self.orders / "verify/answers.json"
        for relation in ("offset", "unknown"):
            value = read(path)
            value["rows"][1].update(relation=relation, groups=[])
            path.write_text(json.dumps(value))
            result = self.collect()
            self.assertNotIn("orders", result["payload"][0])
            self.assertEqual(result["evidence"][0]["orders"][1]["verify"]["relation"], relation)
            self.out.unlink()

    def test_identical_questions_cannot_reuse_another_revision_or_reading(self):
        self.answer()
        packet = self.root / "inputs/rooms.json"
        initial = read(packet)
        for edit in (dict(plan_revision=2), dict(facing="c")):
            packet.write_text(json.dumps([dict(initial[0], **edit)]))
            for role in ("plan", "shot"):
                path = self.root / (role + ".answers.json")
                path.write_text(json.dumps(dict(read(path), packet_sha256=digest(packet))))
            self.report.update(edit)
            self.reject()
            self.report.pop("plan_revision", None)

    def test_changed_initial_reading_invalidates_supplement(self):
        self.answer()
        for role in ("plan", "shot"):
            path = self.root / (role + ".answers.json")
            old = path.read_bytes()
            reading = read(path)
            reading["rooms"][0]["note"] = "更新后重新观察"
            path.write_text(json.dumps(reading))
            self.reject()
            path.write_bytes(old)

    def test_no_preflight_output_in_reader_packets(self):
        with patch("preflight.sandbox", return_value=[self.report]):
            with self.assertRaises(ValueError):
                run(self.root, self.binary, self.orders / "layout/base.json", prepare_orders=self.orders)
        self.assertFalse(self.orders.exists())

    def test_unknown_reader_material_rejected(self):
        self.answer()
        write(self.orders / "layout/base.json", self.report)
        self.reject()
