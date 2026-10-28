#!/usr/bin/env python3
"""Run on macOS with Pillow: python3 scripts/icon-regression.test.py."""
import importlib.util
import os
from pathlib import Path
import sys
import tempfile
import unittest

from PIL import Image

sys.dont_write_bytecode = True
SPEC = importlib.util.spec_from_file_location(
    "make_icon", Path(__file__).with_name("make-icon.py"))
EXPORTER = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(EXPORTER)
PACKAGING = EXPORTER.ROOT / "resources/packaging"


class IconRegressionTests(unittest.TestCase):
    def test_normalized_artwork_is_centered_with_transparent_margins(self):
        icon = EXPORTER.render_icon()
        self.assertEqual(icon.size, (1024, 1024))
        self.assertEqual(icon.mode, "RGBA")
        left, top, right, bottom = icon.getchannel("A").getbbox()
        self.assertGreaterEqual(min(left, top, 1024 - right, 1024 - bottom), 52)
        self.assertLessEqual(abs(left - (1024 - right)), 1)
        self.assertLessEqual(abs(top - (1024 - bottom)), 1)

    def test_committed_png_matches_source(self):
        with Image.open(PACKAGING / "AppIcon.png") as image:
            actual = image.convert("RGBA")
        expected = EXPORTER.render_icon()
        self.assertEqual(actual.size, expected.size)
        self.assertEqual(actual.tobytes(), expected.tobytes())

    def test_committed_icns_matches_png(self):
        with Image.open(PACKAGING / "AppIcon.icns") as image:
            actual = image.convert("RGBA")
        with Image.open(PACKAGING / "AppIcon.png") as image:
            expected = image.convert("RGBA")
        self.assertEqual(actual.size, expected.size)
        self.assertEqual(actual.tobytes(), expected.tobytes())

    def test_export_contains_standard_slots_and_removes_legacy_files(self):
        with tempfile.TemporaryDirectory(dir=os.environ.get("PI_SCRATCH_DIR")) as temp:
            output = Path(temp)
            iconset = output / "AppIcon.iconset"
            iconset.mkdir()
            (iconset / "icon_64x64.png").write_bytes(b"stale")
            EXPORTER.make_icon(output_dir=output)
            expected = {}
            for points, scale in EXPORTER.ICON_SIZES:
                suffix = "@2x" if scale == 2 else ""
                expected[f"icon_{points}x{points}{suffix}.png"] = points * scale
            self.assertEqual({p.name for p in iconset.iterdir()}, set(expected))
            for name, pixels in expected.items():
                with self.subTest(name=name), Image.open(iconset / name) as image:
                    self.assertEqual(image.size, (pixels, pixels))
                    self.assertEqual(image.mode, "RGBA")
                    self.assertEqual(image.getpixel((0, 0))[3], 0)
            with Image.open(output / "AppIcon.icns") as image:
                self.assertEqual(image.size, (1024, 1024))
                self.assertEqual(image.convert("RGBA").tobytes(),
                                 EXPORTER.render_icon().tobytes())

    def test_blank_source_is_rejected(self):
        with tempfile.TemporaryDirectory(dir=os.environ.get("PI_SCRATCH_DIR")) as temp:
            source = Path(temp) / "blank.png"
            Image.new("RGBA", (1024, 1024)).save(source)
            with self.assertRaisesRegex(ValueError, "visible artwork"):
                EXPORTER.render_icon(source)


if __name__ == "__main__":
    unittest.main(verbosity=2)
