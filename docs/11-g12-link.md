# 11 — Drones flown with a Skydroid G12

An ArduPilot drone with a Skydroid C12 camera, flown with a **Skydroid G12** handheld ground station, joins the dashboard through the G12 itself. The drone needs no companion computer and no SIM. The G12's own internet (SIM, Wi-Fi or tethering) carries everything:

```
ArduPilot ─serial─ GR01 ═radio═ G12 ─ StarWatch Link app
                                       │  g12-link (Go, inside the app)
                                       │   ├─ router ─ radio (local UDP 14551/14552)
                                       │   ├─ gimbal bridge ─UDP─► C12 (192.168.144.108)
                                       │   ├─ QGroundControl on the G12 (optional)
                                       │   └─ video relay ◄─RTSP─ C12
                                       │
                                       └─WSS (443)─► drone-gateway ─► mediamtx ─► go2rtc ─► browsers
```

It is the third way a drone reaches StarWatch:

| Drone | What links it to the server | Where it runs |
|---|---|---|
| star9 (ArduPilot + C12) | mavlink-router + gimbal-bridge on a Raspberry Pi with 4G, over Tailscale | on the drone |
| Mavic 3T | StarWatch Pilot on the DJI RC → dji-bridge | on the controller |
| **G12 drone** (ArduPilot + C12) | **StarWatch Link** on the G12 → the gateway's link endpoint | **on the controller** |

## What runs where

**On the G12: [`drone/g12link`](../drone/g12link/)**, started as the program [`drone/cmd/g12-link`](../drone/cmd/g12-link/main.go) by the StarWatch Link Android app (its own repository). It does on the G12 what mavlink-router and gimbal-bridge do on star9's Pi:

- **Router** ([`router.go`](../drone/g12link/router.go)). Skydroid's system service relays the GR01's data port to local UDP: it sends the aircraft's MAVLink to port 14551, and takes MAVLink for the aircraft on 127.0.0.1:14552 (G12 manual V2.1, section 11, the same settings QGroundControl uses). The router copies every frame between the radio, the server, the gimbal bridge and, if enabled, QGroundControl on the G12. It decodes only heartbeats, for the app's status.
- **Gimbal bridge.** star9's [`drone/bridge`](../drone/bridge/) runs in the same process, so the C12 appears as camera 100 and gimbal 154, and the dashboard's gimbal, zoom, photo and recording controls work exactly as on star9. The router pushes to it on a loopback UDP port, as mavlink-router does on the Pi.
- **Video relay** ([`video.go`](../drone/g12link/video.go)). For each C12 stream (visible `:554/stream=1`, thermal `:555/stream=2`), it pulls the RTSP and republishes it on the server as `<stream_prefix>_camera` / `_thermal`, without re-encoding. If either side fails, it reconnects with backoff from 2 to 30 s.

**On the server: the gateway's link endpoint** ([`server/gateway/link.go`](../server/gateway/link.go)). A drone with a `link:` section in `gateway.yaml` connects in, because the gateway cannot reach a G12 behind a mobile network:

- `GET /api/v1/link/{id}/mavlink`: a WebSocket that becomes a MAVLink channel of the drone's node. From there on, the gateway treats the drone like star9.
- `GET /api/v1/link/{id}/video`: a WebSocket that becomes one TCP connection to `link.video` (mediamtx), over which the app publishes RTSP. Each stream uses its own WebSocket.

## Security

- The G12 needs **nothing but HTTPS** to the dashboard's domain. No MAVLink or RTSP port is exposed, and the drone is not reachable from the internet.
- Each drone has its **own link token**, at least 24 characters, sent as `Authorization: Bearer`. The link routes accept only that token: user logins and API tokens are refused there, and the link token works nowhere else. A wrong token gets the same 401 as an unknown drone.
- Anyone who holds the link token can act as the drone. If a G12 is lost, change `G12_LINK_TOKEN` and redeploy.
- mediamtx has no published port: only the gateway reaches it, on behalf of a linked drone.

## What happens when something drops

| Lost | Effect |
|---|---|
| The G12's internet | The pilot keeps full control with the sticks; the dashboard shows the drone offline. The app reconnects every 2 s, and a new connection replaces a stale one at once. |
| Radio between G12 and drone | Same as without StarWatch: ArduPilot's radio failsafe. The dashboard says "the G12 is connected but hears no aircraft". |
| The app | Only the dashboard link stops; Skydroid's service keeps the radio. |

The gateway's GCS heartbeat reaches ArduPilot through the G12, so with `FS_GCS_ENABLE` set, losing the G12's internet triggers the GCS failsafe. Leave it off unless that is what you want; the RC failsafe still applies.

## The G12 itself

From the G12 manual V2.1 and Skydroid's SDK notes:

- **System build 20250110 or later.** Skydroid moved the G12's data link to UDP in that build.
- **GR01 baud = ArduPilot's `SERIALn_BAUD`** for the port the GR01 is wired to (57600, 115200 or 921600). Set it in the G12's Device Assistant, Advanced options (password 999).
- **Close the G12 Assistant and other Skydroid apps** before starting StarWatch Link. The manual asks the same for QGroundControl: they use the same data and video ports.
- **QGroundControl on the G12** can run beside StarWatch Link. Turn on "Share with QGroundControl" in the app, and in QGroundControl use its default UDP link (port 14550) instead of the 14551/14552 link from the manual, which the app now holds.
- The C12 must be on the radio's 192.168.144.x network at 192.168.144.108, as on star9.

## Adding a G12 drone

1. In `gateway.yaml`, a drone with `link:` and no `mavlink` ([`deploy/g12/gateway.example.yaml`](../deploy/g12/gateway.example.yaml)), and its two streams in `go2rtc.yaml`.
2. A long random token in the Environment tab, for example `openssl rand -hex 24`, and a redeploy.
3. In StarWatch Link on the G12: the dashboard's address, the drone id and the token.

Each owner gets an instance of their own ([10-drone-types.md](10-drone-types.md#limits)). Deployment steps: [`deploy/g12/README.md`](../deploy/g12/README.md).

## Bench test without the app

The same program runs over adb, which is useful to check the radio before the app is installed:

```
GOOS=android GOARCH=arm64 CGO_ENABLED=0 go build -o g12-link ./drone/cmd/g12-link
adb push g12-link /data/local/tmp/ && adb shell chmod 755 /data/local/tmp/g12-link
adb shell /data/local/tmp/g12-link                       # radio and gimbal only: watch "aircraft": true
adb shell LINK_TOKEN=… /data/local/tmp/g12-link -server https://… -drone-id g12 -dns 8.8.8.8
```

## Tests

[`drone/g12link/link_test.go`](../drone/g12link/link_test.go) runs the whole path without hardware: a simulated autopilot on the radio's UDP ports, g12-link, the real gateway, a fake C12, and RTSP servers in place of the camera and mediamtx. It checks telemetry, a mode change and arming, a gimbal command at the C12, video at the ingest, and that wrong tokens link nothing.

## Not verified yet

- On a real G12: the radio ports, the C12's streams through the G12, and whether Android or Skydroid's services stop the app in the background. The app runs as a foreground service for this reason.
- Against the real mediamtx: the tests use gortsplib's server, the library mediamtx is built on.
- Over 4G: the bitrate of two C12 streams. The thermal stream can be turned off in the app.
