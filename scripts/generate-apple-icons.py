#!/usr/bin/env python3
"""Render the Source Bound book mark as opaque Apple touch icons (no dependencies)."""

import math
from pathlib import Path
import struct
import zlib

SITE = Path(__file__).resolve().parents[1] / 'site'
GREEN = bytes((40, 84, 66))
PAPER = bytes((252, 251, 246))


def render(size):
    n = size * 2
    pixels = bytearray(GREEN * (n * n))
    scale = n / 64

    def polygon(points, color):
        points = [(x * scale, y * scale) for x, y in points]
        edges = list(zip(points, points[1:] + points[:1]))
        for y in range(max(0, int(min(p[1] for p in points))), min(n, math.ceil(max(p[1] for p in points)))):
            scan = y + .5
            xs = sorted(x1 + (scan-y1)*(x2-x1)/(y2-y1) for (x1, y1), (x2, y2) in edges
                        if min(y1, y2) <= scan < max(y1, y2))
            for left, right in zip(xs[::2], xs[1::2]):
                a, b = max(0, math.ceil(left-.5)), min(n, math.ceil(right-.5))
                pixels[(y*n+a)*3:(y*n+b)*3] = color * (b-a)

    def circle(x, y, radius, color):
        polygon([(x+radius*math.cos(i*math.tau/32), y+radius*math.sin(i*math.tau/32)) for i in range(32)], color)

    def stroke(points, width, color):
        r = width / 2
        for (x1, y1), (x2, y2) in zip(points, points[1:]):
            length = math.hypot(x2-x1, y2-y1)
            dx, dy = -(y2-y1)*r/length, (x2-x1)*r/length
            polygon([(x1+dx,y1+dy),(x2+dx,y2+dy),(x2-dx,y2-dy),(x1-dx,y1-dy)], color)
        for x, y in points:
            circle(x, y, r, color)

    polygon([(19,12),(50,12),(50,51),(20,51),(16,50),(13,47),(12,43),(12,20),(13,16),(16,13)], PAPER)
    stroke([(20,13),(20,43)], 3, GREEN)
    stroke([(13,44),(49,44)], 3, GREEN)
    stroke([(29,23),(23,29),(29,35)], 3.5, GREEN)
    stroke([(39,23),(45,29),(39,35)], 3.5, GREEN)
    stroke([(20,48),(45,48)], 2, GREEN)
    rows = bytearray()
    for y in range(size):
        rows.append(0)  # PNG filter: none
        for x in range(size):
            i = ((2*y)*n + 2*x)*3
            for c in range(3):
                rows.append((pixels[i+c] + pixels[i+3+c] + pixels[i+3*n+c] + pixels[i+3*n+3+c] + 2)//4)

    def chunk(kind, data):
        return struct.pack('!I', len(data)) + kind + data + struct.pack('!I', zlib.crc32(kind+data) & 0xffffffff)

    return (b'\x89PNG\r\n\x1a\n' + chunk(b'IHDR', struct.pack('!2I5B', size, size, 8, 2, 0, 0, 0))
            + chunk(b'IDAT', zlib.compress(bytes(rows), 9)) + chunk(b'IEND', b''))


if __name__ == '__main__':
    for size in (120, 152, 167, 180, 1024):
        name = 'apple-touch-icon.png' if size == 180 else f'apple-touch-icon-{size}x{size}.png'
        (SITE / name).write_bytes(render(size))
