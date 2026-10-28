#!/usr/bin/env python3
"""Export the committed BotsTeam artwork as a standard macOS icon set."""
from pathlib import Path
import subprocess

from PIL import Image

ROOT = Path(__file__).resolve().parent.parent
SOURCE = ROOT / "resources/packaging/AppIcon-source.png"
ICON_SIZES = ((16, 1), (16, 2), (32, 1), (32, 2), (128, 1),
              (128, 2), (256, 1), (256, 2), (512, 1), (512, 2))


def render_icon(source=SOURCE):
    with Image.open(source) as original:
        image = original.convert("RGBA")
    # Remove nearly invisible generation noise before centering the artwork.
    alpha = image.getchannel("A").point(lambda value: 0 if value < 16 else value)
    bounds = alpha.getbbox()
    if bounds is None:
        raise ValueError("App icon source must contain visible artwork")
    image.putalpha(alpha)
    artwork = image.crop(bounds)
    artwork.thumbnail((920, 920), Image.Resampling.LANCZOS)
    icon = Image.new("RGBA", (1024, 1024), (0, 0, 0, 0))
    icon.alpha_composite(artwork, ((1024 - artwork.width) // 2,
                                 (1024 - artwork.height) // 2))
    return icon


def make_icon(source=SOURCE, output_dir=ROOT / "build"):
    output_dir = Path(output_dir)
    iconset = output_dir / "AppIcon.iconset"
    iconset.mkdir(parents=True, exist_ok=True)
    # Older versions emitted nonstandard 64px names; do not retain stale slots.
    for old_png in iconset.glob("*.png"):
        old_png.unlink()
    icon = render_icon(source)
    icon.save(output_dir / "icon_1024.png")
    for points, scale in ICON_SIZES:
        suffix = "@2x" if scale == 2 else ""
        pixels = points * scale
        icon.resize((pixels, pixels), Image.Resampling.LANCZOS).save(
            iconset / f"icon_{points}x{points}{suffix}.png")
    destination = output_dir / "AppIcon.icns"
    subprocess.run(["iconutil", "-c", "icns", str(iconset), "-o",
                    str(destination)], check=True)
    print(f"Generated {destination}")


if __name__ == "__main__":
    make_icon()
