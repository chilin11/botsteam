# BotsTeam packaging artwork

- `AppIcon-source.png`: original generated artwork, preserved without modification.
- `AppIcon.png`: normalized 1024 × 1024 RGBA icon with transparent margins.
- `AppIcon.icns`: shipping macOS icon, including all ten standard 1×/2× slots.

- `trayTemplate.svg`: source of the macOS menu bar icon. `trayTemplate.png` and
  `trayTemplate@2x.png` are its 18 × 18 and 36 × 36 renders; macOS uses only their
  alpha channel, so re-render both after changing the SVG.

Regenerate the app icon on macOS with Python 3, Pillow, and `iconutil`:

```sh
python3 scripts/make-icon.py
cp build/icon_1024.png resources/packaging/AppIcon.png
cp build/AppIcon.icns resources/packaging/AppIcon.icns
python3 scripts/icon-regression.test.py
```

The exporter removes near-transparent noise, centers the artwork within a 920px
bounding box, and preserves the generated silhouette. App builds always refresh
the icon from the tracked `.icns`; CI checks source/PNG/ICNS consistency and the
bundled resource. No image model is needed during builds.

## Original generation prompt

Design one production-ready macOS app icon for BotsTeam, a minimalist AI development team app. Square 1024x1024 composition. One large friendly premium white ceramic robot head is centered on a graphite charcoal rounded-square tile, with a deep black glass visor and two simple icy cyan luminous rounded eyes. Add two small recessed companion-robot silhouettes subtly behind its left and right shoulders to suggest teamwork, but the main head remains immediately recognizable at 32px. Modern restrained Apple-like industrial design, sophisticated soft 3D rendering, calm and professional, not a childish mascot. No letters, no words, no code symbols, no rocket, no outer frame, no neon gradient. The rounded dark tile occupies coordinates approximately 52 to 972, with radius around 210. Outside the tile must be transparent if supported, otherwise pure white #ffffff with no shadow bleeding onto the white area so it can be isolated cleanly. Straight-on orthographic view, perfectly centered, generous clear margins, beautifully balanced silhouette, crisp edges. Lighting only inside the tile. Deliver just the icon image, not a device mockup or presentation.
