package g12link

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/bluenviron/gomavlib/v3"

	"github.com/parthibx24/Drone-Feed/drone/bridge"
	"github.com/parthibx24/Drone-Feed/drone/skydroid"
)

// Run links the aircraft to the server until ctx ends. report receives a
// status every cfg.StatusEvery (it may be nil).
func Run(ctx context.Context, cfg Config, log *slog.Logger, report func(Status)) error {
	if err := cfg.normalize(); err != nil {
		return err
	}
	useDNS(cfg.DNS)

	r, err := newRouter(&cfg, log.With("part", "router"))
	if err != nil {
		return fmt.Errorf("router: %w", err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); r.run(ctx) }()

	var gimbalErr string
	var cam *cameraProbe
	if cfg.GimbalHost != "" {
		b, g, err := startBridge(&cfg, log.With("part", "gimbal"))
		if err != nil {
			// The link is worth more than the gimbal: carry on without it.
			log.Error("gimbal bridge not started", "err", err)
			gimbalErr = err.Error()
		} else {
			wg.Add(2)
			go func() { defer wg.Done(); _ = b.Run(ctx) }()
			cam = &cameraProbe{client: g, host: cfg.GimbalHost, log: log.With("part", "gimbal")}
			go func() { defer wg.Done(); cam.run(ctx) }()
		}
	}

	var relays []*relay
	if cfg.Server != "" {
		for _, s := range cfg.Streams {
			rl := newRelay(&cfg, s, log.With("part", "video"))
			relays = append(relays, rl)
			wg.Add(1)
			go func() { defer wg.Done(); rl.run(ctx) }()
		}
	}

	t := time.NewTicker(cfg.StatusEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			return nil
		case now := <-t.C:
			if report == nil {
				continue
			}
			s := Status{Time: now.UTC(), Video: []StreamStatus{}}
			r.fill(&s, now)
			if cfg.GimbalHost != "" {
				s.Gimbal = &PeerStatus{Error: gimbalErr}
				if cam != nil {
					s.Gimbal.Connected, s.Gimbal.Error = cam.state(now)
				}
			}
			for _, rl := range relays {
				s.Video = append(s.Video, rl.status(now))
			}
			report(s)
		}
	}
}

// startBridge runs star9's gimbal bridge in-process: the C12 appears on the
// MAVLink network as camera 100 and gimbal 154, as it does on star9.
func startBridge(cfg *Config, log *slog.Logger) (*bridge.Bridge, *skydroid.Client, error) {
	enc, err := skydroid.ParseSpeedEncoding(cfg.SpeedEncoding)
	if err != nil {
		return nil, nil, err
	}
	g, err := skydroid.Dial(cfg.GimbalHost, cfg.GimbalPort, cfg.GimbalLocalPort, enc)
	if err != nil {
		return nil, nil, err
	}
	var streams []bridge.Stream
	for _, s := range cfg.Streams {
		streams = append(streams, bridge.Stream{Name: s.Name, URI: s.Source, Thermal: s.Name == "thermal"})
	}
	b, err := bridge.New(bridge.Config{
		Endpoint:     gomavlib.EndpointUDPServer{Address: fmt.Sprintf("127.0.0.1:%d", cfg.BridgePort)},
		Gimbal:       g,
		MotionRateHz: 10,
		RateTimeout:  600 * time.Millisecond,
		MaxRate:      30,
		Streams:      streams,
		Log:          log,
	})
	if err != nil {
		g.Close()
		return nil, nil, err
	}
	return b, g, nil
}

// cameraProbe asks the C12 for its firmware version every few seconds:
// the gimbal counts as connected only while the camera answers. The bridge
// itself only sends, so it cannot tell a C12 that is off from one that is on.
type cameraProbe struct {
	client *skydroid.Client
	host   string
	log    *slog.Logger

	mu      sync.Mutex
	lastOK  time.Time
	version string
}

const (
	probeEvery   = 3 * time.Second
	probeTimeout = time.Second
	probeStale   = 10 * time.Second
)

func (p *cameraProbe) run(ctx context.Context) {
	t := time.NewTicker(probeEvery)
	defer t.Stop()
	for {
		reply, err := p.client.Query(p.client.VersionQuery(), probeTimeout)
		p.mu.Lock()
		if err == nil {
			if p.lastOK.IsZero() || time.Since(p.lastOK) > probeStale {
				p.log.Info("C12 answering", "reply", strings.TrimSpace(reply))
			}
			p.lastOK, p.version = time.Now(), strings.TrimSpace(reply)
		}
		p.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (p *cameraProbe) state(now time.Time) (bool, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.lastOK.IsZero() && now.Sub(p.lastOK) < probeStale {
		return true, ""
	}
	return false, "no reply from the C12 at " + p.host
}
