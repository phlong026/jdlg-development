import unittest


class RouteTests(unittest.TestCase):
    def test_preview_and_control_use_the_same_minimum_visible_area(self):
        import finish_control as route
        tiny = dict(index=7, kind="chair", fraction=.0005)
        wall = dict(index=3, kind="wall", fraction=.12)
        large = dict(index=2, kind="bed", fraction=.2)
        scene = [tiny, wall, large]
        self.assertEqual(route.detail_inventory(scene, []), [large])
        self.assertEqual(route.detail_inventory(scene, [dict(index=7)]), [tiny, large])

    def test_unresolved_context_blocks_an_otherwise_valid_view(self):
        from unittest.mock import patch
        import finish_route as route
        with patch.object(route.joint,"audit",return_value=True):
            self.assertFalse(route.valid_room(dict(context_ok=False,joint_ok=False)))

    def test_retain_failed_projection_without_counting_it_as_a_planned_shot(self):
        import finish_route as route
        row = dict(id="B", joint=[dict(shots=[], **{"pass": False})],
                   photos=[dict(name="B-V1-photo.png", camera={"FOV":70},
                                selected=dict(targets=[dict(index=3,pixels=31)]))])
        [(name, shot, planned)] = route.views(row)
        self.assertFalse(planned)
        self.assertEqual(name,"B-V1-photo")
        self.assertEqual(shot["quality"],row["photos"][0]["selected"])
        row["photos"][0]["name"] = "../wrong.png"
        with self.assertRaises(ValueError):
            list(route.views(row))

    def test_disappearing_target_fails_even_when_the_old_measurement_is_one_pixel(self):
        import finish_route as route
        q = dict(targets=[dict(index=5,pixels=1)])
        self.assertFalse(route.subjects(q,[])[0]["reproduced"])
        self.assertTrue(route.subjects(q,[dict(index=5,pixels=2)])[0]["reproduced"])
        self.assertFalse(route.subjects(q,[dict(index=5,pixels=3)])[0]["reproduced"])
