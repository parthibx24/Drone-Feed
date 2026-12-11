package gateway

// Drones that connect in over the internet (the Skydroid G12's StarWatch
// Link app): the drone, not the gateway, opens the connection, as a
// WebSocket authenticated with the drone's own link token. One WebSocket
// carries MAVLink; others each carry one RTSP connection to the video
// server the app publishes to. Nothing but HTTPS is exposed.

import (
	"context"
	"crypto/subtle"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/bluenviron/gomavlib/v3"
	"github.com/coder/websocket"
)

// LinkEndpoint is the drones[].mavlink value of a drone that connects in.
const LinkEndpoint = "link"

// LinkConfig is a drone that connects in (drones[].link).
type LinkConfig struct {
	// Token authenticates the drone's app: "Authorization: Bearer <token>".
	// One per drone, never shared with users (use ${VAR}).
	Token string `yaml:"token"`
	// Video is the TCP address of the RTSP server the app publishes the
	// camera to through the link (mediamtx:8554). Empty = no video.
	Video string `yaml:"video"`
}

const minLinkToken = 24

// linkListener hands the drone's MAVLink WebSockets to its gomavlib node as
// connections of an EndpointCustomServer. Only the newest is kept: an app
// that reconnects after a network change replaces its stale connection at
// once instead of waiting for it to time out.
type linkListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once

	mu     sync.Mutex
	active net.Conn
}

func newLinkListener() *linkListener {
	return &linkListener{conns: make(chan net.Conn), done: make(chan struct{})}
}

func (l *linkListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *linkListener) Close() error {
	l.once.Do(func() { close(l.done) })
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.active != nil {
		l.active.Close()
	}
	return nil
}

func (l *linkListener) Addr() net.Addr { return linkAddr("link") }

// hand passes c to the node, closing the connection it replaces.
func (l *linkListener) hand(ctx context.Context, c net.Conn) error {
	l.mu.Lock()
	if l.active != nil {
		l.active.Close()
	}
	l.active = c
	l.mu.Unlock()
	select {
	case l.conns <- c:
		return nil
	case <-l.done:
		return net.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

// connected reports whether a link connection is open.
func (l *linkListener) connected() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.active != nil
}

func (l *linkListener) release(c net.Conn) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.active == c {
		l.active = nil
	}
}

type linkAddr string

func (a linkAddr) Network() string { return "websocket" }
func (a linkAddr) String() string  { return string(a) }

// remoteConn reports the app's address in the node's channel label.
type remoteConn struct {
	net.Conn
	remote string
	done   chan struct{}
	once   sync.Once
}

func (c *remoteConn) RemoteAddr() net.Addr { return linkAddr(c.remote) }

func (c *remoteConn) Close() error {
	c.once.Do(func() { close(c.done) })
	return c.Conn.Close()
}

func (l *linkListener) endpoint() gomavlib.EndpointConf {
	return gomavlib.EndpointCustomServer{Listen: func() (net.Listener, error) { return l, nil }, Label: "link"}
}

// linkAuthorized checks the drone's link token. User logins and API tokens
// are not accepted here, and the link token is accepted nowhere else.
func linkAuthorized(r *http.Request, lc *LinkConfig) bool {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && tok != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(lc.Token)) == 1
}

// linkDrone finds the drone of a link request and checks its token.
func (g *Gateway) linkDrone(w http.ResponseWriter, r *http.Request) (*Drone, bool) {
	d := g.drones[r.PathValue("id")]
	if d == nil || d.link == nil || !linkAuthorized(r, d.cfg.Link) {
		// The same answer for an unknown drone and a wrong token.
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return nil, false
	}
	return d, true
}

// acceptLink upgrades a link request to a binary WebSocket stream.
func acceptLink(w http.ResponseWriter, r *http.Request) (*remoteConn, error) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(1 << 20)
	nc := websocket.NetConn(context.Background(), ws, websocket.MessageBinary)
	return &remoteConn{Conn: nc, remote: clientIP(r), done: make(chan struct{})}, nil
}

// serveLinkMAVLink: GET /api/v1/link/{id}/mavlink.
func (g *Gateway) serveLinkMAVLink(w http.ResponseWriter, r *http.Request) {
	d, ok := g.linkDrone(w, r)
	if !ok {
		return
	}
	c, err := acceptLink(w, r)
	if err != nil {
		return // Accept has answered
	}
	start := time.Now()
	d.log.Info("link connected", "remote", c.remote)
	d.publish(Event{Type: "link_app", Data: map[string]bool{"connected": true}})
	if err := d.link.hand(r.Context(), c); err != nil {
		c.Close()
	}
	// The node owns the connection now; wait until it or the app closes it.
	select {
	case <-c.done:
	case <-r.Context().Done():
		c.Close()
	}
	d.link.release(c)
	d.log.Info("link closed", "remote", c.remote, "duration", time.Since(start).Round(time.Second).String())
	if !d.link.connected() {
		d.publish(Event{Type: "link_app", Data: map[string]bool{"connected": false}})
	}
}

// serveLinkVideo: GET /api/v1/link/{id}/video. The WebSocket becomes one TCP
// connection to the drone's video server, over which the app publishes RTSP.
func (g *Gateway) serveLinkVideo(w http.ResponseWriter, r *http.Request) {
	d, ok := g.linkDrone(w, r)
	if !ok {
		return
	}
	if d.cfg.Link.Video == "" {
		writeErr(w, http.StatusNotFound, "no video server configured for this drone")
		return
	}
	up, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(r.Context(), "tcp", d.cfg.Link.Video)
	if err != nil {
		d.log.Warn("link video: video server unreachable", "addr", d.cfg.Link.Video, "err", err)
		writeErr(w, http.StatusBadGateway, "video server unreachable")
		return
	}
	c, err := acceptLink(w, r)
	if err != nil {
		up.Close()
		return
	}
	d.log.Info("link video connected", "remote", c.remote)
	pipe(c, up)
	d.log.Info("link video closed", "remote", c.remote)
}

// pipe copies both ways until either side ends, then closes both.
func pipe(a, b net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	cp := func(dst, src net.Conn) {
		defer wg.Done()
		_, _ = io.Copy(dst, src) // either side ending is the normal end
		dst.Close()
		src.Close()
	}
	go cp(a, b)
	go cp(b, a)
	wg.Wait()
}
