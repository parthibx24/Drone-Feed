package g12link

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/pion/rtp"
)

const (
	retryMin = 2 * time.Second
	retryMax = 30 * time.Second
)

// relay pulls one camera stream and publishes it on the server through a
// link WebSocket, reconnecting either side as needed.
type relay struct {
	cfg    *Config
	stream Stream
	log    *slog.Logger
	dial   func(ctx context.Context) (net.Conn, error) // the server's RTSP ingest

	in meter

	mu    sync.Mutex
	state string
	codec string
	err   string
}

func newRelay(cfg *Config, s Stream, log *slog.Logger) *relay {
	return &relay{cfg: cfg, stream: s, log: log.With("stream", s.Name), state: "connecting",
		dial: func(ctx context.Context) (net.Conn, error) { return dialLink(ctx, cfg, "video") }}
}

func (r *relay) set(state, codec string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state, r.codec, r.err = state, codec, ""
	if err != nil {
		r.err = err.Error()
	}
}

func (r *relay) status(now time.Time) StreamStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return StreamStatus{Name: r.stream.Name, Path: r.stream.Path, State: r.state, Codec: r.codec,
		Error: r.err, Bps: r.in.sample(now)}
}

func (r *relay) run(ctx context.Context) {
	wait := retryMin
	for ctx.Err() == nil {
		started := time.Now()
		err := r.once(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > time.Minute {
			wait = retryMin // it ran a while: a fresh failure
		}
		r.log.Warn("video relay stopped", "err", err, "retry_in", wait)
		r.set("retrying", "", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, retryMax)
	}
}

// once relays until either side fails.
func (r *relay) once(ctx context.Context) error {
	r.set("connecting", "", nil)
	src, err := base.ParseURL(r.stream.Source)
	if err != nil {
		return fmt.Errorf("camera URL: %w", err)
	}
	reader := &gortsplib.Client{Scheme: src.Scheme, Host: src.Host}
	if err := reader.Start(); err != nil {
		return fmt.Errorf("camera: %w", err)
	}
	defer reader.Close()
	desc, _, err := reader.Describe(src)
	if err != nil {
		return fmt.Errorf("camera %s: %w", src.Host, err)
	}
	if err := reader.SetupAll(desc.BaseURL, desc.Medias); err != nil {
		return fmt.Errorf("camera setup: %w", err)
	}

	tcp := gortsplib.ProtocolTCP
	pub := &gortsplib.Client{
		Protocol: &tcp, // the link carries one TCP stream
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return r.dial(ctx)
		},
	}
	// The host is never dialled (DialContext above); the path names the stream.
	if err := pub.StartRecording("rtsp://link/"+r.stream.Path, desc); err != nil {
		if errors.Is(err, ErrUnauthorized) {
			return err
		}
		return fmt.Errorf("server: %w", err)
	}
	defer pub.Close()

	reader.OnPacketRTPAny(func(m *description.Media, _ format.Format, pkt *rtp.Packet) {
		r.in.add(len(pkt.Payload) + 12)
		_ = pub.WritePacketRTP(m, pkt) // a broken publisher ends below via Wait
	})
	if _, err := reader.Play(nil); err != nil {
		return fmt.Errorf("camera play: %w", err)
	}
	r.set("live", codecs(desc), nil)
	r.log.Info("video relay live", "codec", codecs(desc), "path", r.stream.Path)

	done := make(chan error, 2)
	go func() { done <- fmt.Errorf("camera: %w", reader.Wait()) }()
	go func() { done <- fmt.Errorf("server: %w", pub.Wait()) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func codecs(d *description.Session) string {
	var names []string
	for _, m := range d.Medias {
		for _, f := range m.Formats {
			names = append(names, f.Codec())
		}
	}
	return strings.Join(names, "+")
}
