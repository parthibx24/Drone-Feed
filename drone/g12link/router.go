package g12link

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/bluenviron/gomavlib/v3"
	"github.com/bluenviron/gomavlib/v3/pkg/message"

	"github.com/parthibx24/Drone-Feed/internal/mav"
)

const (
	roleRadio  = "radio"
	roleServer = "server"
	roleGCS    = "gcs"
	roleBridge = "bridge"

	aircraftTimeout = 3 * time.Second
	autopilotNone   = 8 // MAV_AUTOPILOT_INVALID: GCS, camera, gimbal
	armedFlag       = 128
)

// router copies every MAVLink frame from each peer to all others, as
// mavlink-router does on star9's Pi. It decodes nothing but heartbeats.
type router struct {
	cfg  *Config
	log  *slog.Logger
	node *gomavlib.Node

	radioRx, radioTx, serverRx, serverTx meter

	mu       sync.Mutex
	open     map[string]int // role → open channels
	errs     map[string]string
	since    time.Time // server channel opened
	lastHB   time.Time
	sysID    uint8
	armed    bool
	channels map[*gomavlib.Channel]string
}

func newRouter(cfg *Config, log *slog.Logger) (*router, error) {
	r := &router{cfg: cfg, log: log, open: map[string]int{}, errs: map[string]string{}, channels: map[*gomavlib.Channel]string{}}
	eps := []gomavlib.EndpointConf{
		gomavlib.EndpointCustomClient{Label: roleRadio, IsDatagram: true, Connect: func(context.Context) (net.Conn, error) {
			c, err := dialRadio(cfg.RadioListen, cfg.RadioSend)
			r.setErr(roleRadio, err)
			if err != nil {
				return nil, err
			}
			return &countingConn{Conn: c, rx: &r.radioRx, tx: &r.radioTx}, nil
		}},
	}
	if cfg.Server != "" {
		eps = append(eps, gomavlib.EndpointCustomClient{Label: roleServer, Connect: func(ctx context.Context) (net.Conn, error) {
			c, err := dialLink(ctx, cfg, "mavlink")
			r.setErr(roleServer, err)
			if err != nil {
				if errors.Is(err, ErrUnauthorized) {
					r.log.Error("server link refused", "err", err)
				} else {
					r.log.Warn("server link failed", "err", err)
				}
				return nil, err
			}
			return &countingConn{Conn: c, rx: &r.serverRx, tx: &r.serverTx}, nil
		}})
	}
	if cfg.GimbalHost != "" {
		// The router pushes to the bridge, as mavlink-router does on star9:
		// the bridge stays silent until it has seen the autopilot.
		addr := fmt.Sprintf("127.0.0.1:%d", cfg.BridgePort)
		eps = append(eps, gomavlib.EndpointCustomClient{Label: roleBridge, IsDatagram: true,
			Connect: func(ctx context.Context) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "udp4", addr)
			}})
	}
	if cfg.GCS != "" {
		ep, err := mav.ParseEndpoint(cfg.GCS)
		if err != nil {
			return nil, fmt.Errorf("gcs: %w", err)
		}
		eps = append(eps, ep)
	}
	r.node = &gomavlib.Node{
		Endpoints:        eps,
		Dialect:          nil, // route frames untouched
		OutVersion:       gomavlib.V2,
		OutSystemID:      254,
		HeartbeatDisable: true, // a router is not a participant
	}
	if err := r.node.Initialize(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *router) setErr(role string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil {
		delete(r.errs, role)
	} else {
		r.errs[role] = err.Error()
	}
}

func (r *router) roleOf(ch *gomavlib.Channel) string {
	switch l := ch.String(); l {
	case roleRadio, roleServer, roleBridge:
		return l
	}
	return roleGCS
}

func (r *router) run(ctx context.Context) {
	events := r.node.Events()
	go func() {
		<-ctx.Done()
		r.node.Close()
	}()
	for evt := range events {
		switch e := evt.(type) {
		case *gomavlib.EventFrame:
			r.mu.Lock()
			role := r.channels[e.Channel]
			r.mu.Unlock()
			if role == roleRadio {
				r.heartbeat(e)
			}
			if err := r.node.WriteFrameExcept(e.Channel, e.Frame); err != nil {
				r.log.Debug("route", "err", err)
			}
		case *gomavlib.EventChannelOpen:
			role := r.roleOf(e.Channel)
			r.mu.Lock()
			r.channels[e.Channel] = role
			r.open[role]++
			if role == roleServer {
				r.since = time.Now()
			}
			r.mu.Unlock()
			r.log.Info("channel open", "peer", role, "channel", e.Channel.String())
		case *gomavlib.EventChannelClose:
			r.mu.Lock()
			role := r.channels[e.Channel]
			delete(r.channels, e.Channel)
			r.open[role]--
			if e.Error != nil && role == roleServer {
				r.errs[role] = "disconnected: " + e.Error.Error()
			}
			r.mu.Unlock()
			r.log.Warn("channel closed", "peer", role, "err", e.Error)
		}
	}
}

// heartbeat follows the autopilot's heartbeats from the radio.
func (r *router) heartbeat(e *gomavlib.EventFrame) {
	raw, ok := e.Frame.GetMessage().(*message.MessageRaw)
	if !ok || raw.ID != 0 {
		return
	}
	// HEARTBEAT: custom_mode u32, type, autopilot, base_mode, system_status,
	// mavlink_version. MAVLink 2 drops trailing zero bytes.
	p := raw.Payload
	byteAt := func(i int) byte {
		if i < len(p) {
			return p[i]
		}
		return 0
	}
	if byteAt(5) == autopilotNone {
		return
	}
	r.mu.Lock()
	r.lastHB = time.Now()
	r.sysID = e.Frame.GetSystemID()
	r.armed = byteAt(6)&armedFlag != 0
	r.mu.Unlock()
}

// fill adds the router's part to a status report.
func (r *router) fill(s *Status, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s.Radio.Aircraft = !r.lastHB.IsZero() && now.Sub(r.lastHB) < aircraftTimeout
	if s.Radio.Aircraft {
		s.Radio.SystemID, s.Radio.Armed = r.sysID, r.armed
	}
	s.Radio.Error = r.errs[roleRadio]
	if r.open[roleRadio] > 0 && !s.Radio.Aircraft && s.Radio.Error == "" {
		s.Radio.Error = "no heartbeat from the aircraft: is it powered and paired?"
	}
	s.Radio.RxBps, s.Radio.TxBps = r.radioRx.sample(now), r.radioTx.sample(now)
	if r.cfg.Server != "" {
		s.Server.Connected = r.open[roleServer] > 0
		if s.Server.Connected {
			s.Server.Since = r.since.UTC().Format(time.RFC3339)
		} else {
			s.Server.Error = r.errs[roleServer]
		}
		s.Server.RxBps, s.Server.TxBps = r.serverRx.sample(now), r.serverTx.sample(now)
	}
	if r.cfg.GCS != "" {
		s.GCS = &PeerStatus{Connected: r.open[roleGCS] > 0}
	}
}

// countingConn counts bytes for the status.
type countingConn struct {
	net.Conn
	rx, tx *meter
}

func (c *countingConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.rx.add(n)
	return n, err
}

func (c *countingConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.tx.add(n)
	return n, err
}

func (r *router) peerOpen(role string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.open[role] > 0
}
