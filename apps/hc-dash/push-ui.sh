#!/bin/bash
# Hot reload: copy only the UI; the running backend sees the new mtime and reloads it.
set -euo pipefail
cd "$(dirname "$0")"
HOST=${RM_HOST:-root@10.11.99.1}
scp -q ui/Dash.qml "$HOST:/home/root/xovi/exthome/appload/hc-dash/ui/Dash.qml"
