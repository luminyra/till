#!/bin/sh
# Makes the console's icons from till's logo, the same art as the README's
# (artwork/site-style-logos/till/logo.webp in the Luminyra workspace).
# macOS: uses sips. Run from web/.
set -eu
for size in 32 180 192; do
  sips -s format png -z "$size" "$size" public/logo.webp --out "public/icon-$size.png" >/dev/null
done
