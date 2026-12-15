# Plan: Tailscale on the reMarkable 2

Status: **done and tested on 2026-12-14** (OS 3.27.3.0, Tailscale 1.106.5, userspace networking).

## How it works now

- `tailscaled` runs as a systemd unit with `--tun=userspace-networking --socks5-server=127.0.0.1:1055`. It uses about 33 MB RSS.
- The backend dials the USB tunnel (`127.0.0.1:8765`) first. If that fails, it dials the `addr` in `/home/root/.config/hc-dash/bridge.conf` through the SOCKS5 proxy. The dashboard header shows `ONLINE · USB` or `ONLINE · TAILSCALE`.
- The bridge listens on the Mac's tailnet IP only with `-listen-tailnet <mac-tailnet-ip>:8765 -allow-peer <tablet-tailnet-ip>`. It refuses every other peer, and the token is still required.
- The tablet runs with `--shields-up`: no tailnet peer can connect in. Only the tablet dials out to the bridge. To allow inbound connections (for example SSH over the tailnet), add `shields=off` to `bridge.conf`.
- The dashboard header shows the Tailscale state (on with the IP, off, login needed) and a **Connect / Disconnect** button (`tailscale up` / `tailscale down`). Disconnect needs a second tap while the link uses the tailnet. When Tailscale stops, the backend drops the tailnet link at once and dials again.
- Tested: failover from USB to the tailnet in about 2 s, a refused non-allowed peer, and Disconnect then Connect from the button.

The plan below is the original design record.

## Facts that shape the design

- The RM2 kernel has no `/dev/net/tun`. Tailscale can run only with `--tun=userspace-networking` (checked on the device; [remarkable.guide](https://remarkable.guide/tech/tailscale.html)). The vellum `tun` package excludes the RM2.
- In userspace mode, other programs reach the tailnet only through the SOCKS5/HTTP proxy of `tailscaled` (`--socks5-server`) or `tailscale nc` ([Tailscale KB 1112](https://tailscale.com/kb/1112/userspace-networking)).
- `dropbear` listens only through socket units bound to `usb1` and `wlan0` (`dropbear-wlan.socket`: `BindToDevice=wlan0`, which needs `rm_enable_ssh_wifi_marker`). It does not listen on `127.0.0.1`. So inbound tailnet traffic to port 22 would not reach dropbear, and the current `ssh -R` design does not work over the tailnet as is.
- `chronyd` runs on the tablet. The clock (now about 6 months wrong) syncs as soon as the tablet is online. TLS for Tailscale needs a correct clock.
- Free memory is about 650 MB. A `tailscaled` RSS of 30–60 MB fits (assumption; measure it).
- Packages: vellum `tailscale` 1.104.5 (armv7). Without vellum, use the official static binary `tailscale_<ver>_arm.tgz` from pkgs.tailscale.com, copied over USB.

## Blocker (solved: the tablet joined a WPA2 network)

The RM2 cannot join a Wi-Fi network that is WPA3-SAE only. Do one of these:
1. Set the network to WPA2/WPA3 transition mode on the access point.
2. Join a WPA2 network.

## Design: the tablet dials out through the SOCKS5 proxy

```
backend (tablet) --SOCKS5 localhost:1055--> tailscaled (userspace) ==tailnet==> Mac <mac-tailnet-ip>:8765 hc-bridge
```

- The bridge also listens on the Mac's tailnet IP (`-listen-tailnet <mac-tailnet-ip>:8765`, a second listener next to `127.0.0.1:8765`). The token stays required.
- The backend reads `/home/root/.config/hc-dash/bridge.conf`:
  - `addr=<mac-tailnet-ip>:8765`
  - `socks=127.0.0.1:1055` (required when `addr` is not a loopback address; without it the backend does not dial, so the token never leaves the tablet in clear text)
  - Without the file it keeps dialing `127.0.0.1:8765`, the USB tunnel.
- The backend uses a small SOCKS5 CONNECT client (stdlib only, about 50 lines). Reconnect and backoff stay as they are.
- USB stays the fallback and the development path.

This design needs no change to dropbear and no `ssh -R`, and it works on any Wi-Fi.

## Install steps (after Wi-Fi works)

1. **Agent:** download the static ARM build on the Mac, check its sha256, then copy `tailscale` and `tailscaled` to `/home/root/tailscale/`.
2. **Agent:** write `/etc/systemd/system/tailscaled.service` with `Requires=home.mount` and `After=home.mount network-online.target`. The command is:
   `ExecStart=/home/root/tailscale/tailscaled --tun=userspace-networking --statedir=/home/root/.local/share/tailscale --socks5-server=127.0.0.1:1055 --port=41641`
3. **Agent:** run `systemctl enable --now tailscaled`.
4. **You:** run `tailscale up --hostname=remarkable --shields-up`, open the login URL that it prints, and approve the device. No auth key passes through the agent.
5. **You (recommended):** add a tailnet ACL that lets the tablet reach only `mac:8765`, and lets nothing reach the tablet.
6. **Agent:** add the second bridge listener and the backend SOCKS dial, write `bridge.conf`, and test with USB unplugged.

## Risks

- ☠️ An OS update replaces the root partition and removes the unit file in `/etc`. Binaries and state in `/home` survive. Keep an `install-tailscale.sh` in the repo, and run it again after each update.
- Sleep: Wi-Fi stops while the tablet sleeps. The backend reconnects with its backoff. `tailscaled` must survive the Wi-Fi restart (it does on other Linux devices; verify on the tablet).
- Battery: Wi-Fi left on with keepalives costs battery. Measure it in M4.
- Memory and CPU of `tailscaled` on 2× Cortex-A7 at 792 MHz: measure after install.
- If the tailnet is down, the dashboard shows OFFLINE. USB still works.

## Acceptance test

With USB unplugged and the tablet on Wi-Fi, the dashboard shows ONLINE and live sessions in 10 s or less after the app opens. It reconnects by itself after the tablet sleeps and wakes.
