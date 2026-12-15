#!/bin/bash
# Install Tailscale (userspace networking) on the RM2 over USB; re-run after every OS update.
# Prerequisite: the tablet is on Wi-Fi with a synced clock. See docs/TAILSCALE.md.
set -euo pipefail
HOST=${RM_HOST:-root@10.11.99.1}
die() { echo "install-tailscale: $*" >&2; exit 1; }
for c in curl python3 tar ssh scp; do command -v "$c" >/dev/null || die "'$c' is not in PATH"; done
if command -v sha256sum >/dev/null; then SHA=(sha256sum); else SHA=(shasum -a 256); fi
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT

VERSION=${TS_VERSION:-$(curl -fsSL 'https://pkgs.tailscale.com/stable/?mode=json' | python3 -c 'import json,sys; print(json.load(sys.stdin)["TarballsVersion"])')} \
    || die "cannot read the stable version from pkgs.tailscale.com; set TS_VERSION"
case "$VERSION" in ''|*[!0-9.]*) die "bad Tailscale version '$VERSION'" ;; esac
TGZ="tailscale_${VERSION}_arm.tgz"
echo "Tailscale $VERSION"
curl -fsSL -o "$WORK/$TGZ" "https://pkgs.tailscale.com/stable/$TGZ"
curl -fsSL -o "$WORK/$TGZ.sha256" "https://pkgs.tailscale.com/stable/$TGZ.sha256"
# Compare here: with a malformed checksum line the BSD sha256sum of macOS gives exit 0 for '-c'.
read -r WANT _ < "$WORK/$TGZ.sha256" || true
case "$WANT" in *[!0-9a-f]*) WANT= ;; esac
GOT=$("${SHA[@]}" "$WORK/$TGZ")
[ ${#WANT} -eq 64 ] && [ "${GOT%% *}" = "$WANT" ] || die "sha256 of $TGZ does not match (want '$WANT', got '${GOT%% *}')"
tar -xzf "$WORK/$TGZ" -C "$WORK"
SRC="$WORK/tailscale_${VERSION}_arm"

ssh "$HOST" 'mkdir -p /home/root/tailscale /home/root/.local/share/tailscale' \
    || die "cannot reach $HOST (is the tablet connected? RM_HOST overrides the address)"
# A running tailscaled holds its binary; rename over it, as writing in place fails with ETXTBSY.
scp -q "$SRC/tailscale" "$HOST:/home/root/tailscale/tailscale.new"
scp -q "$SRC/tailscaled" "$HOST:/home/root/tailscale/tailscaled.new"
ssh "$HOST" 'set -e
cd /home/root/tailscale
chmod 755 tailscale.new tailscaled.new
mv -f tailscale.new tailscale
mv -f tailscaled.new tailscaled
cat > /etc/systemd/system/tailscaled.service <<UNIT
[Unit]
Description=Tailscale (userspace networking)
Requires=home.mount
After=home.mount network-online.target
Wants=network-online.target

[Service]
ExecStart=/home/root/tailscale/tailscaled --tun=userspace-networking --statedir=/home/root/.local/share/tailscale --socks5-server=127.0.0.1:1055 --port=41641
Restart=on-failure
RestartSec=5

[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable tailscaled
systemctl restart tailscaled
sleep 2
systemctl is-active tailscaled' \
    || die "the install on $HOST failed or tailscaled is not active; examine: ssh $HOST journalctl -u tailscaled -n 30"
echo "Next (you): ssh $HOST /home/root/tailscale/tailscale up --hostname=remarkable --shields-up  # then open the login URL it prints"
