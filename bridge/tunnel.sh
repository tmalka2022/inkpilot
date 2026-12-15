#!/bin/sh
# Keep the reverse tunnel to the reMarkable up: tablet 127.0.0.1:8765 -> Mac hc-bridge.
set -eu
HOST=${RM_HOST:-root@10.11.99.1}
while true; do
  rc=0
  ssh -N -o ConnectTimeout=5 -o ServerAliveInterval=10 -o ServerAliveCountMax=3 -o ExitOnForwardFailure=yes \
    -R 8765:127.0.0.1:8765 "$HOST" || rc=$?
  echo "tunnel: ssh to $HOST exited ($rc), retry in 3s" >&2
  sleep 3
done
