//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestResourceHistory(t *testing.T) {
	now := time.Unix(1700000040, 0).Truncate(time.Minute)
	r := resourceFixture(100, 10, 2000, 3000)
	var readErr error
	reads := 0
	m := newResourceMonitor(func() (resourceReading, error) { reads++; return r, readErr })
	m.sample(now)
	if m.historyPoints(now)[59].CPU != nil {
		t.Fatal("warmup was stored as zero")
	}
	r.TotalTicks += 100
	r.IdleTicks += 25
	m.sample(now.Add(5 * time.Second))
	r = resourceFixture(300, 135, 8000, 1000)
	m.sample(now.Add(10 * time.Second))
	p := m.historyPoints(now.Add(10 * time.Second))[59]
	if p.CPU == nil || *p.CPU != 75 || *p.Memory != 80 || *p.Disk != 30 || p.RX != nil {
		t.Fatal("independent peaks missing", p)
	}
	*p.CPU = 99
	readErr = errors.New("unavailable")
	m.sample(now.Add(time.Minute))
	pts := m.historyPoints(now.Add(time.Minute))
	if pts[59].CPU != nil || *pts[58].CPU != 75 || pts[59].Timestamp-pts[58].Timestamp != 60 {
		t.Fatal("gap or snapshot isolation")
	}
	if m.historyPoints(now.Add(time.Hour))[0].CPU != nil {
		t.Fatal("stale entry escaped window")
	}
	readErr = nil
	m.sample(now.Add(time.Hour))
	r.TotalTicks += 100
	r.IdleTicks += 100
	m.sample(now.Add(time.Hour + 5*time.Second))
	if v := m.historyPoints(now.Add(time.Hour + 5*time.Second))[59].CPU; v == nil || *v != 0 {
		t.Fatal("ring wrap retained old peak")
	}
	if reads != 6 {
		t.Fatalf("history triggered extra reads: %d", reads)
	}
	size := reflect.TypeOf(m.history).Size()
	t.Logf("history state: %d bytes", size)
	if size > 4096 {
		t.Fatal("history storage grew beyond 4 KiB")
	}
}

func TestResourceHistoryNetwork(t *testing.T) {
	m := newResourceMonitor(nil)
	now := time.Unix(1700000040, 0).Truncate(time.Minute)
	m.recordNetwork(now, 100, 300, true)
	m.recordNetwork(now.Add(time.Millisecond), 120, 301, true)
	m.recordNetwork(now.Add(5*time.Second), 600, 300, true)
	p := m.historyPoints(now.Add(5 * time.Second))[59]
	if p.RX == nil || *p.RX != 100 || *p.TX != 0 || p.CPU != nil {
		t.Fatal("bad network sample", p)
	}
	now = now.Add(time.Minute)
	m.recordNetwork(now, 9000, 10000, true)
	m.recordNetwork(now.Add(time.Second), 1, 10000, true)
	m.recordNetwork(now.Add(4*time.Second), 0, 0, false)
	m.recordNetwork(now.Add(6*time.Second), 500, 600, true)
	if m.historyPoints(now.Add(6 * time.Second))[59].RX != nil {
		t.Fatal("reset, error, or long gap became a rate")
	}
}

func TestDiagnosticsAPI(t *testing.T) {
	a := testApp()
	a.monitor = newResourceMonitor(func() (resourceReading, error) { t.Fatal("unexpected sample"); return resourceReading{}, nil })
	p, err := readProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/v1/processes/%d/details", p.PID)
	for _, url := range []string{path + "?start_time=" + p.Start, "/api/v1/system/history"} {
		if w := request(a, "GET", url, "", ""); w.Code != 401 {
			t.Fatal(w.Code)
		}
		if w := request(a, "POST", url, "", testToken); w.Code != 404 {
			t.Fatal(w.Code)
		}
	}
	w := request(a, "GET", "/api/v1/system/history", "", testToken)
	var hist struct {
		Points []historyPoint `json:"points"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &hist) != nil || len(hist.Points) != 60 || strings.Contains(w.Body.String(), `"cpu"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, bad := range []string{path, path + "?start_time=x", path + "?start_time=1&start_time=2", "/api/v1/processes/../details?start_time=1"} {
		if w := request(a, "GET", bad, "", testToken); w.Code != 400 {
			t.Fatal(bad, w.Code)
		}
	}
	if w := request(a, "GET", path+"?start_time="+p.Start+"0", "", testToken); w.Code != 409 {
		t.Fatal(w.Code)
	}
	w = request(a, "GET", path+"?start_time="+p.Start, "", testToken)
	var d processDetails
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &d) != nil || d.Start != p.Start || d.PID != os.Getpid() || d.PPID != os.Getppid() || d.Threads < 1 || d.Elapsed == nil {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, key := range []string{"cmdline", "environ", "argv", "rchar", "wchar"} {
		if strings.Contains(w.Body.String(), key) {
			t.Fatal(key)
		}
	}
	d = processDetails{}
	d.parseIO("rchar: 100\nread_bytes: 0\nwrite_bytes: bad\ncancelled_write_bytes: 1\n")
	if d.Read == nil || *d.Read != 0 || d.Written != nil {
		t.Fatal("unavailable I/O must differ from zero")
	}
}

func BenchmarkHistoryRecord(b *testing.B) {
	var h resourceHistory
	s := resourceSnapshot{sampledAt: time.Now(), Memory: memoryUsage{Total: 100, Used: 20}, Disk: rootDiskUsage{Total: 100, Used: 30}, Monitor: resourceMonitorStatus{State: "ok"}}
	b.ReportAllocs()
	for b.Loop() {
		h.record(s)
	}
}
