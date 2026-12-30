from io import BytesIO
import unittest

from PIL import Image, ImageChops, ImageDraw

import finish_local_geometry as geometry


def rectangular_mask(size, boxes):
    mask = Image.new("L", size, 0)
    for box in boxes:
        mask.paste(255, box)
    return mask


def mask_bytes(mask):
    return geometry.encode_mask(mask)


def capture_with_metrics(pixels, fraction, in_frame, unoccluded, index=7):
    return dict(
        selected=dict(
            target=dict(index=index),
            planner=dict(original=dict(targets=[dict(
                index=index, pixels=pixels, fraction=fraction,
                in_frame=in_frame, unoccluded=unoccluded)]))))


class FinishLocalGeometry(unittest.TestCase):
    def test_original_view_is_blocked_when_target_is_too_small_clipped_or_occluded(self):
        mask = rectangular_mask((80, 60), [(78, 58, 79, 60)])
        metrics = geometry.mask_metrics(mask)
        capture = capture_with_metrics(
            metrics["pixels"], metrics["fraction"], .76, .03)

        result = geometry.edit_feasibility(
            "S", "D-1", capture, mask, {}, expected_discriminator_ids=[])

        self.assertFalse(result["feasible"])
        self.assertEqual(result["status"], "blocked_original_view_insufficient")
        self.assertEqual(result["next_action"], "requires_new_camera_shot_or_keep_unknown")
        self.assertIn("target_fraction", result["reasons"])
        self.assertIn("target_in_frame", result["reasons"])
        self.assertIn("target_unoccluded", result["reasons"])
        self.assertIn("visible_boundary", result["reasons"])

    def test_original_view_is_editable_when_all_geometry_preconditions_hold(self):
        target = rectangular_mask((80, 60), [(18, 12, 42, 36)])
        discriminator = rectangular_mask((80, 60), [(41, 16, 50, 32)])
        metrics = geometry.mask_metrics(target)
        capture = capture_with_metrics(
            metrics["pixels"], metrics["fraction"], .97, .91)

        result = geometry.edit_feasibility(
            "S", "D-1", capture, target, {"P-1": discriminator},
            expected_discriminator_ids=["P-1"])

        self.assertTrue(result["feasible"])
        self.assertEqual(result["status"], "original_view_editable")
        self.assertEqual(result["reasons"], [])
        self.assertEqual(result["original_view_target"]["in_frame"], .97)

    def test_real_mask_fraction_cannot_be_overstated_by_planner_metrics(self):
        mask = rectangular_mask((960, 720), [(100, 100, 130, 130)])
        metrics = geometry.mask_metrics(mask)
        self.assertLess(metrics["fraction"], geometry.MIN_EDIT_FRACTION)
        capture = capture_with_metrics(
            metrics["pixels"], .003, .97, .91)

        result = geometry.edit_feasibility("S", "D-1", capture, mask, {})

        self.assertFalse(result["feasible"])
        self.assertIn("target_fraction", result["reasons"])
        self.assertIn("original_mask_matches_planner", result["reasons"])

    def test_missing_planner_pixels_is_a_preflight_failure_not_an_exception(self):
        mask = rectangular_mask((80, 60), [(18, 12, 42, 36)])
        metrics = geometry.mask_metrics(mask)
        capture = capture_with_metrics(
            metrics["pixels"], metrics["fraction"], .97, .91)
        del capture["selected"]["planner"]["original"]["targets"][0]["pixels"]

        result = geometry.edit_feasibility("S", "D-1", capture, mask, {})

        self.assertFalse(result["feasible"])
        self.assertIn("original_view_metrics", result["reasons"])

    def test_thin_mask_must_have_enough_interior_for_structural_checking(self):
        mask = rectangular_mask((960, 720), [(100, 100, 106, 280)])
        metrics = geometry.mask_metrics(mask)
        capture = capture_with_metrics(
            metrics["pixels"], metrics["fraction"], .97, .91)

        result = geometry.edit_feasibility("S", "D-1", capture, mask, {})

        self.assertFalse(result["feasible"])
        self.assertIn("structural_capacity", result["reasons"])
        self.assertLess(
            result["structural_capacity_pixels"],
            geometry.MIN_STRUCTURAL_CAPACITY_PIXELS)

    def test_permissions_are_target_plus_boundary_band_not_whole_rectangular_context(self):
        size = (80, 70)
        target = rectangular_mask(size, [(20, 18, 44, 42)])
        discriminator = rectangular_mask(size, [(44, 20, 56, 38)])
        region = [10, 10, 80, 80]

        permission = geometry.build_edit_permissions(
            target, {"P-1": discriminator}, region, band_radius=2)
        allowed = permission["allowed_mask"]
        band = permission["boundary_band"]
        protected = permission["protected_mask"]

        self.assertEqual(allowed.getpixel((30, 30)), 255)
        self.assertEqual(allowed.getpixel((44, 30)), 255)
        self.assertEqual(allowed.getpixel((50, 30)), 0)
        self.assertEqual(band.getpixel((44, 30)), 255)
        self.assertEqual(band.getpixel((30, 30)), 0)
        self.assertEqual(protected.getpixel((52, 30)), 255)
        self.assertEqual(protected.getpixel((44, 30)), 0)
        self.assertEqual(
            ImageChops.difference(
                allowed, ImageChops.lighter(target, band)).getbbox(), None)

    def test_permissions_reject_a_region_that_does_not_cover_the_target(self):
        target = rectangular_mask((40, 30), [(20, 10, 35, 25)])
        with self.assertRaisesRegex(ValueError, "does not cover"):
            geometry.build_edit_permissions(target, {}, [0, 0, 50, 100])

    def test_control_map_is_original_camera_sized_and_records_stable_legend(self):
        whitebox = Image.new("RGB", (80, 60), (170, 170, 170))
        target = rectangular_mask(whitebox.size, [(20, 12, 40, 32)])
        discriminator = rectangular_mask(whitebox.size, [(40, 16, 52, 28)])
        permission = geometry.build_edit_permissions(
            target, {"P-1": discriminator}, [10, 10, 80, 80], band_radius=2)

        raw, meta = geometry.render_control_map(
            whitebox, "D-1", target, {"P-1": discriminator},
            permission["boundary_band"])

        self.assertEqual(meta["output_sha256"], geometry.digest_bytes(raw))
        self.assertEqual(meta["whitebox_size"], [80, 60])
        self.assertEqual(
            [row["role"] for row in meta["legend"]],
            ["target", "discriminator", "boundary_band"])
        with Image.open(BytesIO(raw)) as output:
            self.assertEqual(output.mode, "RGB")
            self.assertEqual(output.size, whitebox.size)
            self.assertEqual(output.getpixel((30, 22)), (197, 115, 169))
            self.assertEqual(output.getpixel((46, 22)), (119, 176, 195))
            self.assertEqual(output.getpixel((19, 20)), (33, 238, 111))
            self.assertEqual(output.getpixel((5, 5)), (170, 170, 170))

    def test_structural_check_passes_for_a_new_continuous_construction_edge(self):
        size = (90, 80)
        source = Image.new("RGB", size, (128, 128, 128))
        target = rectangular_mask(size, [(20, 18, 64, 62)])
        permission = geometry.build_edit_permissions(
            target, {}, [10, 10, 90, 90], band_radius=3)
        generated = source.copy()
        generated.paste((40, 40, 40), mask=target)
        # A complete inner frame produces new horizontal and vertical edges.
        generated.paste((205, 205, 205), (28, 26, 56, 54))
        generated.paste((40, 40, 40), (34, 32, 50, 48))
        final = source.copy()
        final.paste(generated, mask=permission["allowed_mask"])

        result = geometry.structural_check(
            source, generated, final, permission["allowed_mask"],
            target, permission["boundary_band"])

        self.assertTrue(result["pass"])
        self.assertEqual(result["status"], "structural_evidence_present")
        self.assertEqual(
            result["permission"]["outside_allowed_changed_pixels"], 0)
        self.assertGreater(
            result["permission"]["strong_changed_inside_allowed_pixels"], 0)
        self.assertTrue(result["target_core"]["pass"])
        self.assertGreaterEqual(
            result["target_core"]["after"]["coherent_pixels"],
            geometry.MIN_STRUCTURAL_COHERENT_PIXELS)

    def test_brightness_or_low_contrast_texture_does_not_fake_construction(self):
        size = (90, 80)
        source = Image.new("RGB", size, (128, 128, 128))
        target = rectangular_mask(size, [(20, 18, 64, 62)])
        permission = geometry.build_edit_permissions(
            target, {}, [10, 10, 90, 90], band_radius=3)
        generated = source.copy()
        pixels = generated.load()
        for y in range(20, 62):
            for x in range(22, 64):
                pixels[x, y] = (150, 150, 150)
        final = source.copy()
        final.paste(generated, mask=permission["allowed_mask"])

        result = geometry.structural_check(
            source, generated, final, permission["allowed_mask"],
            target, permission["boundary_band"])

        self.assertFalse(result["pass"])
        self.assertEqual(result["status"], "insufficient_structural_evidence")
        self.assertIn("new_structural_edge_support", result["reasons"])
        self.assertGreater(
            result["permission"]["strong_changed_inside_allowed_pixels"], 0)

    def test_isolated_high_contrast_specks_are_not_a_continuous_edge(self):
        size = (90, 80)
        source = Image.new("RGB", size, (128, 128, 128))
        target = rectangular_mask(size, [(20, 18, 64, 62)])
        permission = geometry.build_edit_permissions(
            target, {}, [10, 10, 90, 90], band_radius=3)
        generated = source.copy()
        for point in ((28, 28), (38, 28), (48, 28),
                      (28, 42), (38, 42), (48, 42)):
            generated.putpixel(point, (240, 240, 240))
        final = source.copy()
        final.paste(generated, mask=permission["allowed_mask"])

        result = geometry.structural_check(
            source, generated, final, permission["allowed_mask"],
            target, permission["boundary_band"])

        self.assertFalse(result["pass"])
        self.assertIn("new_structural_edge_support", result["reasons"])
        self.assertLess(
            result["target_core"]["after"][
                "largest_coherent_component_pixels"],
            geometry.MIN_STRUCTURAL_COHERENT_PIXELS)

    def test_one_noise_point_cannot_borrow_continuity_from_existing_edge(self):
        size = (90, 80)
        source = Image.new("RGB", size, (128, 128, 128))
        ImageDraw.Draw(source).rectangle(
            (28, 26, 56, 54), outline=(20, 20, 20), width=2)
        target = rectangular_mask(size, [(20, 18, 64, 62)])
        permission = geometry.build_edit_permissions(
            target, {}, [10, 10, 90, 90], band_radius=3)
        generated = source.copy()
        generated.putpixel((42, 40), (250, 250, 250))
        final = source.copy()
        final.paste(generated, mask=permission["allowed_mask"])

        result = geometry.structural_check(
            source, generated, final, permission["allowed_mask"],
            target, permission["boundary_band"])

        self.assertFalse(result["pass"])
        self.assertIn("new_structural_edge_support", result["reasons"])
        self.assertLess(
            result["target_core"]["new_largest_coherent_component_pixels"],
            geometry.MIN_NEW_STRUCTURAL_COHERENT_PIXELS)

    def test_final_pixels_outside_allowed_mask_always_fail(self):
        size = (90, 80)
        source = Image.new("RGB", size, (128, 128, 128))
        target = rectangular_mask(size, [(20, 18, 64, 62)])
        permission = geometry.build_edit_permissions(
            target, {}, [10, 10, 90, 90], band_radius=3)
        generated = Image.new("RGB", size, (32, 80, 140))
        final = generated.copy()

        result = geometry.structural_check(
            source, generated, final, permission["allowed_mask"],
            target, permission["boundary_band"])

        self.assertFalse(result["pass"])
        self.assertIn("final_unchanged_outside_allowed", result["reasons"])
        self.assertGreater(
            result["permission"]["outside_allowed_changed_pixels"], 0)
        self.assertGreater(
            result["permission"]["raw_outside_allowed_changed_pixels"], 0)

    def test_masks_are_nearest_neighbor_scaled_and_transparency_is_rejected(self):
        mask = rectangular_mask((20, 10), [(5, 2, 15, 8)])
        scaled = geometry.fit_mask(mask, (80, 40))
        self.assertEqual(scaled.size, (80, 40))
        self.assertEqual(geometry.mask_metrics(scaled)["pixels"], 960)
        raw = BytesIO()
        Image.new("RGBA", (20, 10), (255, 255, 255, 255)).save(raw, format="PNG")
        with self.assertRaisesRegex(ValueError, "grayscale"):
            geometry.decode_mask(raw.getvalue())
        self.assertEqual(mask_bytes(mask)[:8], b"\x89PNG\r\n\x1a\n")


if __name__ == "__main__":
    unittest.main()
