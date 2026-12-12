# 11 — Drones that connect in (the link endpoint)

Most drones are reached by the gateway: star9 over Tailscale, the Mavic 3T through dji-bridge. A drone flown with a **Skydroid G12** can't be: the G12 sits behind a mobile network. Instead, the StarWatch Link app on the G12 connects **in** to the gateway over HTTPS. The app, the program inside it (g12-link) and the G12's server instance are in their own repository, [Star-Technologies-Dev/G12-App](https://github.com/Star-Technologies-Dev/G12-App); this page covers only the gateway's side.

```
G12 (StarWatch Link) ─WSS (443)─► drone-gateway ─┬─ MAVLink channel of the drone's node
                                                 └─ TCP to mediamtx (RTSP publish)
```

## Configuration

A drone with a `link:` section and no `mavlink` ([03-drone-gateway.md](03-drone-gateway.md)):

```yaml
drones:
  - id: g12
    name: G12 drone
    stream_prefix: g12
    link:
      token: ${G12_LINK_TOKEN}   # at least 24 characters; one per drone
      video: mediamtx:8554       # where the app's RTSP goes
```

## Routes

Code: [`server/gateway/link.go`](../server/gateway/link.go). Both take only the drone's link token ([04-api.md](04-api.md#drone-link)).

- `GET /api/v1/link/{id}/mavlink`: a WebSocket that becomes a MAVLink channel of the drone's node. From there on the gateway treats the drone like star9. A new connection replaces a stale one at once.
- `GET /api/v1/link/{id}/video`: a WebSocket that becomes one TCP connection to `link.video`, over which the app publishes RTSP. Each stream uses its own WebSocket.

The telemetry has `link_app: true` while the app is connected, and the dashboard says why such a drone is offline.

## Security

- The drone needs nothing but HTTPS to the dashboard's domain. No MAVLink or RTSP port is exposed.
- Each drone has its own link token, sent as `Authorization: Bearer`. The link routes accept only that token: user logins and API tokens are refused there, and the link token works nowhere else. A wrong token gets the same 401 as an unknown drone.
- Anyone who holds the link token can act as the drone. If a G12 is lost, change the token and redeploy.

## Tests

[`server/gateway/link_test.go`](../server/gateway/link_test.go) checks the configuration rules and refused tokens. The whole path, with g12-link and a fake autopilot, is tested in the G12 repository (`link/g12link/link_test.go`).
