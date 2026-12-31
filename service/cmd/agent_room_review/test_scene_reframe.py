from copy import deepcopy
import unittest
import scene_reframe as reframe


class ReframeTests(unittest.TestCase):
    def test_dressing_is_modelled_as_same_collections_across_views(self):
        import finish_scene
        a = dict(index=1,kind="vase",box=[1,2,4,5])
        b = dict(index=2,kind="fruit",box=[55,31,60,35])
        cue = "".join(finish_scene.decor_prompt([a,b]))
        self.assertIn("白瓷",cue)
        self.assertIn("琥珀", "".join(finish_scene.decor_prompt([dict(a,kind="diffuser")])))
        self.assertNotIn("果盘","".join(finish_scene.decor_prompt([a])))

    def setUp(self):
        self.camera = dict(Eye=[1.5, 1.5, 1.3], Look=[2.5, 1.5, 1.2], FOV=82, OrthoWidth=0)
        self.floor = dict(rooms=["sample"], scale=.01, components=[], owners=[0],
                          cells=[dict(polygon=[[0,0],[300,0],[300,300],[0,300]])])
        self.ledger = dict(poses=[], decorations=[])
        self.view = dict(id="view", room="sample", source="sample", camera=self.camera, planned=True,
                         subjects=[dict(index=4,sufficient=False,unoccluded=.57,in_frame=1.),
                                   dict(index=6,sufficient=True,unoccluded=.87,in_frame=1.)],
                         review=["unresolved_edges","subject_visibility"], insufficient=[4])
        self.frame = dict(width=960, height=720, scene=dict(background_pixels=0, decorations=[],
          surfaces={"4": dict(isolated_pixels=100000, parts={"other":63000},near_clipped=False,
                              in_frame=.98,blockers={"7":37000}),
                    "6": dict(isolated_pixels=20000, parts={"jamb_a":2000,"header":16000},
                              near_clipped=False,in_frame=1,blockers={"7":2000})}))

    def test_no_camera_substitution_or_fixes_for_unplanned_clipping(self):
        other = dict(self.view, room="neighbor", portal="door")
        self.assertFalse(reframe.candidates(other, self.floor, self.ledger))
        self.assertFalse(reframe.needs_reframe(other, frozen=False))
        self.assertFalse(reframe.needs_reframe(self.view, frozen=True))
        self.assertTrue(reframe.needs_reframe(self.view, frozen=False))
        self.assertFalse(reframe.needs_reframe(dict(self.view, planned=False), frozen=False))
        self.view["subjects"][0].update(unoccluded=.92,in_frame=.3)
        self.assertFalse(reframe.needs_reframe(self.view, frozen=False))

    def test_translation_keeps_heading_stance_and_physical_clearance(self):
        frozen = deepcopy(self.camera)
        pool = reframe.candidates(self.view,self.floor,self.ledger)
        self.assertTrue(1 < len(pool) <= 64)
        self.assertEqual(self.camera,frozen)
        self.assertTrue(any(c["Eye"][1]>1.8 for c in pool))
        self.assertTrue(any(c["Eye"][0]>1.6 and c["Eye"][1]>1.6 for c in pool))
        self.floor["components"].append(dict(kind="wall", index=1,a=[0,167],b=[300,167],depth_m=.02))
        guarded = reframe.candidates(self.view,self.floor,self.ledger)
        self.assertTrue(guarded)
        for cam in guarded:
            self.assertTrue(1.1<=cam["Eye"][2]<=1.65 and cam["FOV"]<=96)
            self.assertLess(cam["Eye"][1], 1.54)
            for a,b,c,d in zip(cam["Look"],cam["Eye"],frozen["Look"],frozen["Eye"]):
                self.assertAlmostEqual(a-b,c-d)
        self.floor["owners"]=[-1]
        self.assertFalse(reframe.candidates(self.view,self.floor,self.ledger))

    def test_all_subjects_are_rechecked_and_foreground_rays_must_balance(self):
        def assess():
            return reframe.evaluate(self.view,self.frame,{4:"table",6:"window"},self.ledger)
        self.assertTrue(assess()["pass"])
        self.frame.update(width=720,height=960)
        with self.assertRaises(ValueError):
            assess()
        self.frame.update(width=960,height=720)
        with self.assertRaises(ValueError):
            reframe.check_blockers(dict(isolated_pixels=30,parts={"front":28},blockers={"99123":2}),1)
        self.frame["scene"]["surfaces"]["6"]["in_frame"]=.87
        self.assertFalse(assess()["pass"])
        self.frame["scene"]["surfaces"]["6"].update(in_frame=1,near_clipped=True)
        self.assertFalse(assess()["pass"])
        self.frame["scene"]["surfaces"]["6"].update(near_clipped=False,parts={"jamb_b":18000})
        self.assertFalse(assess()["pass"])
        self.frame["scene"]["surfaces"]["4"]["blockers"]={"4":37000}
        with self.assertRaises(ValueError):
            assess()
        self.frame["scene"]["surfaces"]["4"]["blockers"]={"7":100}
        with self.assertRaises(ValueError):
            assess()

    def test_new_camera_that_disproves_panel_inference_is_not_accepted(self):
        import finish_scene
        self.assertTrue(finish_scene.panel_conflict(
            dict(front_before=250, front_without_blocker=1000), 940))
        self.assertFalse(finish_scene.panel_conflict(
            dict(front_before=0, front_without_blocker=1000), 940))

    def test_camera_ranking_prefers_recovering_lost_pixels_to_merely_shrinking_a_table(self):
        self.view["subjects"][0]["visible"] = 46000
        self.view["subjects"][1]["visible"] = 12000
        def rank(pixels, ratio):
            return reframe.camera_rank(self.view, self.camera, dict(subjects=[
                dict(index=4, visible=pixels, in_frame=.94, unoccluded=ratio),
                dict(index=6, visible=12345, in_frame=.99, unoccluded=.99)]))
        self.assertGreater(rank(51000,.63), rank(36000,.65))
        self.assertGreater(rank(51000,.63), rank(63000,.605))

    def test_no_route_over_an_unmeasured_gap(self):
        self.floor.update(owners=[0,0],cells=[
            dict(polygon=[[0,0],[300,0],[300,165],[0,165]]),
            dict(polygon=[[0,167],[300,167],[300,300],[0,300]])])
        self.assertFalse(any(c["Eye"][1]>1.53 for c in reframe.candidates(self.view,self.floor,self.ledger)))

    def test_prompt_protects_each_mesh_even_if_original_labels_coincide(self):
        import finish_scene
        items = [dict(kind="fridge",scope="identifiable",box=[1,2,3,4],finish="浅木高柜"),
                 dict(kind="fridge",scope="identifiable",box=[6,2,9,4],finish="浅木高柜"),
                 dict(kind="chair",scope="fragment",box=[3,4,5,6],finish="座椅")]
        detail="".join(finish_scene.material_prompt(items))
        self.assertIn("冰箱",detail)
        self.assertIn("2",detail)
        self.assertNotIn("台盆",detail)
        self.assertNotIn("床品",detail)
        self.assertNotIn("座椅",detail)
