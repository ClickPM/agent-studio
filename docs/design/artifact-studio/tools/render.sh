#!/usr/bin/env bash
# Render preview/*.html to renders/<Board>@2x.png with headless Chromium.
# CHROME may point at any Chromium binary; defaults to Playwright's cache.
set -euo pipefail
cd "$(dirname "$0")/.."
node tools/build-preview.mjs
CHROME="${CHROME:-$(ls -d "$HOME"/Library/Caches/ms-playwright/chromium-*/chrome-mac*/Google\ Chrome\ for\ Testing.app/Contents/MacOS/Google\ Chrome\ for\ Testing 2>/dev/null | tail -1)}"
[ -x "$CHROME" ] || { echo "set CHROME to a Chromium binary" >&2; exit 1; }
# Board sizes come from canvas/canvas.json.
node -e '
const b = require("./canvas/canvas.json").boards;
for (const [f, v] of Object.entries(b)) console.log(f.replace(".dc.html", ""), v.w, v.h);
' | while read -r name w h; do
  "$CHROME" --headless=new --disable-gpu --hide-scrollbars --force-device-scale-factor=2 \
    --window-size="$w,$h" --screenshot="$PWD/renders/$name@2x.png" "file://$PWD/preview/$name.html" >/dev/null 2>&1
  echo "renders/$name@2x.png"
done
