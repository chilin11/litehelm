//go:build linux

package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestProcessCPUWindow(t *testing.T) {
	now := time.Now()
	prev := processCPUPoint{"123", 200, now}
	ps := []process{
		{PID: 1, Start: "123", ticks: 200, CPU: 75},
		{PID: 2, Start: "123", ticks: 500, CPU: 2},
		{PID: 3, Start: "124", ticks: 900, Memory: 1234}, // reused PID
		{PID: 4, Start: "123", ticks: 199},               // reset
		{PID: 5, Start: "123", ticks: 300, CPU: 98},
	}
	for i := range ps {
		ps[i].measureCPU(prev, now.Add(1500*time.Millisecond))
	}
	if ps[1].RecentCPU == nil || *ps[1].RecentCPU != 200 || ps[1].IntervalMS != 1500 || ps[1].CPU != 2 {
		t.Fatalf("multi-core, actual interval, or lifetime average incorrect: %+v", ps[1])
	}
	if ps[0].RecentCPU == nil || *ps[0].RecentCPU != 0 || ps[2].RecentCPU != nil || ps[3].RecentCPU != nil {
		t.Fatalf("zero vs unavailable: %+v", ps)
	}
	for _, base := range []processCPUPoint{{}, {"123", 100, now.Add(time.Second)}, {"123", 100, now.Add(-time.Millisecond)}} {
		p := process{Start: "123", ticks: 300}
		p.measureCPU(base, now)
		if p.RecentCPU != nil || p.IntervalMS != 0 {
			t.Fatal("invalid baseline accepted")
		}
	}
	sortProcesses(ps, "recent")
	for i, pid := range []int{2, 5, 1, 3, 4} {
		if ps[i].PID != pid {
			t.Fatalf("rank %d: got PID %d, want %d", i, ps[i].PID, pid)
		}
	}
	sortProcesses(ps, "cpu")
	if ps[0].PID != 5 {
		t.Fatal("lifetime sort changed")
	}
	sortProcesses(ps, "memory")
	if ps[0].PID != 3 {
		t.Fatal("memory sort changed")
	}
}

func TestProcessCPUStatCounters(t *testing.T) {
	fields := strings.Fields(strings.Repeat("0 ", 22))
	fields[0], fields[11], fields[12], fields[19] = "R", "123", "45", "100"
	stat := func() string { return "33 (worker) " + strings.Join(fields, " ") }
	p, err := parseStat(stat(), 3)
	if err != nil || p.ticks != 168 || p.CPU != 84 {
		t.Fatal(p, err)
	}
	for _, invalid := range []string{"-1", "x", "18446744073709551615"} {
		fields[11] = invalid
		if _, err := parseStat(stat(), 3); err == nil {
			t.Fatal("invalid or overflowing ticks accepted", invalid)
		}
	}
}

func TestProcessCPUAPI(t *testing.T) {
	a := testApp()
	base := "/api/v1/processes?sort=cpu&limit=1&q=" + strconv.Itoa(os.Getpid())
	w := request(a, "GET", base, "", testToken)
	if w.Code != 200 || strings.Contains(w.Body.String(), "cpu_window") || strings.Contains(w.Body.String(), "cpu_recent_percent") {
		t.Fatal("legacy request changed", w.Code, w.Body.String())
	}
	w = request(a, "GET", base+"&cpu_window=1s", "", testToken)
	var reply struct {
		Window    string    `json:"cpu_window"`
		Processes []process `json:"processes"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Window != "1s" || len(reply.Processes) != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	p := reply.Processes[0]
	if p.PID != os.Getpid() || p.Start == "" || p.RecentCPU == nil || *p.RecentCPU < 0 || p.IntervalMS < 1000 {
		t.Fatal(w.Body.String())
	}
	w = request(a, "GET", "/api/v1/system", "", testToken)
	if !strings.Contains(w.Body.String(), `"process_cpu_recent":true`) {
		t.Fatal("missing capability")
	}
}

func TestProcessCPUWindowLimits(t *testing.T) {
	a := testApp()
	const path = "/api/v1/processes?sort=cpu&cpu_window=1s"
	if w := request(a, "GET", path, "", ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	for _, q := range []string{"cpu_window=1s", "sort=cpu&cpu_window=", "sort=cpu&cpu_window=30s", "sort=cpu&sort=memory&cpu_window=1s", "sort=cpu&cpu_window=1s&cpu_window=1s"} {
		if w := request(a, "GET", "/api/v1/processes?"+q, "", testToken); w.Code != 400 {
			t.Fatal(q, w.Code)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := httptest.NewRequest("GET", path, nil).WithContext(ctx)
	r.Header.Set("Authorization", "Bearer "+testToken)
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.ServeHTTP(httptest.NewRecorder(), r)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for a.cpuSampleMu.TryLock() {
		a.cpuSampleMu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("sample did not start")
		}
		time.Sleep(time.Millisecond)
	}
	if w := request(a, "GET", path, "", testToken); w.Code != 429 {
		t.Fatal("overlapping sample accepted", w.Code)
	}
	if w := request(a, "GET", "/api/v1/system", "", testToken); w.Code != 200 {
		t.Fatal("sample blocked overview", w.Code)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(750 * time.Millisecond):
		t.Fatal("cancellation did not release sample promptly")
	}
	if len(a.slots) != 0 || !a.cpuSampleMu.TryLock() {
		t.Fatal("request slot or sample lock leaked")
	}
	a.cpuSampleMu.Unlock()
}
