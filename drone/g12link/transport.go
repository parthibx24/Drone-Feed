package g12link

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// ErrUnauthorized: the server refused the link token (or knows no such drone).
var ErrUnauthorized = errors.New("server refused the link token or drone id")

// dialLink opens a link WebSocket (kind mavlink or video) as a byte stream.
func dialLink(ctx context.Context, cfg *Config, kind string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, cfg.linkURL(kind), &websocket.DialOptions{
		HTTPHeader:      http.Header{"Authorization": {"Bearer " + cfg.Token}},
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		if resp != nil {
			switch resp.StatusCode {
			case http.StatusUnauthorized:
				return nil, ErrUnauthorized
			case http.StatusNotFound:
				return nil, fmt.Errorf("server has no link endpoint (%s): wrong URL or an older server", kind)
			}
		}
		return nil, err
	}
	ws.SetReadLimit(1 << 20)
	return websocket.NetConn(context.Background(), ws, websocket.MessageBinary), nil
}

// radioConn is the G12's local UDP link to the radio: datagrams arrive on
// a fixed port from Skydroid's service (whatever its source port) and go
// out to another fixed port. A connected UDP socket would drop them.
type radioConn struct {
	*net.UDPConn
	to *net.UDPAddr
}

func dialRadio(listen, send string) (net.Conn, error) {
	la, err := net.ResolveUDPAddr("udp4", listen)
	if err != nil {
		return nil, fmt.Errorf("radio listen %q: %w", listen, err)
	}
	ra, err := net.ResolveUDPAddr("udp4", send)
	if err != nil {
		return nil, fmt.Errorf("radio send %q: %w", send, err)
	}
	c, err := net.ListenUDP("udp4", la)
	if err != nil {
		return nil, fmt.Errorf("bind radio port %s: %w (is QGroundControl or a Skydroid app using the data link?)", listen, err)
	}
	return &radioConn{UDPConn: c, to: ra}, nil
}

func (c *radioConn) Read(b []byte) (int, error) {
	n, _, err := c.ReadFromUDP(b)
	return n, err
}

func (c *radioConn) Write(b []byte) (int, error) { return c.WriteToUDP(b, c.to) }

func (c *radioConn) RemoteAddr() net.Addr { return c.to }

// useDNS points Go's resolver at the given servers (Android has no
// /etc/resolv.conf, so Go's pure resolver would otherwise ask localhost).
func useDNS(servers []string) {
	var list []string
	for _, s := range servers {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, _, err := net.SplitHostPort(s); err != nil {
			s = net.JoinHostPort(strings.Trim(s, "[]"), "53")
		}
		list = append(list, s)
	}
	if len(list) == 0 {
		return
	}
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			var err error
			for _, s := range list {
				var c net.Conn
				if c, err = d.DialContext(ctx, network, s); err == nil {
					return c, nil
				}
			}
			return nil, err
		},
	}
}
