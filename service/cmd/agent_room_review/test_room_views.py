import tempfile
import unittest
from pathlib import Path

from harness import digest, read, write
from room_views import prepare_sight, apply_sight


class SightTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.base = Path(tmp.name)
        self.vis = self.base / "sight"
        image = self.base / "D1P1R1.png"
        image.write_bytes(b"frozen render")
        self.records = [dict(id="D1P1R1", render_sha256=digest(image), observations=[{}])]
        self.rooms = [dict(id="D1P1R1", facts=[dict(key="门洞", plan="private", review="private")])]
        self.scope = dict(checks={"D1P1R1": {"门洞": "entrance"}}, links=[])
        self.cards = {"D1P1R1": [dict(key="门洞", render="入口在哪面墙？")]}
        prepare_sight(self.base, self.vis, self.records, self.scope, self.cards)
        for role in ("inspect", "verify"):
            path = self.vis / role
            self.assertNotIn("private", (path / "packet.json").read_text())
            write(path / "answers.json", dict(role=role, packet_sha256=digest(path / "packet.json"),
                                              rows=[dict(id="D1P1R1", key="门洞", seen=["frame"], note="可见局部门框")]))

    def apply(self):
        apply_sight(self.vis, self.rooms, self.records, self.scope, self.cards, {})

    def test_only_codes_forwarded(self):
        self.apply()
        self.assertEqual(self.rooms[0]["facts"][0]["sight"],
                         dict(topic="entrance", inspect=["frame"], verify=["frame"]))
        self.assertNotIn("局部门框", str(self.rooms))
        self.assertIn("局部门框", str(self.records))

    def test_changes_rejected(self):
        path = self.vis / "verify/answers.json"
        source = read(path)
        for patch in [dict(role="inspect"), dict(rows=[]), dict(packet_sha256="bad"),
                      dict(rows=[dict(source["rows"][0], seen=["frame","body"])]),
                      dict(rows=[dict(source["rows"][0], seen=["frame","frame"])]),
                      dict(rows=[dict(source["rows"][0], id="D1P1R2")])]:
            path.unlink()
            write(path, dict(source, **patch))
            with self.assertRaises(ValueError):
                self.apply()
        path.unlink()
        write(path, source)
        (self.vis / "inspect/D1P1R1.png").write_bytes(b"changed")
        with self.assertRaises(ValueError):
            self.apply()


class CameraPacketTests(unittest.TestCase):
    def test_camera_coordinates_are_page_pixels(self):
        from room_views import check_coordinates
        row = dict(width=1200, height=800, box=dict(x=0, y=0, width=1, height=1))
        points = [[800, 200], [1000, 210], [900, 700]]
        camera = dict(polygon=points, origins=[[910, 320]], targets=[dict(point=[920, 321])])
        check_coordinates(row, camera)
        for bad in [[-1, 0], [1000, 800], [False, 22], [1200, 567], [900, 400, 400]]:
            with self.assertRaises(ValueError):
                check_coordinates(row, dict(camera, blockers=[[points[0], bad]]))

    def test_shared_links_require_both_viewpoints(self):
        from room_views import link_views
        fact = dict(key="台柜", kind="structure", facing="", sight=dict(topic="span"),
                    plan="延至桌后", survey="延至桌后", render="止于灶旁", review="止于灶旁")
        rooms = [dict(id="D1P1R1", facts=[fact.copy()]), dict(id="D1P1R2", facts=[fact.copy()])]
        run = dict(id="run1", from_room="D1P1R1", to_room="D1P1R2", kind="cabinet")
        link = dict(run=run, key="台柜", endpoints=["延至桌后", "止于灶旁"])
        for bad in [[], [link, link], [dict(link, key="窗")], [dict(link, run=dict(run, to_room="D1P1R3")),
                    dict(link, endpoints=["有窗", "无窗"])]]:
            with self.assertRaises(ValueError):
                link_views(rooms, [run], bad)
        link_views(rooms, [run], [link])
        for r in rooms:
            self.assertEqual(r["facts"][0]["shared_id"], "run1")

    def test_window_is_not_a_shared_cabinet(self):
        from room_views import link_views
        run = dict(id="run1", from_room="D1P1R1", to_room="D1P1R2", kind="cabinet",
                   from_kind="cooktop", to_kind="table", wall="a", start=[120, 30], end=[330, 30])
        rooms = [dict(id=rid, facts=[dict(key="卫生间窗户", kind="structure", facing="",
                      plan="有窗", survey="有窗", render="有窗", review="有窗")])
                 for rid in ("D1P1R1", "D1P1R2")]
        with self.assertRaises(ValueError):
            link_views(rooms, [run], [dict(run=run, key="卫生间窗户", endpoints=["止于灶旁", "延至桌后"])])

    def test_polygon_on_different_part_of_page(self):
        from room_views import check_coordinates
        row = dict(width=1000, height=800, box=dict(x=0, y=.2, width=.3, height=.4))
        camera = dict(polygon=[[850,670],[970,670],[970,770],[850,770]],
                      origins=[[870,720]], targets=[dict(point=[950,720])])
        with self.assertRaises(ValueError):
            check_coordinates(row, camera)

    def test_scene_digest_includes_first_reading(self):
        from room_views import scene_packet
        import struct
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "inputs").mkdir()
            page = root / "inputs/D1P1.png"
            page.write_bytes(b"\x89PNG\r\n\x1a\n"+b"\0"*4+b"IHDR"+struct.pack(">II", 100, 100))
            r = dict(id="D1P1R1", plan_id="D1P1", page_sha256=digest(page), box={}, facing="b",
                     plan=dict(anchors=[dict(kind="bed", wall="a", position="start", count=1)]))
            old = scene_packet(root, "D1", [r], [dict(label="卧室")])
            r["plan"]["anchors"][0]["position"] = "end"
            self.assertNotEqual(old, scene_packet(root, "D1", [r], [dict(label="卧室")]))

    def test_concave_footprint_rejects_another_room_in_the_notch(self):
        from room_views import check_coordinates
        row = dict(width=1000, height=1000, box=dict(x=.6, y=.6, width=.2, height=.2))
        camera = dict(polygon=[[0,0], [900,0], [900,300], [300,300], [300,900], [0,900]],
                      origins=[[70,160]], targets=[dict(point=[150,170])])
        with self.assertRaises(ValueError):
            check_coordinates(row, camera)

    def test_presence_vocabulary_cannot_describe_a_run(self):
        from room_views import link_views
        run = dict(id="run1", from_room="D1P1R1", to_room="D1P1R2", kind="cabinet")
        for key in ("卫生间窗户", "橱柜"):
            rooms = [dict(id=rid, facts=[dict(key=key, kind="structure", facing="", sight=dict(topic="span"),
                          plan="有窗", survey="有窗", render="有窗", review="有窗")])
                     for rid in ("D1P1R1", "D1P1R2")]
            with self.assertRaises(ValueError):
                link_views(rooms, [run], [dict(run=run, key=key, endpoints=["有窗", "无窗"])])
