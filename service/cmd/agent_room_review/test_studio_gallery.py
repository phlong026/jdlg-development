import copy
import unittest

from studio_gallery import gallery
from test_floor_gallery import sample


def fixture():
    report = sample()
    for r in report["rows"]:
        r.update(scale=.01, photos=[], prev_quality=[], repaired_ok=True, selected_visible_ok=True, planned_ok=True,
                 composed_ok=True, explain=["请补剖面图"], zone_iou=.98)
        r["previous"]["instance_ok"] = False
        for i, frame in enumerate(r["previous"]["frames"], 1):
            frame["extrinsics"] = dict(Eye=[3.48, 1.88, 1.5], Look=[3.48, .88, 1.5], FOV=90, OrthoWidth=0)
            camera = dict(Eye=[2, 1, 1.4], Look=[3, 2, 1.2], FOV=72, OrthoWidth=0)
            q = dict(standing=True, pitch_deg=8, blank=.05, reasons=[], visible=1, score=85,
                     targets=[dict(index=9, fraction=.15, in_frame=.95, unoccluded=.75)])
            q["pass"] = True
            r["photos"].append(dict(name=f'{r["id"]}-V{i}-photo.png', camera=camera,
                                    selected=q, original=q, tried=10))
            r["prev_quality"].append(dict(q, pitch_deg=0, standing=False, reasons=["stance"]))
    return report


class StudioTests(unittest.TestCase):
    def test_local_pairing_and_real_camera(self):
        report = fixture()
        before = copy.deepcopy(report)
        html = gallery(report)
        self.assertEqual(report, before)
        self.assertEqual(html.count("<article "), 3)
        for token in ('href="D2P31-floor.obj"', 'href="D2P31.png"', 'src="previous/D2P31R18-V1.png"',
                      'href="D2P31R18-V1.png"', 'src="D2P31R18-V2-photo.png"', 'value="D2P31R19"',
                      'id="show-old"', 'id="show-new"', 'translate(200 100) rotate(45)',
                      'translate(348 188) rotate(-90)', "72°", "90°", "1.40 m", "占屏 15.0%",
                      "裁切 5.0%", "遮挡 25.0%", "站位受阻", "96.5% → 98.0%", "请补剖面图",
                      "A4 landscape", 'aria-label="放大查看"', "default-src 'none'"):
            self.assertIn(token, html)
        self.assertNotIn("https://", html)

    def test_each_shot_uses_its_own_component_identity(self):
        report = fixture()
        row = report["rows"][0]
        row["points"][0].update(part=9, component="D2P31-G13")
        row["previous"]["points"][0].update(part=9, component="D2P31-G04")
        html = gallery(report)
        self.assertIn("书桌 · D2P31-G04", html)
        self.assertIn("书桌 · D2P31-G13", html)
        self.assertIn("站位净距不足或超出本房", html)

    def test_hold_detail_excluded_from_progress(self):
        report = fixture()
        for r, mode in zip(report["rows"], ("hold", "detail")):
            r["mode"] = r["previous"]["mode"] = mode
            if mode == "hold":
                r.update(photos=[], prev_quality=[], frames=[], polygon=[], zone_iou=None)
                r["previous"].update(frames=[], zone_iou=None)
        html = gallery(report)
        for token in ("局部核对", "待补资料", "构图达标 <b>0</b>", "仅作白模预检"):
            self.assertIn(token, html)
        self.assertNotIn('src="D2P31R18', html)

    def test_invalid_and_mismatched_sources(self):
        report = fixture()
        row = report["rows"][0]
        row["explain"] = ["<script>no</script>"]
        self.assertIn("&lt;script&gt;no", gallery(report))
        photo = row["photos"][0]
        for obj, key, value in [(photo, "name", "../evil.png"), (photo, "name", "D2P31R19-V1-photo.png"),
                                (photo["camera"], "FOV", 180), (row, "scale", 0), (row, "prev_quality", []),
                                (photo["camera"], "Eye", [float("nan"), 1, 2]), (row, "photos", [])]:
            old = obj[key]
            obj[key] = value
            with self.subTest(key=key), self.assertRaises(ValueError):
                gallery(report)
            obj[key] = old

    def test_corrections_appear_on_the_source_and_keep_standing_separate(self):
        report = fixture()
        r = report["rows"][0]
        r.update(selected_visible_ok=True,planned_ok=False,repairs=[
            dict(action="internal",accepted=True,to=dict(kind="door",a=[123,23],b=[125,23]))],
            construction=dict(observations=[dict(note="双读记录")]))
        html = gallery(report)
        for item in ('x1="123"', 'x2="125"', '站位复核', '双读记录', '原口径入镜'):
            self.assertIn(item,html)

    def test_frame_success_does_not_imply_whole_room_approval(self):
        report = fixture()
        r = report["rows"][0]
        r["composed_ok"] = False
        html = gallery(report)
        self.assertIn("综合待核",html)
        self.assertIn("本镜构图通过",html)
