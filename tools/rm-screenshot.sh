#!/bin/bash
# Grab the RM2 screen (OS 3.24+, BGRA 1404x1872) from xochitl memory; offset from goMarkableStream.
set -euo pipefail
OUT=${1:-/tmp/rm-screen.png}
HOST=${RM_HOST:-root@10.11.99.1}
RAW=$(mktemp)
trap 'rm -f "$RAW"' EXIT
# Prefer an anonymous mapping sized for one BGRA frame (+ malloc header); else the old offset after fb0.
ssh "$HOST" 'P=$(pidof xochitl); F=10513152; A=""
[ -n "$P" ] || { echo "xochitl is not running" >&2; exit 1; }
while read r perm o d i path; do s=${r%-*}; e=${r#*-}; z=$(( 0x$e - 0x$s ))
  if [ "$perm" = "rw-p" ] && [ -z "$path" ] && [ $z -ge $F ] && [ $z -le $((F + 65536)) ]; then A=$((0x$s)); break; fi
done < /proc/$P/maps
if [ -z "$A" ]; then B=$(grep -A1 "/dev/fb0" /proc/$P/maps | tail -1 | cut -d- -f1)
  [ -n "$B" ] || { echo "no frame mapping in xochitl" >&2; exit 1; }; A=$((0x$B + 2629632)); fi
dd if=/proc/$P/mem bs=4096 skip=$((A/4096)) count=2570 2>/dev/null' > "$RAW" \
  || { echo "rm-screenshot: cannot read the frame from $HOST (RM_HOST overrides the address)" >&2; exit 1; }
python3 - "$RAW" "$OUT" <<'PY'
import sys, zlib, struct
d = open(sys.argv[1], 'rb').read()
W, H, off = 1404, 1872, 8
px = d[off:off + W * H * 4]
if len(px) < W * H * 4:
    sys.exit('rm-screenshot: short frame (%d bytes), no image written' % len(d))
rows = bytearray()
for y in range(H):
    rows.append(0)
    rows += px[y * W * 4 + 1:(y + 1) * W * 4:4]
def chunk(t, b): return struct.pack('>I', len(b)) + t + b + struct.pack('>I', zlib.crc32(t + b) & 0xffffffff)
png = b'\x89PNG\r\n\x1a\n' + chunk(b'IHDR', struct.pack('>IIBBBBB', W, H, 8, 0, 0, 0, 0)) + chunk(b'IDAT', zlib.compress(bytes(rows))) + chunk(b'IEND', b'')
open(sys.argv[2], 'wb').write(png)
PY
echo "$OUT"
