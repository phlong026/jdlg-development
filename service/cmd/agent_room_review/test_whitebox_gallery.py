import copy
from html.parser import HTMLParser
import unittest

from whitebox_gallery import gallery


def specimen():
    return dict(id="D2P31R18", page="D2P31.png", label="北翼 · 阅览室", mode="joint",
                size=[900, 720], polygon=[[150, 45], [540, 45], [540, 260], [150, 260]],
                cuts=[["door", 150, 55, 150, 99], ["window", 170, 45, 350, 45]],
                points=[dict(kind="desk", point=[245, 78], survey=[247, 79], ok=True),
                        dict(kind="bed", point=[473, 202], survey=None, ok=False)],
                frames=[dict(name="D2P31R18-V%d.png" % n, origin=[348, 188],
                             facing=f, fov=90, eye_blocked=n == 2,
                             targets=[dict(kind="desk", pixels=n * 1000, expected=True, seen=n == 1)])
                        for n, f in enumerate("ac", 1)],
                overview="D2P31R18.png", obj="D2P31R18.obj", iou=.975, matched=1,
                measured=2, reference=1, plan_ok=False, camera_ok=False, ok=False,
                notes=["开口范围需复核"])


def page(row):
    return gallery(dict(version="whitebox-v1", rows=[row]))


class GalleryTests(unittest.TestCase):
    def test_local_evidence_and_two_distinct_cameras(self):
        row = specimen()
        original = copy.deepcopy(row)
        html = page(row)
        self.assertEqual(row, original)
        for expected in ['<image href="D2P31.png"', 'viewBox=', '<polygon',
                         'src="D2P31R18.png"', 'src="D2P31R18-V1.png"',
                         'src="D2P31R18-V2.png"', 'href="D2P31R18.obj"',
                         '97.5%', '图上', '图下', '开口范围需复核', '机位受阻',
                         '1000', '@media print', '<dialog', "default-src 'none'"]:
            self.assertIn(expected, html)
        self.assertNotIn('https://', html)

    def test_asset_roles_and_joint_frame_order(self):
        links = []

        class LocalLinks(HTMLParser):
            def handle_starttag(self, tag, attrs):
                for k, v in attrs:
                    if k in ("href", "src"):
                        links.append((tag, v))

        row = specimen()
        LocalLinks().feed(page(row))
        self.assertEqual(links, [
            ("image", "D2P31.png"), ("a", "D2P31.png"), ("img", "D2P31R18.png"),
            ("a", "D2P31R18.obj"), ("img", "D2P31R18-V1.png"), ("img", "D2P31R18-V2.png")
        ])
        row["frames"].reverse()
        with self.assertRaises(ValueError):
            page(row)

    def test_detail_does_not_approve_whole_room(self):
        row = specimen()
        row.update(mode="detail", ok=True, plan_ok=True, camera_ok=True, frames=row["frames"][:1])
        html = page(row)
        self.assertIn("局部核对", html)
        self.assertIn("基准通过 <b>0</b> 间", html)
        self.assertNotIn("诊断通过", html)

    def test_hold_has_no_invented_camera_or_model(self):
        row = specimen()
        row.update(mode="hold", frames=[], obj="", overview="", polygon=[], iou=None)
        html = page(row)
        self.assertIn("待补资料", html)
        self.assertNotIn("<img ", html)
        self.assertNotIn('href=""', html)
        self.assertNotIn('href="D2P31R18.obj"', html)

    def test_no_external_resources_or_html_injection(self):
        row = specimen()
        row['label'] = row['notes'][0] = '"><script>boom</script>'
        html = page(row)
        self.assertNotIn('<script>boom', html)
        self.assertIn('&lt;script&gt;boom', html)
        for k, v in [('page', 'https://example.org/plan.png'), ('obj', '../X.obj'),
                     ('overview', 'D2P31R5.png'), ('id', 'D1P2R3/escape'),
                     ('polygon', [[1, '"onclick="x'], [1, 2], [3, 4]])]:
            with self.subTest(key=k), self.assertRaises(ValueError):
                page({**row, k: v})
        row['frames'][0]['name'] = 'D2P31R18.png" onerror="alert(1)'
        with self.assertRaises(ValueError):
            page(row)

    def test_review_polygon_and_trial_stay_separate(self):
        row = specimen()
        row["survey_polygon"] = row["polygon"]
        row["frames"][0]["alternate"] = dict(name="D2P31R18-V1-pitch.png", down=15)
        html = page(row)
        self.assertIn('class="survey"',html)
        self.assertIn('src="D2P31R18-V1-pitch.png"',html)
        self.assertIn("基准通过 <b>0</b>",html)
        row["frames"][0]["alternate"]["name"] = "../bad.png"
        with self.assertRaises(ValueError):
            page(row)
