//go:build linux

package main

import (
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
)

type processDetails struct {
	PID     int     `json:"pid"`
	Start   string  `json:"start_time"`
	PPID    int     `json:"ppid"`
	Threads int     `json:"threads"`
	Memory  uint64  `json:"memory_bytes"`
	Elapsed *uint64 `json:"elapsed_seconds,omitempty"`
	Read    *uint64 `json:"read_bytes,omitempty"`
	Written *uint64 `json:"write_bytes,omitempty"`
}

func readProcField(dir *os.Root, name string) (string, error) {
	f, err := dir.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4096))
	return string(b), err
}

func (d *processDetails) parseIO(raw string) {
	for line := range strings.Lines(raw) {
		key, value, ok := strings.Cut(line, ":")
		if !ok || (key != "read_bytes" && key != "write_bytes") {
			continue
		}
		n, err := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
		if err != nil {
			continue
		}
		if key == "read_bytes" {
			d.Read = &n
		} else {
			d.Written = &n
		}
	}
}

func (a *app) processDetails(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/processes/"), "/details")
	pid, err := strconv.Atoi(id)
	params := r.URL.Query()
	start := params.Get("start_time")
	ticks, tickErr := strconv.ParseUint(start, 10, 64)
	if err != nil || pid <= 0 || strconv.Itoa(pid) != id || tickErr != nil || len(params["start_time"]) != 1 {
		fail(w, 400, "Expected a PID and its start_time")
		return
	}
	// Pin one Linux procfs directory. Relative reads cannot switch to a new
	// process at the same PID between the identity check and the I/O read.
	dir, err := os.OpenRoot("/proc/" + id)
	if err != nil {
		fail(w, 404, "Process unavailable; refresh the list")
		return
	}
	defer dir.Close()
	raw, err := readProcField(dir, "stat")
	up := uptime()
	p, parseErr := parseStat(raw, up)
	if err != nil || parseErr != nil || p.PID != pid || p.Start != start {
		fail(w, 409, "Process changed or exited; refresh the list")
		return
	}
	d := processDetails{PID: pid, Start: start, PPID: p.PPID, Threads: p.threads, Memory: p.Memory}
	if elapsed := up - float64(ticks)/processTicksPerSecond; up > 0 && elapsed >= 0 {
		seconds := uint64(elapsed)
		d.Elapsed = &seconds
	}
	// /proc/PID/io may be inaccessible even when stat is readable. Missing
	// fields are unknown, never a fabricated zero. No command line or env.
	if data, err := readProcField(dir, "io"); err == nil {
		d.parseIO(data)
	}
	output(w, 200, d)
}
