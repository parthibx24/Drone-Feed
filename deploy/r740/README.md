# star9 on the R740

star9's central server ([`star9.compose.yml`](star9.compose.yml)) runs on the
Dell PowerEdge R740 (private 172.16.0.248), next to the APBN Mavic 3T
instance (Mavic-3t-System `deploy/apbn/`). The public machine 27.131.14.94
forwards to it; for star9: TCP 80/443 (domains), TCP+UDP 8555 (WebRTC) and
UDP 40000 (Tailscale direct connections from the Pis on 4G).

- **Dokploy:** project "Starwatch star9", Compose app "star9 server"
  (Provider: Raw, this file). File mount `gateway.yaml`; environment
  `SESSION_SECRET`, `AI_INGEST_TOKEN`, `CLOUDCMD_PASSWORD`,
  `ANTHROPIC_API_KEY` (optional), `TS_AUTHKEY` (only for a fresh Tailscale
  login); detector knobs `DETECTOR_THREADS`, `DETECTOR_CPUS`, `TILE_VISIBLE`,
  `DETECTOR_MODEL`.
- **Domains:** `dashboard.`, `cams.`, `grafana.` and `loki.drone.starwatch.1b830e5e.sslip.io`,
  `configfs.starwatch.1b830e5e.sslip.io`; `dashboard.drone.starwatch.geniea.app`
  and `kotwali.ws.mavlink.drone.starwatch.geniea.app` once their DNS (Vercel)
  points to 27.131.14.94.
- **Moving from the old server:** stop the old stack, copy the volumes
  (`drone-tailnet` keeps the Tailscale identity `central-drone-server`,
  100.122.150.85, so the Pis need no change; `media-configs` holds
  go2rtc.yaml, which needs `webrtc.candidates: [27.131.14.94:8555]` behind
  NAT), deploy, then copy `recordings` (about 10 GB) in the background.
