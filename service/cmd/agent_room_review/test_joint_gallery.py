import copy
import unittest

from test_studio_gallery import fixture
from joint_gallery import gallery


def sample():
    report = fixture()
    for r in report["rows"]:
        r["points"][0].update(part=9, component="D2P31-G13")
        prior = copy.deepcopy(r["photos"])
        for photo in prior:
            photo["name"] = "previous/" + photo["name"]
        r["previous"].update(photos=prior, composed_ok=False, points=copy.deepcopy(r["points"]))
        r.update(joint_ok=True, joint=[])
        for i, photo in enumerate(r["photos"],1):
            shot = dict(name=f'{r["id"]}-V{i}-J1.png', camera=copy.deepcopy(photo["camera"]),
                        quality=copy.deepcopy(photo["selected"]), source=r["id"], landmarks=[])
            r["joint"].append({"pass":True, "reason":"preserved", "shots":[shot], "expected":[9],
                               "openings":[], "tried":0})
    return report


class JointGalleryTests(unittest.TestCase):
    def test_plan_expands_to_include_station_and_verified_opening(self):
        report = sample()
        r = report["rows"][0]
        view = r["joint"][0]
        view.update(reason="cross", openings=["D2P31-door2"])
        shot = view["shots"][0]
        shot.update(source="D2P31R19", portal="D2P31-door2")
        shot["camera"].update(Eye=[7.6,5.1,1.45], Look=[7.4,4.3,1.2])
        saved = copy.deepcopy(report)
        body = gallery(report)
        self.assertEqual(saved,report)
        self.assertEqual(body.count("<article "),3)
        for item in ('value="D2P31R18"', 'href="D2P31-floor.obj"', 'src="previous/D2P31R18-V1-photo.png"',
                     'src="D2P31R18-V1-J1.png"', 'translate(760 510)', 'id="show-portals"', 'class="portals"',
                     'D2P31-door2', '跨空间', 'A4 landscape', 'default-src \'none\'', 'aria-label="放大查看"'):
            self.assertIn(item,body)
        box = body.split('class="room"',1)[1].split('viewBox="',1)[1].split('"',1)[0]
        left,top,w,h = map(float,box.split())
        self.assertTrue(left<760<left+w and top<510<top+h)
        self.assertNotIn("https://",body)

    def test_split_shows_assignment_and_unscored_fallback(self):
        report = sample()
        r = report["rows"][0]
        r["points"][1].update(part=17,component="D2P31-F07")
        view = r["joint"][0]
        extra = copy.deepcopy(view["shots"][0])
        extra["name"] = "D2P31R18-V1-J2.png"
        extra["quality"]["targets"][0]["index"] = 17
        extra["camera"]["Eye"][1] = 1.9
        view.update(expected=[9,17],reason="split")
        view["shots"].append(extra)
        r["joint"][1].update({"pass":False,"shots":[],"reason":"incomplete"})
        r["joint_ok"] = False
        r["explain"] = ['不可见 <script>']
        body = gallery(report)
        for item in ('联合分镜','1.2','D2P31-F07','D2P31-G13','D2P31R18-V1-J2.png',
                     'src="D2P31R18-V2-photo.png"','未完整覆盖','不可见 &lt;script&gt;'):
            self.assertIn(item,body)
        self.assertNotIn('D2P31R18-V2-J1.png', body)

    def test_detail_never_counts_towards_whole_room(self):
        report = sample()
        for r in report["rows"]:
            r["mode"] = r["previous"]["mode"] = "detail"
        html = gallery(report)
        self.assertIn("局部核对",html)
        self.assertIn("整间达标 <b>0 → 0</b>",html)

    def test_invalid_paths_and_inconsistent_data(self):
        report = sample()
        r = report["rows"][0]
        shot = r["joint"][0]["shots"][0]
        for obj,key,value in [(shot,"name","../invalid.png"), (shot,"source","D2P31R19"),
                              (r["previous"]["photos"][0],"name","previous/D2P31R17-V1-photo.png"),
                              (shot["camera"],"FOV",180), (r,"joint",[]), (r,"scale",0),
                              (r["joint"][0],"expected",[9,10])]:
            old = obj[key]
            obj[key] = value
            with self.subTest(field=key), self.assertRaises(ValueError):
                gallery(report)
            obj[key] = old

    def test_shared_landmark_has_identity_and_disconnected_preserves_failure(self):
        report = sample()
        report["floors"][0]["components"][2]["index"] = 44
        r = report["rows"][0]
        view = r["joint"][0]
        first = view["shots"][0]
        first["landmarks"] = [17,44,90]
        extra = copy.deepcopy(first)
        extra.update(landmarks=[44,60],name="D2P31R18-V1-J2.png")
        view.update(shots=[first,extra],reason="split")
        self.assertIn("共同参照 · D2P31-door2",gallery(report))
        extra.update(landmarks=[60])
        view.update(reason="disconnected",**{"pass":False})
        r["joint_ok"] = False
        self.assertIn("缺少共同参照",gallery(report))
