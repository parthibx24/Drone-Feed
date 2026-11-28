# 08 — Web UI

**Code:** [`frontend/src/`](../frontend/src/)

It's React 19 + TypeScript, built with Vite, and uses react-router for pages and Leaflet for maps. The visual design comes from the Figma "Drone Dashboard" frame: a fixed 1880 × 1200 canvas that scales with the window through `rem` ([`styles/global.css`](../frontend/src/styles/global.css)). New pages reuse the same tokens and components.

The look is "night instrument" ([`styles/tokens.css`](../frontend/src/styles/tokens.css)), shared with the StarWatch Pilot app:

- **Surfaces:** cool slate surfaces in four steps, separated by hairline borders rather than filled boxes. Panels over the video are translucent and blurred (`--color-scrim`).
- **Colour:** colour carries meaning only. Sky blue (`--color-accent`) marks what you can act on and what is selected; green, amber and red mark status. A status is never shown by colour alone; each dot comes with a word, spoken to screen readers in the top bar.
- **Type:** IBM Plex Sans, with tabular figures everywhere so live numbers keep their width. Telemetry is the one large element: a hairline readout with the unit set small after the number.
- **Radii:** one per level: buttons 8, cards 10, controls 12, panels 16. Chips and pills are fully round.

## Pages

| URL | Page | What it is for |
|---|---|---|
| `/login` | [`pages/Login`](../frontend/src/pages/Login/) | Sign in. Every other page redirects here when not logged in, then returns. |
| `/` | [`pages/Fleet`](../frontend/src/pages/Fleet/) | All drones: online, mode, armed, battery, GPS, altitude. Updates every 3 s. Old `/?host=…&name=<prefix>` links redirect to the matching drone. |
| `/drones/:id` | [`pages/Dashboard`](../frontend/src/pages/Dashboard/) | The original dashboard (video, statistics, compass, map, gimbal pad, recordings) plus a **Flight** panel and **Go to** on the map |
| `/drones/:id/mission` | [`pages/Mission`](../frontend/src/pages/Mission/) | Mission planner |
| `/drones/:id/params` | [`pages/Params`](../frontend/src/pages/Params/) | Autopilot parameters (not on DJI aircraft) |
| `/drones/:id/messages` | [`pages/Messages`](../frontend/src/pages/Messages/) | Autopilot messages (pre-arm errors, GPS, EKF, failsafes) |
| `/drones/:id/detections` | [`pages/Detections`](../frontend/src/pages/Detections/) | AI event log: filter by drone, type, label and time; snapshot, positions and a Google Maps link for each event |

Every drone page shares one live WebSocket ([`context/DroneContext.tsx`](../frontend/src/context/DroneContext.tsx)), so switching tabs does not reconnect.

## Per-drone controls

Drones of different kinds share the dashboard (an ArduPilot drone, a DJI Mavic 3T, …), so each shows only what it can do. `DroneContext` holds the drone's capabilities (from the drone list, then the WebSocket) and `can(feature)`. With it:

- the top bar lists Mission, Parameters and Detections only when offered, and [`RequireFeature`](../frontend/src/components/layout/RequireFeature.tsx) answers those URLs with "Not available on this drone" otherwise;
- the Flight panel shows the mode row, Arm, Take off, Land, RTL, Pause and Resume one by one, with DJI wording (Take control, Release, Return home) and the gateway's note when the aircraft's link can't fly;
- the gimbal pad, gimbal speed, zoom, Go to and the AI tab appear with their features (the map widens into the gimbal pad's place);
- the mission planner offers the drone's item types and checks its altitude frames; Start appears with `mission_start`;
- the Fleet page names each drone's kind (ArduCopter 4.7.0, DJI M3T).

Background: [10-drone-types.md](10-drone-types.md).

## Roles in the UI

| | Viewer | Operator |
|---|---|---|
| See video, telemetry, map, mission, parameters, messages, recordings | ✓ | ✓ |
| Gimbal, zoom, record | disabled | ✓ |
| Flight panel, map Go to | "View only" notice | ✓ |
| Speaker: say, loop, stop, volume, talk | status only | ✓ |
| Thermal and Aircraft tabs, measuring on the video | readings and settings only | ✓ |
| Edit, write or start missions; write parameters | read-only | ✓ |

The UI only hides or disables controls; the **server enforces roles** on every request.

## Safety confirmations

These ask for confirmation first:

- Arm
- Disarm while flying
- Take off
- Go to
- Write mission
- Delete the mission on the drone
- Start mission
- Write a parameter
- Turn obstacle avoidance off

Escape, the ✕ and a click outside the dialog cancel. Turning obstacle avoidance off puts the focus on Cancel, so Enter does not confirm it.

Land, RTL and Pause act **immediately**, because they are what you reach for in an emergency.

Every command reports the drone's real answer:
- success: "Armed", "Mode LOITER", …
- refusal: for example "Drone refused: FAILED" when pre-arm checks fail;
- "Drone offline" or "No answer from the drone".

## Dashboard additions

| What | How it works |
|---|---|
| **Flight panel** (sidebar, "Flight" tab) | Mode selector plus Set mode, Arm and Disarm, takeoff altitude (typed, or one tap on 5 / 10 / 20 / 30 / 50 m) plus Take off, then Land, RTL, Pause and Resume |
| **Recordings tab** | The original "Recent Recordings" list (the full library is still under the folder button on the video). **Preview** of a finished single-camera recording uses the browser's own `<video>` player on the MP4 the server made of it ([03-drone-gateway.md](03-drone-gateway.md)): it starts at once, seeks, and is decoded by the graphics hardware. Recordings with several camera tracks, and MKVs not yet converted, are decoded in the page ([`MultiTrackPlayer.ts`](../frontend/src/services/MultiTrackPlayer.ts)), which keeps 12 frames ahead per track so a slow fetch doesn't stutter. |
| **Speaker tab** (drones with a speaker only) | Type a message in English or বাংলা and **Say** it once or **Loop** it; **Stop**; volume slider; **Hold to talk** (or hold **T**) streams the computer's microphone live, with a level meter. The status line says why it can't play (no speaker, pilot app offline, StarWatch control not granted). The microphone needs the dashboard over HTTPS. Code: [`components/speaker`](../frontend/src/components/speaker/), [`services/MicStreamer.ts`](../frontend/src/services/MicStreamer.ts) (AudioWorklet resampling to 16 kHz). |
| **Thermal tab** (drones whose aircraft API offers it) | Measure Off / Spot / Area first, with the current reading (spot, or average, lowest and highest), then palette (with a colour swatch), gain High / Low with its range, and isotherm From / To °C with Apply and an on/off switch: one setting per row, sized to fit the sidebar. With measuring on and the thermal lens on the video, a click on the picture reads that point (a reticle with "36.4 °C") and a drag reads an area (average, lowest, highest). The Mavic 3T's thermal stream is 16:9 with the 640 × 512 image pillarboxed in its middle: only that image can be measured. Over the black bars the cursor shows "not allowed", clicks do nothing and drags are held to the image's edge; positions are still sent as fractions of the whole frame. Readouts move to stay on the image and clear of the video's top controls. "Read centre" measures without a pointer. When the aircraft colours the picture itself, the dashboard's own thermal filter is off. Code: [`components/aircraft`](../frontend/src/components/aircraft/), [`utils/imageRect.ts`](../frontend/src/utils/imageRect.ts). |
| **Aircraft tab** (drones whose aircraft API offers it) | Obstacle avoidance Brake / Bypass / Off (Off asks first, with Cancel focused) and which directions are sensing; RTK on/off with fix and satellites; a link to Messages, where the aircraft's health warnings appear. |
| Both | State from `GET /features` every 2 s ([`hooks/useAircraftFeatures.ts`](../frontend/src/hooks/useAircraftFeatures.ts)). Problems only are announced at the top of the tab (offline, no thermal camera, view only). Controls are off, with the reason, while the aircraft or the service is offline; the last known state stays without its live colours, and the video marks disappear rather than show old temperatures. The tabs' code is a separate chunk, loaded only for drones that have them. |
| **Go to** on the map | Appears for operators on drones that take go-to. Click Go to, click the map, then pick the height (the drone's current height first, then presets up to the altitude limit) and the speed (2 / 5 / 8 / 12 m/s, the last one kept for the next go-to) in the confirmation. An ArduPilot drone switches to GUIDED; a DJI aircraft uses DJI's fly-to through StarWatch Pilot, which asks the pilot for control first if StarWatch doesn't have it. The gateway refuses a go-to unless the drone is armed and flying. Code: [`GotoForm.tsx`](../frontend/src/components/dashboard/GotoForm.tsx). |
| **Mode names** | DJI aircraft report their flight state as the nearest ArduCopter mode (dji-bridge); the chips show DJI's terms instead: NORMAL, AUTO FLIGHT, MISSION, RETURN HOME, LANDING, AVOIDING ([`utils/modes.ts`](../frontend/src/utils/modes.ts)). |
| **Gimbal** | Hold-to-move now streams over the WebSocket at about 7 Hz. Releasing, closing the tab or losing the link stops the gimbal (the bridge's dead-man). |

## AI

Behaviour and the API contract are in [09-ai.md](09-ai.md). In the UI:

| What | Where |
|---|---|
| **Boxes over the video** | [`components/ai/DetectionOverlay.tsx`](../frontend/src/components/ai/DetectionOverlay.tsx), drawn in the page over the video iframe and fitted to the letterboxed picture. Yellow = people, teal = vehicles, grey = other. Boxes vanish 1.5 s after the last frame. |
| **Follow** | Operators click a box on the large feed; the followed box turns red and a "Following … · Stop" chip appears on the video ([`VideoStage.tsx`](../frontend/src/components/dashboard/VideoStage.tsx)). |
| **AI tab** (sidebar) | [`components/ai/AIPanel.tsx`](../frontend/src/components/ai/AIPanel.tsx): on/off switch (operators), detector state, live people and vehicle counts per camera, follow status, **Analyze frame** (optional question; uses the camera shown large), and recent events. Clicking an event opens [`EventModal`](../frontend/src/components/ai/EventDetails.tsx). |
| **Map** | Events from the last 30 minutes that have an estimated ground position are small dots on the dashboard map ([`MapTracker.setEvents`](../frontend/src/services/MapTracker.ts)). |

Live detections, follow state and new events arrive over the drone's WebSocket and are kept in [`DroneContext`](../frontend/src/context/DroneContext.tsx); [`useAIStatus`](../frontend/src/hooks/useAIStatus.ts) polls the status every 4 s, and [`useAIEvents`](../frontend/src/hooks/useAIEvents.ts) merges stored and live events. A server without AI support shows "AI is not available on this server" in the AI tab, and the rest of the UI works as before.

## Mission planner

- **Map:** click to add waypoints at the height under "New points at" (typed, or a preset: 10 / 20 / 30 / 50 / 80 / 120 m, capped at the altitude limit). **Apply to all** sets every waypoint and loiter point to that height at once.
- **Presets:** each item field with usual values has one-tap buttons under its box (heights, speeds, hold and wait times, photo interval, accept radius, photo count); the box still takes any value. The values are in [`utils/presets.ts`](../frontend/src/utils/presets.ts), the buttons in [`ui/Presets.tsx`](../frontend/src/components/ui/Presets.tsx). Drag markers to move them; click a marker to select it. Shown on the map:
  - home (H),
  - the path,
  - the live drone (yellow arrow),
  - the item the drone is flying to (highlighted).
- **Item list:** add any item type after the selected item, reorder with ↑ ↓, delete with ✕. The editor below the list shows the selected item's fields.
- **Checks before upload:**
  - **Errors block the upload:** missing fields, out-of-range values, limits from `/api/v1/limits`.
  - **Warnings don't:** for example "first item is not a takeoff", or "does not end with RTL or Land".
- **Toolbar:**
  - Read from drone
  - Write to drone
  - Start (switches to AUTO)
  - Delete on drone

  A badge shows **Synced** or **Not on drone**.

## Parameters

- **Load from drone** downloads all of them (about 1,000, roughly 20 s at the current serial speed). After that the server's cache is used.
- **Search** by name.
- **New value** column (operators): type a value, then Write (or press Enter). You confirm, and the drone's echoed value is shown.

## Talking to the server

| File | Role |
|---|---|
| [`services/http.ts`](../frontend/src/services/http.ts) | `fetch` wrapper. Sends the `X-Drone-Feed` header on writes (CSRF). Turns errors into readable text. Sends you to login on a 401. |
| [`services/api.ts`](../frontend/src/services/api.ts) | Every endpoint used by the UI ([04-api.md](04-api.md)) |
| [`services/DroneSocket.ts`](../frontend/src/services/DroneSocket.ts) | Per-drone WebSocket with automatic reconnect |
| [`utils/telemetry.ts`](../frontend/src/utils/telemetry.ts) | Maps the server's telemetry onto the shape the original dashboard widgets expect, so they did not need rewriting |
| [`services/GimbalClient.ts`](../frontend/src/services/GimbalClient.ts) | Hold-to-move over the WebSocket; centre and zoom over REST |

## Build

| Command | Result |
|---|---|
| `npm run build` | Type-check (strict) + bundle into `frontend/dist/`, which the server serves (`web_dir`) |
| `npm run dev` | Hot reload on :5173, proxying `/api` and WebSockets to the server on :8091 |
| `docker build .` | Builds the UI and the server together; see the root `Dockerfile` |
