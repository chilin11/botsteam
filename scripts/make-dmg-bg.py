#!/usr/bin/env python3
import os
import sys
from PIL import Image, ImageDraw, ImageFont

def make_dmg_background(output_path, width=660, height=420):
    img = Image.new("RGBA", (width, height), (11, 11, 15, 255))
    draw = ImageDraw.Draw(img)

    # Outer subtle border
    draw.rectangle([1, 1, width - 2, height - 2], outline=(255, 255, 255, 24), width=1)

    # Center arrow from Left (BotsTeam.app at x=180) to Right (Applications at x=480)
    # Arrow between x=270 and x=390, y=190
    arrow_color = (255, 255, 255, 70)
    glow_color = (6, 182, 212, 100) # Cyan accent
    
    # Glow track
    draw.line([(280, 200), (370, 200)], fill=glow_color, width=3)
    # Main arrow line
    draw.line([(280, 200), (370, 200)], fill=(255, 255, 255, 180), width=2)
    
    # Arrow head
    draw.polygon([(380, 200), (365, 192), (368, 200), (365, 208)], fill=(255, 255, 255, 220))

    # Bottom guidance text
    text_en = "Drag BotsTeam into Applications to install"
    text_zh = "拖拽 BotsTeam 至 Applications 完成安装"
    
    # Use standard system font or default font
    try:
        font = ImageFont.truetype("/System/Library/Fonts/SFProText-Regular.otf", 12)
        font_zh = ImageFont.truetype("/System/Library/Fonts/PingFang.ttc", 11)
    except:
        font = font_zh = ImageFont.load_default()

    # Draw centered helper texts
    draw.text((width // 2, 335), text_zh, fill=(160, 160, 175, 200), font=font_zh, anchor="mm")
    draw.text((width // 2, 355), text_en, fill=(120, 120, 135, 180), font=font, anchor="mm")

    os.makedirs(os.path.dirname(os.path.abspath(output_path)), exist_ok=True)
    img.save(output_path, "PNG")
    print(f"DMG Background generated: {output_path} ({width}x{height})")

if __name__ == "__main__":
    out = sys.argv[1] if len(sys.argv) > 1 else "build/dmg-background.png"
    make_dmg_background(out)
