import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import folderIcon from "../../assets/icons/folder.svg";
import fullscreenIcon from "../../assets/icons/fullscreen.svg";
import type { GimbalControls } from "../../hooks/useGimbal";
import type { RecordingControls } from "../../hooks/useRecording";
import type { LiveDetections } from "../../context/DroneContext";
import type { AIFollowState, Detection } from "../../types/ai";
import type { CameraFeed, Telemetry } from "../../types/drone";
import type { CameraSource } from "../../types/gateway";
import { labelName, streamLabel } from "../../utils/ai";
import { DetectionOverlay } from "../ai/DetectionOverlay";
import { ControlGroup } from "../ui/ControlGroup";
import { IconButton } from "../ui/IconButton";
import { Panel } from "../ui/Panel";
import { SegmentedControl } from "../ui/SegmentedControl";
import { FlightStatusChips } from "./FlightStatusChips";
import { RecordButton } from "./RecordButton";
import { SpeedControl } from "./SpeedControl";
import { VideoFeed } from "./VideoFeed";
import { ZoomControl } from "./ZoomControl";
import styles from "./VideoStage.module.css";

interface VideoStageProps {
  go2rtcUrl: string;
  feeds: CameraFeed[];
  telemetry: Telemetry;
  gimbal: GimbalControls;
  recording: RecordingControls;
  /** False for viewers: gimbal, zoom and recording controls are disabled. */
  canOperate?: boolean;
  onFeedPlayingChange: (stream: string, playing: boolean) => void;
  onOpenLibrary: () => void;
  /** Switches the lens, on cameras that report one (telemetry.camera_source). */
  onCameraSource?: (source: CameraSource) => void;
  /**
   * True when the aircraft colours its thermal picture itself (it has a
   * palette setting): the dashboard's own thermal palette is not applied.
   */
  nativeThermal?: boolean;
  /** Drawn over the main feed, given the picture's own size once known. */
  renderOverlay?: (videoSize: { width: number; height: number } | null) => ReactNode;
  /** Detector boxes and gimbal follow (optional). */
  ai?: VideoAI;
  /** Reports which camera is shown large. */
  onMainStreamChange?: (stream: string | undefined) => void;
  /** The drone has a gimbal (speed control) and a zoom; false hides those controls. */
  gimbalControls?: boolean;
  zoomControls?: boolean;
}

export interface VideoAI {
  detections: Record<string, LiveDetections>;
  follow: AIFollowState;
  /** Set for operators when follow is available: clicking a box starts it. */
  onFollow?: (stream: string, detection: Detection) => void;
  onStopFollow?: () => void;
}

const SOURCES: { value: CameraSource; label: string }[] = [
  { value: "wide", label: "Wide" },
  { value: "zoom", label: "Zoom" },
  { value: "thermal", label: "Thermal" },
];

export function VideoStage({
  go2rtcUrl,
  feeds,
  telemetry,
  gimbal,
  recording,
  canOperate = true,
  onFeedPlayingChange,
  onOpenLibrary,
  onCameraSource,
  nativeThermal = false,
  renderOverlay,
  ai,
  onMainStreamChange,
  gimbalControls = true,
  zoomControls = true,
}: VideoStageProps) {
  // A camera that switches lenses sends one stream showing the chosen lens
  // (Mavic 3T): the selector picks the lens, not the stream, and the feed
  // gets the dashboard's thermal palette while the thermal lens is on,
  // unless the aircraft colours the picture itself (nativeThermal).
  const source = telemetry.camera_source ?? null;
  const shownFeeds = source ? feeds.map((feed) => ({ ...feed, thermal: source === "thermal" && !nativeThermal })) : feeds;
  const [selected, setSelected] = useState<string | null>(null);
  const mainFeedRef = useRef<HTMLDivElement>(null);
  const mainStream = feeds.some((feed) => feed.stream === selected) ? selected! : feeds[0]?.stream;
  const [videoSizes, setVideoSizes] = useState<Record<string, { width: number; height: number }>>({});
  const handleVideoSize = useCallback((stream: string, width: number, height: number) => {
    setVideoSizes((sizes) =>
      sizes[stream]?.width === width && sizes[stream]?.height === height ? sizes : { ...sizes, [stream]: { width, height } },
    );
  }, []);
  const overlay = renderOverlay?.(mainStream ? (videoSizes[mainStream] ?? null) : null);

  useEffect(() => {
    onMainStreamChange?.(mainStream);
  }, [mainStream, onMainStreamChange]);

  const follow = ai?.follow;
  const enterFullscreen = () => {
    mainFeedRef.current?.requestFullscreen().catch((error) => console.warn("Fullscreen failed:", error));
  };

  return (
    <Panel className={styles.stage}>
      {shownFeeds.map((feed) => (
        <VideoFeed
          key={feed.stream}
          feed={feed}
          go2rtcUrl={go2rtcUrl}
          isMain={feed.stream === mainStream}
          rootRef={feed.stream === mainStream ? mainFeedRef : undefined}
          onPlayingChange={onFeedPlayingChange}
          onSelect={setSelected}
          onVideoSize={handleVideoSize}
          overlay={
            <>
              {ai && (
                <DetectionOverlay
                  live={ai.detections[feed.stream]}
                  compact={feed.stream !== mainStream}
                  followTrackId={follow?.active && follow.stream === feed.stream ? follow.track_id : null}
                  onSelect={
                    ai.onFollow && feed.stream === mainStream
                      ? (detection) => ai.onFollow?.(feed.stream, detection)
                      : undefined
                  }
                />
              )}
              {feed.stream === mainStream && overlay}
            </>
          }
        />
      ))}

      {follow?.active && (
        <div className={styles.followChip} role="status">
          <span className={styles.followDot} aria-hidden />
          Following {followedLabel(ai, follow)} #{follow.track_id} · {streamLabel(follow.stream)}
          {ai?.onStopFollow && (
            <button type="button" className={styles.followStop} onClick={ai.onStopFollow}>
              Stop
            </button>
          )}
        </div>
      )}

      <div className={styles.topControls}>
        {source && onCameraSource ? (
          <SegmentedControl
            ariaLabel="Camera lens"
            options={SOURCES}
            value={source}
            onChange={(value) => value !== source && onCameraSource(value as CameraSource)}
            disabled={!canOperate}
          />
        ) : feeds.length > 1 ? (
          <SegmentedControl
            ariaLabel="Camera"
            options={feeds.map((feed) => ({ value: feed.stream, label: feed.label }))}
            value={mainStream ?? ""}
            onChange={setSelected}
          />
        ) : (
          // One feed: nothing to choose. The space keeps the status chips centred.
          <span className={styles.switchSpace} />
        )}
        <FlightStatusChips telemetry={telemetry} />
        <div className={styles.recordControls}>
          <ControlGroup className={styles.iconTray}>
            <IconButton icon={folderIcon} label="View recordings library" onClick={onOpenLibrary} />
          </ControlGroup>
          <RecordButton recording={recording} disabled={!canOperate} />
        </div>
      </div>

      <div className={styles.bottomControls}>
        <ControlGroup className={styles.iconTray}>
          <IconButton icon={fullscreenIcon} label="Full screen" onClick={enterFullscreen} />
        </ControlGroup>
        {gimbalControls && <SpeedControl speed={gimbal.speed} setSpeed={gimbal.setSpeed} />}
        {zoomControls && (
          <ZoomControl zoom={gimbal.zoom} zoomStep={gimbal.zoomStep} zoomReset={gimbal.zoomReset} disabled={!canOperate} />
        )}
      </div>
    </Panel>
  );
}

function followedLabel(ai: VideoAI | undefined, follow: AIFollowState): string {
  const detection = ai?.detections[follow.stream]?.frame.detections.find((d) => d.track_id === follow.track_id);
  return detection ? labelName(detection.label) : "object";
}
