package g12link_test

// End-to-end test of a G12 drone without hardware:
//
//   sim vehicle ─UDP (radio ports)─► g12-link ─WS─► drone-gateway ◄─HTTP─ test
//                                     ├─UDP─► gimbal bridge ─UDP─► fake C12
//   fake camera (RTSP) ─► relay ─WS─► gateway ─TCP─► ingest (RTSP)

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bluenviron/gomavlib/v3"
	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/pion/rtp"

	"github.com/parthibx24/Drone-Feed/drone/g12link"
	"github.com/parthibx24/Drone-Feed/internal/sim"
	"github.com/parthibx24/Drone-Feed/server/gateway"
)

const (
	linkToken = "g12-link-token-0123456789abcdef"
	opToken   = "op-secret"
)

func logger() *slog.Logger {
	out := io.Discard
	if os.Getenv("G12_TEST_LOG") != "" {
		out = os.Stderr
	}
	return slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func freeUDP(t *testing.T) string {
	t.Helper()
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.LocalAddr().String()
}

func freeTCP(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// ---------------------------------------------------------------- RTSP

// rtspServer is a tiny mediamtx: publishers ANNOUNCE a path, readers
// DESCRIBE it. It counts the RTP packets each path receives.
type rtspServer struct {
	srv     *gortsplib.Server
	mu      sync.Mutex
	streams map[string]*gortsplib.ServerStream
	packets map[string]*atomic.Int64
}

func newRTSPServer(t *testing.T) *rtspServer {
	t.Helper()
	s := &rtspServer{streams: map[string]*gortsplib.ServerStream{}, packets: map[string]*atomic.Int64{}}
	s.srv = &gortsplib.Server{Handler: s, RTSPAddress: freeTCP(t)}
	if err := s.srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.srv.Close)
	return s
}

func (s *rtspServer) addr() string { return s.srv.RTSPAddress }

// count is the packets received on path (named without its leading slash).
func (s *rtspServer) count(path string) int64 {
	path = "/" + path
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.packets[path]; c != nil {
		return c.Load()
	}
	return 0
}

func (s *rtspServer) OnDescribe(ctx *gortsplib.ServerHandlerOnDescribeCtx) (*base.Response, *gortsplib.ServerStream, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st := s.streams[ctx.Path]; st != nil {
		return &base.Response{StatusCode: base.StatusOK}, st, nil
	}
	return &base.Response{StatusCode: base.StatusNotFound}, nil, nil
}

func (s *rtspServer) OnAnnounce(ctx *gortsplib.ServerHandlerOnAnnounceCtx) (*base.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := &gortsplib.ServerStream{Server: s.srv, Desc: ctx.Description}
	if err := st.Initialize(); err != nil {
		return &base.Response{StatusCode: base.StatusBadRequest}, err
	}
	if old := s.streams[ctx.Path]; old != nil {
		old.Close()
	}
	s.streams[ctx.Path] = st
	if s.packets[ctx.Path] == nil {
		s.packets[ctx.Path] = &atomic.Int64{}
	}
	return &base.Response{StatusCode: base.StatusOK}, nil
}

func (s *rtspServer) OnSetup(ctx *gortsplib.ServerHandlerOnSetupCtx) (*base.Response, *gortsplib.ServerStream, error) {
	if ctx.Session.State() == gortsplib.ServerSessionStatePreRecord {
		return &base.Response{StatusCode: base.StatusOK}, nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if st := s.streams[ctx.Path]; st != nil {
		return &base.Response{StatusCode: base.StatusOK}, st, nil
	}
	return &base.Response{StatusCode: base.StatusNotFound}, nil, nil
}

func (s *rtspServer) OnPlay(*gortsplib.ServerHandlerOnPlayCtx) (*base.Response, error) {
	return &base.Response{StatusCode: base.StatusOK}, nil
}

func (s *rtspServer) OnRecord(ctx *gortsplib.ServerHandlerOnRecordCtx) (*base.Response, error) {
	s.mu.Lock()
	st, n := s.streams[ctx.Path], s.packets[ctx.Path]
	s.mu.Unlock()
	ctx.Session.OnPacketRTPAny(func(m *description.Media, _ format.Format, pkt *rtp.Packet) {
		n.Add(1)
		_ = st.WritePacketRTP(m, pkt)
	})
	return &base.Response{StatusCode: base.StatusOK}, nil
}

// fakeCamera publishes an H.264 stream on srv at path, like the C12.
func fakeCamera(t *testing.T, ctx context.Context, srv *rtspServer, path string) {
	t.Helper()
	media := &description.Media{Type: description.MediaTypeVideo, Formats: []format.Format{&format.H264{
		PayloadTyp: 96, PacketizationMode: 1,
		SPS: []byte{0x67, 0x42, 0xc0, 0x28, 0xd9, 0x00, 0x78, 0x02, 0x27, 0xe5, 0x84, 0x00, 0x00, 0x03, 0x00, 0x04, 0x00, 0x00, 0x03, 0x00, 0xf0, 0x3c, 0x60, 0xc9, 0x20},
		PPS: []byte{0x68, 0xcb, 0x8c, 0xb2},
	}}}
	pub := &gortsplib.Client{}
	if err := pub.StartRecording("rtsp://"+srv.addr()+"/"+path, &description.Session{Medias: []*description.Media{media}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pub.Close)
	go func() {
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for seq := uint16(0); ; seq++ {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			_ = pub.WritePacketRTP(media, &rtp.Packet{
				Header:  rtp.Header{Version: 2, PayloadType: 96, SequenceNumber: seq, Timestamp: uint32(seq) * 1800, SSRC: 1, Marker: true},
				Payload: []byte{0x65, 0x88, 0x84, 0x00, 0x33, 0xff},
			})
		}
	}()
}

// ---------------------------------------------------------------- C12

type fakeC12 struct {
	conn *net.UDPConn
	mu   sync.Mutex
	pkts []string
}

func newFakeC12(t *testing.T) *fakeC12 {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	f := &fakeC12{conn: conn}
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if strings.HasPrefix(string(buf[:n]), "#TPUD2rVER") { // version query: answer as the C12 does
				_, _ = conn.WriteToUDP([]byte("#TPUD2rVER00V1.0.0"), from)
				continue
			}
			f.mu.Lock()
			f.pkts = append(f.pkts, string(buf[:n]))
			f.mu.Unlock()
		}
	}()
	return f
}

func (f *fakeC12) got(want string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.pkts {
		if p == want {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- stack

type stack struct {
	t      *testing.T
	api    *httptest.Server
	ingest *rtspServer
	c12    *fakeC12

	mu   sync.Mutex
	last g12link.Status
}

func (s *stack) status() g12link.Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}

func eventually(t *testing.T, what string, within time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (s *stack) do(method, path string, body any) (int, map[string]any) {
	s.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, s.api.URL+path, rdr)
	req.Header.Set("Authorization", "Bearer "+opToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func startStack(t *testing.T, token string) *stack {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	log := logger()

	// The radio as Skydroid's service presents it: the app listens on one
	// port and sends to another.
	radioListen, radioSend := freeUDP(t), freeUDP(t)
	v, err := sim.New([]gomavlib.EndpointConf{gomavlib.EndpointUDPServer{Address: radioSend}}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(v.Close)
	go v.Run(ctx)

	ingest := newRTSPServer(t)
	camera := newRTSPServer(t)
	fakeCamera(t, ctx, camera, "stream=1")

	cfg := &gateway.Config{
		Listen:        "127.0.0.1:0",
		RecordingsDir: t.TempDir(),
		Tokens:        []gateway.Token{{Name: "ops", Token: opToken, Role: "operator"}},
		Drones: []gateway.DroneConfig{{ID: "g12", Link: &gateway.LinkConfig{
			Token: linkToken, Video: ingest.addr(),
		}}},
	}
	if err := cfg.Normalize(); err != nil {
		t.Fatal(err)
	}
	gw, err := gateway.New(cfg, log, "test")
	if err != nil {
		t.Fatal(err)
	}
	gw.StartLinks(ctx)
	api := httptest.NewServer(gw.Handler())
	t.Cleanup(api.Close)

	c12 := newFakeC12(t)
	s := &stack{t: t, api: api, ingest: ingest, c12: c12}
	_, c12Port, _ := net.SplitHostPort(c12.conn.LocalAddr().String())
	var port int
	fmt.Sscan(c12Port, &port)
	_, bridgePort, _ := net.SplitHostPort(freeUDP(t))
	var bp int
	fmt.Sscan(bridgePort, &bp)

	linkCfg := g12link.Config{
		Server: api.URL, DroneID: "g12", Token: token,
		RadioListen: radioListen, RadioSend: radioSend,
		BridgePort: bp, GimbalHost: "127.0.0.1", GimbalPort: port, GimbalLocalPort: 0,
		Streams:     []g12link.Stream{{Name: "visible", Source: "rtsp://" + camera.addr() + "/stream=1", Path: "g12_camera"}},
		StatusEvery: 100 * time.Millisecond,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := g12link.Run(ctx, linkCfg, log.With("side", "g12"), func(st g12link.Status) {
			s.mu.Lock()
			s.last = st
			s.mu.Unlock()
		}); err != nil {
			t.Error(err)
		}
	}()
	t.Cleanup(func() { cancel(); <-done })
	return s
}

// ---------------------------------------------------------------- tests

func TestLinkEndToEnd(t *testing.T) {
	s := startStack(t, linkToken)

	// The aircraft reaches the dashboard through the G12, gimbal and camera included.
	var tel map[string]any
	eventually(t, "the drone online in the gateway with camera and gimbal", 10*time.Second, func() bool {
		_, tel = s.do("GET", "/api/v1/drones/g12", nil)
		cam, _ := tel["camera"].(map[string]any)
		gim, _ := tel["gimbal"].(map[string]any)
		return tel["online"] == true && cam["present"] == true && gim["present"] == true
	})
	if tel["link_app"] != true {
		t.Errorf("link_app = %v, want true", tel["link_app"])
	}
	st := s.status()
	if !st.Radio.Aircraft || st.Radio.SystemID == 0 || !st.Server.Connected {
		t.Errorf("link status: %+v", st)
	}
	if st.Gimbal == nil || !st.Gimbal.Connected {
		t.Errorf("gimbal status: %+v", st.Gimbal)
	}

	// A command from the dashboard reaches the autopilot over the link.
	if code, body := s.do("POST", "/api/v1/drones/g12/mode", map[string]any{"mode": "GUIDED"}); code != 200 {
		t.Fatalf("mode: %d %v", code, body)
	}
	if code, body := s.do("POST", "/api/v1/drones/g12/arm", nil); code != 200 {
		t.Fatalf("arm: %d %v", code, body)
	}
	eventually(t, "armed reported by the G12 status", 5*time.Second, func() bool { return s.status().Radio.Armed })

	// The gimbal command reaches the C12 as a Skydroid packet.
	if code, body := s.do("POST", "/api/v1/drones/g12/gimbal/center", nil); code != 200 {
		t.Fatalf("gimbal center: %d %v", code, body)
	}
	eventually(t, "a C12 packet", 3*time.Second, func() bool {
		s.c12.mu.Lock()
		defer s.c12.mu.Unlock()
		return len(s.c12.pkts) > 0
	})

	// The camera's video arrives at the server's ingest under the drone's name.
	eventually(t, "video packets at the ingest", 10*time.Second, func() bool { return s.ingest.count("g12_camera") > 20 })
	eventually(t, "the stream live in the status", 3*time.Second, func() bool {
		v := s.status().Video
		return len(v) == 1 && v[0].State == "live" && strings.Contains(v[0].Codec, "H264")
	})
}

func TestLinkWrongToken(t *testing.T) {
	s := startStack(t, "not-the-link-token-0123456789")
	eventually(t, "the refusal in the status", 8*time.Second, func() bool {
		return strings.Contains(s.status().Server.Error, "refused")
	})
	_, tel := s.do("GET", "/api/v1/drones/g12", nil)
	if tel["online"] == true || tel["link_app"] == true {
		t.Fatalf("a wrong token linked the drone: %v", tel)
	}
	if s.ingest.count("g12_camera") != 0 {
		t.Fatal("video got through with a wrong token")
	}
}

func TestLinkRefusesUserTokens(t *testing.T) {
	s := startStack(t, linkToken)
	for _, kind := range []string{"mavlink", "video"} {
		req, _ := http.NewRequest("GET", s.api.URL+"/api/v1/link/g12/"+kind, nil)
		req.Header.Set("Authorization", "Bearer "+opToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s with an operator token: %d, want 401", kind, resp.StatusCode)
		}
	}
}
