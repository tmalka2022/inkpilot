#!/bin/bash
# Build and install on the tablet. RM_HOST overrides the ssh target; HC_BRIDGE_ADDR=<mac-tailnet-ip>:8765 writes bridge.conf.
set -euo pipefail
cd "$(dirname "$0")"
HOST=${RM_HOST:-root@10.11.99.1}
APP=/home/root/xovi/exthome/appload/hc-dash
CONF=/home/root/.config/hc-dash
BRIDGE_ADDR=${HC_BRIDGE_ADDR:-}
BRIDGE_SOCKS=${HC_BRIDGE_SOCKS:-127.0.0.1:1055}
die() { echo "deploy: $*" >&2; exit 1; }
hostport() { [[ $1 =~ ^([A-Za-z0-9.-]+|\[[0-9A-Fa-f:]+\]):[0-9]+$ ]]; }
if [ -n "$BRIDGE_ADDR" ]; then
    hostport "$BRIDGE_ADDR" || die "HC_BRIDGE_ADDR must be host:port, got '$BRIDGE_ADDR'"
    hostport "$BRIDGE_SOCKS" || die "HC_BRIDGE_SOCKS must be host:port, got '$BRIDGE_SOCKS'"
fi
./build.sh
ssh "$HOST" "mkdir -p $APP/backend $APP/ui $APP/fonts $CONF && chmod 700 $CONF" \
    || die "cannot prepare $APP on $HOST (is the tablet connected? RM_HOST overrides the address)"
scp -q output/icon.png output/manifest.json output/resources.rcc "$HOST:$APP/"
scp -q fonts/DejaVuSansMono.ttf "$HOST:$APP/fonts/"
scp -q ui/Dash.qml "$HOST:$APP/ui/Dash.qml"
# A running backend survives UI close; rename over it, as writing in place fails with ETXTBSY.
scp -q output/backend/entry "$HOST:$APP/backend/entry.new"
ssh "$HOST" "chmod +x $APP/backend/entry.new && if cmp -s $APP/backend/entry.new $APP/backend/entry; then rm -f $APP/backend/entry.new; else mv -f $APP/backend/entry.new $APP/backend/entry; fi"
TOKEN="$HOME/.config/hc-bridge/token"
if [ -f "$TOKEN" ]; then
    ssh "$HOST" "umask 077 && cat > $CONF/token && chmod 600 $CONF/token" < "$TOKEN"
else
    echo "warning: $TOKEN missing; start the bridge once to create it" >&2
fi
if [ -n "$BRIDGE_ADDR" ]; then
    printf 'addr=%s\nsocks=%s\n' "$BRIDGE_ADDR" "$BRIDGE_SOCKS" \
        | ssh "$HOST" "umask 077 && cat > $CONF/bridge.conf && chmod 600 $CONF/bridge.conf"
    echo "wrote $CONF/bridge.conf (addr=$BRIDGE_ADDR socks=$BRIDGE_SOCKS)"
elif ! ssh "$HOST" "test -s $CONF/bridge.conf"; then
    echo "warning: $CONF/bridge.conf is absent on the tablet, so the backend has no tailnet route;" >&2
    echo "  run again with HC_BRIDGE_ADDR=<mac-tailnet-ip>:8765 (see docs/TAILSCALE.md)" >&2
fi
# A process whose exe link says "(deleted)" still runs a backend binary that this or an earlier deploy replaced.
OLD=$(ssh "$HOST" sh -s "$APP/backend/entry" <<'EOF' || true
for d in /proc/[0-9]*; do
    if [ "$(readlink "$d/exe" 2>/dev/null)" = "$1 (deleted)" ]; then echo "${d#/proc/}"; fi
done
EOF
)
OLD=${OLD//$'\n'/ }
echo "deployed to $HOST:$APP"
if [ -n "$OLD" ]; then
    echo "note: an old backend still runs on the tablet (pid $OLD); the new backend/entry is not active until it ends." >&2
    echo "  To replace it: close the dashboard on the tablet, run 'ssh $HOST kill $OLD', then open the dashboard again." >&2
    echo "  This step is not yet tested on the tablet. Do not end it while the dashboard is open:" >&2
    echo "  AppLoad then runs its terminate path, which docs/FINDINGS.md records as a xochitl crash." >&2
fi
