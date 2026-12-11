// g12-link runs on a Skydroid G12 ground station and joins the aircraft it
// flies to a StarWatch server: MAVLink, the C12 gimbal and its video, over
// the G12's own internet. The StarWatch Link app starts it; it can also be
// run by hand over adb for a bench test.
//
// Status goes to stdout as one JSON object per line; logs go to stderr.
// Every flag can also be set with an environment variable: -server is
// SERVER, -drone-id is DRONE_ID, and so on. Prefer LINK_TOKEN to -token so
// the token does not show in the process list.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"github.com/parthibx24/Drone-Feed/drone/g12link"
)

var version = "dev"

func main() {
	fs := flag.NewFlagSet("g12-link", flag.ExitOnError)
	var (
		server      = fs.String("server", "", "dashboard base URL, e.g. https://g12.example.com (empty = no server: radio and gimbal only)")
		droneID     = fs.String("drone-id", "", "the drone's id in the server's gateway.yaml")
		token       = fs.String("token", "", "the drone's link token (better: LINK_TOKEN)")
		radioListen = fs.String("radio-listen", "127.0.0.1:14551", "UDP address Skydroid's service sends the radio's MAVLink to")
		radioSend   = fs.String("radio-send", "127.0.0.1:14552", "UDP address that takes MAVLink to the radio")
		gcs         = fs.String("gcs", "", "also route to a ground station on the G12, e.g. udp:127.0.0.1:14550 for QGroundControl")
		gimbalHost  = fs.String("gimbal-host", "192.168.144.108", "C12 address on the radio network (empty = no gimbal bridge)")
		gimbalPort  = fs.Int("gimbal-port", 5000, "C12 control UDP port")
		localPort   = fs.Int("gimbal-local-port", 5000, "local UDP port for C12 control")
		speedEnc    = fs.String("speed-encoding", "legacy", "C12 speed encoding: legacy or apk")
		bridgePort  = fs.Int("bridge-port", 14556, "loopback UDP port between the router and the gimbal bridge")
		prefix      = fs.String("stream-prefix", "", "server stream names <prefix>_camera and <prefix>_thermal (default: the drone id)")
		visible     = fs.String("video-visible", "rtsp://192.168.144.108:554/stream=1", "visible stream to republish (empty = none)")
		thermal     = fs.String("video-thermal", "rtsp://192.168.144.108:555/stream=2", "thermal stream to republish (empty = none)")
		dns         = fs.String("dns", "", "comma-separated DNS servers (Android has no resolv.conf; the app passes the network's)")
		logLevel    = fs.String("log-level", "info", "debug, info, warn, error")
		showVersion = fs.Bool("version", false, "print version and exit")
	)
	envDefaults(fs)
	if v, ok := os.LookupEnv("LINK_TOKEN"); ok && *token == "" {
		*token = v
	}
	_ = fs.Parse(os.Args[1:])
	if *showVersion {
		fmt.Println(version)
		return
	}

	var lvl slog.Level
	_ = lvl.UnmarshalText([]byte(*logLevel))
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))

	p := *prefix
	if p == "" {
		p = *droneID
	}
	var streams []g12link.Stream
	if *visible != "" {
		streams = append(streams, g12link.Stream{Name: "visible", Source: *visible, Path: p + "_camera"})
	}
	if *thermal != "" {
		streams = append(streams, g12link.Stream{Name: "thermal", Source: *thermal, Path: p + "_thermal"})
	}
	cfg := g12link.Config{
		Server: *server, DroneID: *droneID, Token: *token,
		RadioListen: *radioListen, RadioSend: *radioSend, GCS: *gcs,
		BridgePort: *bridgePort, GimbalHost: *gimbalHost, GimbalPort: *gimbalPort,
		GimbalLocalPort: *localPort, SpeedEncoding: *speedEnc,
		Streams: streams,
	}
	for _, s := range strings.Split(*dns, ",") {
		if s = strings.TrimSpace(s); s != "" {
			cfg.DNS = append(cfg.DNS, s)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Info("g12-link started", "version", version, "server", *server, "drone", *droneID,
		"radio", *radioListen+"→"+*radioSend, "gimbal", *gimbalHost, "streams", len(streams), "gcs", *gcs)

	var mu sync.Mutex
	enc := json.NewEncoder(os.Stdout)
	err := g12link.Run(ctx, cfg, log, func(s g12link.Status) {
		mu.Lock()
		defer mu.Unlock()
		_ = enc.Encode(s)
	})
	if err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

// envDefaults lets FOO_BAR override -foo-bar.
func envDefaults(fs *flag.FlagSet) {
	fs.VisitAll(func(f *flag.Flag) {
		key := strings.ToUpper(strings.ReplaceAll(f.Name, "-", "_"))
		if v, ok := os.LookupEnv(key); ok {
			_ = f.Value.Set(v)
		}
	})
}
