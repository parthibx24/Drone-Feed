# G12 instance

A dashboard and video server for ArduPilot drones flown with a Skydroid G12 that runs StarWatch Link. How the link works: [docs/11-g12-link.md](../../docs/11-g12-link.md). Compose file: [`compose.yml`](compose.yml).

## Network

The G12 connects over HTTPS only. Besides 80/443, which Traefik already serves, the instance needs one port for browsers:

| Port | To | Used by |
|---|---|---|
| TCP + UDP 8557 | go2rtc | WebRTC live video to browsers |

8557, because the APBN Mavic 3T instance uses 8556 and star9 uses 8555. On the R740, add TCP and UDP 8557 to the forwarding on the public machine (the `starwatch-forward` unit). Without it, video still plays over HTTPS (MSE), only with more delay.

## Dokploy app

1. **Create:** Project → Compose, provider **Raw**, with the contents of `compose.yml`. The dashboard builds from the Drone-Feed commit pinned in it; change the pin to deploy a newer one.
2. **File mounts** (Advanced → Volumes → File mount), each with the path shown:
   - `gateway.yaml`, from [`gateway.example.yaml`](gateway.example.yaml): logins, domain, drones;
   - `go2rtc.yaml`, from [`go2rtc.example.yaml`](go2rtc.example.yaml): the server's public IP, streams.
3. **Environment:**
   - `SESSION_SECRET`: `openssl rand -hex 32`;
   - `G12_LINK_TOKEN`: `openssl rand -hex 24`. The same value goes into the app. One token per drone.
4. **Domains** (HTTPS, Let's Encrypt):

   | Service | Port | Domain, e.g. |
   |---|---|---|
   | `dashboard` | 8091 | `g12.1b830e5e.sslip.io` |
   | `go2rtc` | 1984 | `cams.g12.1b830e5e.sslip.io` |

5. **Deploy.**

## Connecting the G12

In StarWatch Link: server `https://<dashboard domain>`, drone id (`g12`), and the link token. The app shows the radio, the server and each stream. The drone appears in the dashboard once the app reports "Server connected" and "Aircraft".

A file-mount change needs a restart of the service that reads it (Dokploy recreates containers only when the compose changes).
