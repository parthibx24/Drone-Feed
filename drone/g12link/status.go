package g12link

import (
	"sync"
	"time"
)

// Status is what the app shows. One is produced every Config.StatusEvery.
type Status struct {
	Time   time.Time      `json:"time"`
	Radio  RadioStatus    `json:"radio"`
	Server ServerStatus   `json:"server"`
	GCS    *PeerStatus    `json:"gcs,omitempty"`
	Gimbal *PeerStatus    `json:"gimbal,omitempty"`
	Video  []StreamStatus `json:"video"`
}

// RadioStatus is the aircraft as seen through the G12's radio.
type RadioStatus struct {
	// Aircraft: an autopilot heartbeat arrived in the last 3 s.
	Aircraft bool    `json:"aircraft"`
	SystemID uint8   `json:"system_id,omitempty"`
	Armed    bool    `json:"armed"`
	RxBps    float64 `json:"rx_bps"` // radio → G12
	TxBps    float64 `json:"tx_bps"` // G12 → radio
	Error    string  `json:"error,omitempty"`
}

// ServerStatus is the MAVLink link to the dashboard.
type ServerStatus struct {
	Connected bool    `json:"connected"`
	Since     string  `json:"since,omitempty"` // RFC 3339, while connected
	RxBps     float64 `json:"rx_bps"`
	TxBps     float64 `json:"tx_bps"`
	Error     string  `json:"error,omitempty"`
}

// PeerStatus is a local MAVLink peer (QGroundControl, the gimbal bridge).
type PeerStatus struct {
	Connected bool   `json:"connected"`
	Error     string `json:"error,omitempty"`
}

// StreamStatus is one camera stream being republished.
type StreamStatus struct {
	Name  string  `json:"name"`
	Path  string  `json:"path"`
	State string  `json:"state"` // connecting, live, retrying
	Bps   float64 `json:"bps"`
	Codec string  `json:"codec,omitempty"`
	Error string  `json:"error,omitempty"`
}

// meter turns a byte counter into a rate.
type meter struct {
	mu    sync.Mutex
	total uint64
	last  uint64
	at    time.Time
	rate  float64
}

func (m *meter) add(n int) {
	m.mu.Lock()
	m.total += uint64(n)
	m.mu.Unlock()
}

// sample returns bits per second since the previous sample.
func (m *meter) sample(now time.Time) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.at.IsZero() {
		if dt := now.Sub(m.at).Seconds(); dt > 0 {
			m.rate = float64(m.total-m.last) * 8 / dt
		}
	}
	m.last, m.at = m.total, now
	return m.rate
}
