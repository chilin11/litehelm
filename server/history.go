//go:build linux

package main

import (
	"net/http"
	"time"
)

// Fixed memory. Only the existing sampler and /system reads contribute data.
// The monitor mutex also protects the ring and network baseline.
const historyMinutes = 60

type historyMinute struct {
	minute             int64
	cpu, memory, disk  float32
	rx, tx             float32
	resources, network bool
}

type resourceHistory struct {
	minutes     [historyMinutes]historyMinute
	lastNetwork time.Time
	rx, tx      uint64
}

func (h *resourceHistory) slot(at time.Time) *historyMinute {
	minute := at.Unix() / 60
	p := &h.minutes[minute%historyMinutes]
	if p.minute != minute {
		*p = historyMinute{minute: minute}
	}
	return p
}

func (h *resourceHistory) record(s resourceSnapshot) {
	if s.Monitor.State != "ok" || s.sampledAt.Unix() < 0 {
		return
	}
	p := h.slot(s.sampledAt)
	p.resources = true
	p.cpu = max(p.cpu, float32(s.CPUPercent))
	p.memory = max(p.memory, float32(100*float64(s.Memory.Used)/float64(s.Memory.Total)))
	p.disk = max(p.disk, float32(100*float64(s.Disk.Used)/float64(s.Disk.Total)))
}

// Do not scan network interfaces on the timer. Reuse existing foreground
// requests, ignore overlapping reads, and never interpolate across long gaps.
func (m *resourceMonitor) recordNetwork(at time.Time, rx, tx uint64, valid bool) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	h := &m.history
	if !at.After(h.lastNetwork) || at.Unix() < 0 {
		return
	}
	if !valid {
		h.lastNetwork = time.Time{}
		return
	}
	dt := at.Sub(h.lastNetwork)
	if dt < time.Second {
		return
	}
	if !h.lastNetwork.IsZero() && dt < resourceMaxAge && rx >= h.rx && tx >= h.tx {
		p := h.slot(at)
		p.network = true
		p.rx = max(p.rx, float32(float64(rx-h.rx)/dt.Seconds()))
		p.tx = max(p.tx, float32(float64(tx-h.tx)/dt.Seconds()))
	}
	h.lastNetwork, h.rx, h.tx = at, rx, tx
}

type historyPoint struct {
	Timestamp int64    `json:"timestamp"`
	CPU       *float32 `json:"cpu,omitempty"`
	Memory    *float32 `json:"memory,omitempty"`
	Disk      *float32 `json:"disk,omitempty"`
	RX        *float32 `json:"rx_bps,omitempty"`
	TX        *float32 `json:"tx_bps,omitempty"`
}

func (m *resourceMonitor) historyPoints(now time.Time) []historyPoint {
	var ring [historyMinutes]historyMinute
	if m != nil {
		m.mu.RLock()
		ring = m.history.minutes
		m.mu.RUnlock()
	}
	// Point into a private copy. No lock while building or encoding the response.
	points := make([]historyPoint, historyMinutes)
	for i := range points {
		minute := now.Unix()/60 - int64(historyMinutes-1-i)
		out := &points[i]
		out.Timestamp = minute * 60
		if minute < 0 {
			continue
		}
		p := &ring[minute%historyMinutes]
		if p.minute != minute {
			continue
		}
		if p.resources {
			out.CPU, out.Memory, out.Disk = &p.cpu, &p.memory, &p.disk
		}
		if p.network {
			out.RX, out.TX = &p.rx, &p.tx
		}
	}
	return points
}

func (a *app) history(w http.ResponseWriter) {
	output(w, http.StatusOK, map[string]any{"points": a.monitor.historyPoints(time.Now())})
}
