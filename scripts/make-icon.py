#!/usr/bin/env python3
import os
import subprocess
from PIL import Image, ImageDraw, ImageFont

def make_icon():
    size = 1024
    img = Image.new("RGBA", (size, size), (0, 0, 0, 0))
    draw = ImageDraw.Draw(img)

    # Rounded rectangle background with modern dark purple-blue gradient
    margin = 48
    corner = 200
    for y in range(margin, size - margin):
        ratio = (y - margin) / (size - 2 * margin)
        r = int(24 + ratio * 30)
        g = int(24 + ratio * 45)
        b = int(45 + ratio * 150)
        draw.line([(margin, y), (size - margin, y)], fill=(r, g, b, 255))

    # Mask with rounded corners
    mask = Image.new("L", (size, size), 0)
    mask_draw = ImageDraw.Draw(mask)
    mask_draw.rounded_rectangle([margin, margin, size - margin, size - margin], radius=corner, fill=255)
    img.putalpha(mask)

    # Draw Inner Glow and Border
    draw = ImageDraw.Draw(img)
    draw.rounded_rectangle([margin, margin, size - margin, size - margin], radius=corner, outline=(96, 165, 250, 180), width=8)

    # Core Logo: Stylized Rocket / Robot glyph with Glowing Chevron
    center_x, center_y = size // 2, size // 2 - 20
    # Wing Left
    draw.polygon([(center_x - 180, center_y + 160), (center_x - 70, center_y + 90), (center_x - 70, center_y + 240)], fill=(79, 70, 229, 230))
    # Wing Right
    draw.polygon([(center_x + 180, center_y + 160), (center_x + 70, center_y + 90), (center_x + 70, center_y + 240)], fill=(79, 70, 229, 230))
    # Rocket Body
    draw.polygon([(center_x, center_y - 240), (center_x + 110, center_y + 180), (center_x, center_y + 130), (center_x - 110, center_y + 180)], fill=(244, 244, 247, 255))
    # Thruster flame
    draw.polygon([(center_x - 45, center_y + 150), (center_x + 45, center_y + 150), (center_x, center_y + 290)], fill=(244, 63, 94, 240))
    draw.polygon([(center_x - 22, center_y + 150), (center_x + 22, center_y + 150), (center_x, center_y + 240)], fill=(251, 191, 36, 255))
    # Central Core Porthole (Cyan eye)
    draw.ellipse([center_x - 44, center_y - 44, center_x + 44, center_y + 44], fill=(6, 182, 212, 255), outline=(255, 255, 255, 255), width=6)
    draw.ellipse([center_x - 20, center_y - 20, center_x + 20, center_y + 20], fill=(255, 255, 255, 255))

    iconset_dir = "build/AppIcon.iconset"
    os.makedirs(iconset_dir, exist_ok=True)
    base_png = "build/icon_1024.png"
    img.save(base_png)

    sizes = [16, 32, 64, 128, 256, 512, 1024]
    for s in sizes:
        resized = img.resize((s, s), Image.LANCZOS)
        if s <= 512:
            resized.save(f"{iconset_dir}/icon_{s}x{s}.png")
        if s >= 32 and (s // 2) in sizes:
            half = s // 2
            resized.save(f"{iconset_dir}/icon_{half}x{half}@2x.png")

    subprocess.run(["iconutil", "-c", "icns", iconset_dir, "-o", "build/AppIcon.icns"], check=True)
    print("Generated build/AppIcon.icns successfully")

if __name__ == "__main__":
    make_icon()
