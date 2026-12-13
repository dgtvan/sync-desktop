"""Convert the source artwork into the multi-size .ico the tray icon needs.

Usage: python make_icon.py <source.png> <out.ico>

Windows picks the closest size from the file, so several are included: a tray icon
rendered from a single 64px image looks soft at 16px.
"""
import sys

from PIL import Image

SIZES = [16, 20, 24, 32, 40, 48, 64]


def main():
    src, out = sys.argv[1], sys.argv[2]
    img = Image.open(src).convert("RGBA")
    if img.width != img.height:
        side = max(img.size)
        square = Image.new("RGBA", (side, side), (0, 0, 0, 0))
        square.paste(img, ((side - img.width) // 2, (side - img.height) // 2))
        img = square
    img.save(out, format="ICO", sizes=[(s, s) for s in SIZES])
    print(f"wrote {out} from {src} at sizes {SIZES}")


if __name__ == "__main__":
    main()
