// Package g12link runs on a Skydroid G12 ground station (Android). It joins
// the aircraft to a StarWatch server over the G12's own internet (SIM or
// Wi-Fi), so the drone needs no companion computer:
//
//	ArduPilot ─GR01 radio─► G12 (UDP 14551/14552) ─► router ─WSS─► drone-gateway
//	                                                 ├─► gimbal bridge ─UDP─► C12
//	                                                 └─► QGroundControl on the G12 (optional)
//	C12 RTSP (192.168.144.108) ─► relay ─WSS (RTSP over TCP)─► gateway ─► mediamtx
//
// The StarWatch Link Android app starts it and shows its status.
package g12link

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Config is everything the link needs. Zero values take the defaults below.
type Config struct {
	// Server is the dashboard's base URL, e.g. https://g12.example.com.
	Server string
	// DroneID is the drone's id in the server's gateway.yaml.
	DroneID string
	// Token is the drone's link token (gateway.yaml drones[].link.token).
	Token string

	// Radio: Skydroid's system service relays the GR01 data port to local
	// UDP: it sends to RadioListen and receives on RadioSend.
	RadioListen string // default 127.0.0.1:14551
	RadioSend   string // default 127.0.0.1:14552

	// GCS, when set, also routes MAVLink to a ground station on the G12,
	// e.g. "udp:127.0.0.1:14550" for QGroundControl's default UDP link.
	GCS string

	// BridgePort is the loopback UDP port between the router and the
	// built-in gimbal bridge. Default 14556.
	BridgePort int
	// Gimbal: the C12 on the radio's 192.168.144.x network. Empty host = no
	// gimbal bridge (a drone without a C12).
	GimbalHost      string // default 192.168.144.108
	GimbalPort      int    // default 5000
	GimbalLocalPort int    // default 5000 (Skydroid's own apps use it too: close them)
	SpeedEncoding   string // legacy (default, as star9) or apk

	// Streams are the camera's RTSP streams to republish on the server.
	Streams []Stream

	// DNS servers (host:port) for Go's resolver. Android has no
	// /etc/resolv.conf, so the app passes the active network's servers.
	DNS []string

	// StatusEvery is how often a status report is produced. Default 1 s.
	StatusEvery time.Duration
}

// Stream is one camera stream: pulled from Source, published as Path.
type Stream struct {
	Name   string // visible, thermal: for the status only
	Source string // rtsp://192.168.144.108:554/stream=1
	Path   string // the server's stream name, e.g. g12_camera
}

// C12Streams are the C12's two streams under the dashboard's naming
// (<prefix>_camera, <prefix>_thermal), as on star9.
func C12Streams(prefix string, thermal bool) []Stream {
	s := []Stream{{Name: "visible", Source: "rtsp://192.168.144.108:554/stream=1", Path: prefix + "_camera"}}
	if thermal {
		s = append(s, Stream{Name: "thermal", Source: "rtsp://192.168.144.108:555/stream=2", Path: prefix + "_thermal"})
	}
	return s
}

func (c *Config) normalize() error {
	if c.RadioListen == "" {
		c.RadioListen = "127.0.0.1:14551"
	}
	if c.RadioSend == "" {
		c.RadioSend = "127.0.0.1:14552"
	}
	if c.BridgePort == 0 {
		c.BridgePort = 14556
	}
	if c.GimbalPort == 0 {
		c.GimbalPort = 5000
	}
	if c.SpeedEncoding == "" {
		c.SpeedEncoding = "legacy"
	}
	if c.StatusEvery == 0 {
		c.StatusEvery = time.Second
	}
	if c.Server == "" {
		return nil // radio and gimbal only (bench test)
	}
	u, err := url.Parse(strings.TrimRight(c.Server, "/"))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("server must be an http(s) URL, got %q", c.Server)
	}
	if c.DroneID == "" {
		return errors.New("drone id is required with a server")
	}
	if c.Token == "" {
		return errors.New("link token is required with a server")
	}
	for _, s := range c.Streams {
		if s.Source == "" || s.Path == "" {
			return fmt.Errorf("stream %q needs a source and a path", s.Name)
		}
	}
	return nil
}

// linkURL is the server's link endpoint of the given kind (mavlink, video).
func (c *Config) linkURL(kind string) string {
	u, _ := url.Parse(strings.TrimRight(c.Server, "/"))
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	u.Path += "/api/v1/link/" + url.PathEscape(c.DroneID) + "/" + kind
	return u.String()
}
