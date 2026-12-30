import copy
import unittest

from floor_gallery import gallery
from test_whitebox_gallery import specimen


def sample():
    rows = []
    for i in (18, 19):
        r = specimen()
        r.update(id=f"D2P31R{i}", zone=[r["polygon"]], zone_iou=.965, instance_ok=True,
                 issues=["柜前线待核"], survey_polygon=r["polygon"],
                 overview="D2P31-floor.png", obj="D2P31-floor.obj")
        for j, frame in enumerate(r["frames"], 1):
            frame["name"] = f'{r["id"]}-V{j}.png'
        previous = copy.deepcopy(r)
        for frame in previous["frames"]:
            frame["name"] = "previous/" + frame["name"]
        r["previous"] = previous
        rows.append(r)
    rooms = [r["id"] for r in rows]
    parts = [dict(id=f"D2P31-{kind}{i}", kind=kind, a=[150, 45], b=[420, 45], rooms=rooms)
             for i, kind in enumerate(("wall", "window", "door", "virtual", "virtual", "unknown", "cabinet_edge"))]
    links = [{k: c[k] for k in ("kind", "id", "rooms")} for c in parts[1:5]]
    floor = dict(id="D2P31", page="D2P31.png", size=rows[0]["size"], rooms=rooms,
                 overview="D2P31-floor.png", obj="D2P31-floor.obj", components=parts,
                 links=links, overlap_m2=.125, added_m2=.31)
    return dict(rows=rows, floors=[floor])


class TestFloorGallery(unittest.TestCase):
    def test_shared_components_and_paired_views(self):
        report = sample()
        report["rows"][0]["frames"][0]["alternate"] = dict(name="D2P31R18-V1-pitch.png", down=30)
        before = copy.deepcopy(report)
        html = gallery(report)
        self.assertEqual(report, before)
        self.assertEqual(html.count("<article "), 3)
        for s in ('href="D2P31-floor.obj"', 'src="D2P31-floor.png"', 'href="D2P31.png"',
                  'src="previous/D2P31R18-V1.png"', 'src="D2P31R18-V2.png"', "下俯 30°",
                  'src="D2P31R18-V1-pitch.png"', "北翼", "96.5%", "97.5%", "柜前线待核",
                  "门洞", "虚拟分区", "D2P31-door2", "窗", "未确认", "墙体",
                  "default-src 'none'", "机位受阻", "A4 landscape", "固定基准", "附加诊断"):
            self.assertIn(s, html)
        self.assertNotIn("https://", html)
        self.assertEqual(html.count('class="connection"'), 3)

    def test_shared_wall_has_two_sides_and_partition_is_independent(self):
        report = sample()
        parts = report["floors"][0]["components"]
        parts[0]["opposite"] = dict(kind="wall", a=[420, 37], b=[150, 37])
        parts[-1]["kind"] = "partition_edge"
        page = gallery(report)
        self.assertIn('x1="420" y1="37" x2="150" y2="37"', page)
        self.assertIn('class="part-partition_edge"', page)
        self.assertIn('隔断', page)
        parts[0]["opposite"]["b"] = [0, '"onload="x']
        with self.assertRaises(ValueError):
            gallery(report)

    def test_detail_and_hold_are_not_complete(self):
        report = sample()
        for r, mode in zip(report["rows"], ("hold", "detail")):
            for a in (r, r["previous"]):
                a.update(mode=mode, ok=True, instance_ok=True)
                if mode == "hold":
                    a.update(frames=[], polygon=[], iou=None, zone_iou=None, obj="", overview="")
        html = gallery(report)
        for text in ("局部核对", "待补资料", "固定基准 <b>0 → 0</b>"):
            self.assertIn(text, html)
        self.assertNotIn('src="D2P31R18', html)

    def test_only_local_bound_assets_and_escaped_labels(self):
        report = sample()
        report["rows"][0]["label"] = report["rows"][1]["issues"][0] = '<script>no</script>'
        html = gallery(report)
        self.assertIn("&lt;script&gt;no", html)
        self.assertNotIn("<script>no", html)
        for obj, key, value in [(report["floors"][0], "page", "../D2P31.png"),
                                (report["floors"][0], "obj", "D2P2-floor.obj"),
                                (report["floors"][0]["components"][0], "a", ["bad", 0]),
                                (report["rows"][0]["frames"][0], "name", "D2P31R18-V2.png"),
                                (report["rows"][0]["previous"]["frames"][1], "name", "//evil.png")]:
            original = obj[key]
            obj[key] = value
            with self.subTest(key=key), self.assertRaises(ValueError):
                gallery(report)
            obj[key] = original

    def test_show_blocked_link_and_technical_record(self):
        report = sample()
        f = report["floors"][0]
        f["links"][1]["passage"] = False
        f["warnings"] = ["test <check>"]
        html = gallery(report)
        self.assertIn("通行待核",html)
        self.assertIn("test &lt;check&gt;",html)
