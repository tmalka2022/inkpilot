#!/usr/bin/env python3
"""Inject a pen tap (or a swipe) on the RM2 at screen pixels: rm-tap.py X Y [X2 Y2]. RM_HOST overrides the ssh target."""
import os, struct, subprocess, sys

HOST = os.environ.get("RM_HOST") or "root@10.11.99.1"
EV_SYN, EV_KEY, EV_ABS = 0, 1, 3
BTN_TOOL_PEN, BTN_TOUCH = 0x140, 0x14A
ABS_X, ABS_Y, ABS_PRESSURE, ABS_DISTANCE = 0, 1, 0x18, 0x19


def ev(t, c, v):
    return struct.pack("<IIHHi", 0, 0, t, c, v)


def raw(sx, sy):
    # Digitizer is rotated 90 degrees from the portrait screen (libremarkable Rot270).
    return 20966 - round(sy * 20966 / 1872), round(sx * 15725 / 1404)


def pos(sx, sy):
    rx, ry = raw(sx, sy)
    return ev(EV_ABS, ABS_X, rx) + ev(EV_ABS, ABS_Y, ry)


def main():
    try:
        a = [float(x) for x in sys.argv[1:]]
    except ValueError:
        a = []
    if len(a) not in (2, 4):
        sys.exit("usage: rm-tap.py X Y [X2 Y2]   (screen pixels; RM_HOST overrides the ssh target)")
    if not all(0 <= x <= 1404 and 0 <= y <= 1872 for x, y in zip(a[::2], a[1::2])):
        sys.exit("rm-tap: a point is outside the 1404x1872 screen")
    x1, y1 = a[0], a[1]
    x2, y2 = (a[2], a[3]) if len(a) >= 4 else (x1, y1)
    groups = [ev(EV_KEY, BTN_TOOL_PEN, 1) + pos(x1, y1) + ev(EV_ABS, ABS_DISTANCE, 100) + ev(EV_SYN, 0, 0),
              ev(EV_KEY, BTN_TOUCH, 1) + ev(EV_ABS, ABS_PRESSURE, 2630) + ev(EV_ABS, ABS_DISTANCE, 0) + ev(EV_SYN, 0, 0)]
    steps = 12 if (x2, y2) != (x1, y1) else 0
    for i in range(1, steps + 1):
        groups.append(pos(x1 + (x2 - x1) * i / steps, y1 + (y2 - y1) * i / steps) + ev(EV_SYN, 0, 0))
    groups += [ev(EV_KEY, BTN_TOUCH, 0) + ev(EV_ABS, ABS_PRESSURE, 0) + ev(EV_ABS, ABS_DISTANCE, 100) + ev(EV_SYN, 0, 0),
               ev(EV_KEY, BTN_TOOL_PEN, 0) + ev(EV_SYN, 0, 0)]
    cmds, at = [], 0
    for g in groups:
        n = len(g) // 16
        cmds.append(f"dd if=/tmp/rm-tap.bin of=/dev/input/event1 bs=16 skip={at} count={n} 2>/dev/null; usleep 20000")
        at += n
    script = "cat > /tmp/rm-tap.bin && " + "; ".join(cmds) + "; rm -f /tmp/rm-tap.bin"
    rc = subprocess.run(["ssh", HOST, script], input=b"".join(groups)).returncode
    if rc != 0:
        sys.exit(f"rm-tap: ssh {HOST} failed (exit {rc})")


if __name__ == "__main__":
    main()
