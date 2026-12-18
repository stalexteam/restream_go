package control

import (
	"fmt"
	"log"
	"runtime"
	"strings"
	"time"

	"restream_go/internal/platform"
)

// StatusLogInterval is how often the status line is written during a broadcast.
const StatusLogInterval = 60 * time.Second

// LogStatusLoop writes one status line per interval while anything is on air,
// so a post-mortem has a timeline leading up to the failure (bitrate, output
// health, memory growth). It stays silent while everything is offline and
// returns on Shutdown.
func (m *Manager) LogStatusLoop(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-m.stopped:
			return
		case <-ticker.C:
		}
		if line := m.statusLine(); line != "" {
			log.Print(line)
		}
	}
}

// statusLine returns "" when there is nothing on air to report.
func (m *Manager) statusLine() string {
	m.mu.Lock()
	entries := m.platforms.Values()
	m.mu.Unlock()

	session := platform.State(m.sessionState.Load())
	offline := platform.StateOffline.String()
	var parts []string
	for _, e := range entries {
		st := e.rt.Status()
		if st.State == offline {
			continue
		}
		rtt := "-"
		if st.Output.RTTMs != nil {
			rtt = fmt.Sprintf("%dms", *st.Output.RTTMs)
		}
		parts = append(parts, fmt.Sprintf(
			"%s: %s in=%d+%dkbps flowing=%t relay=%t backup=%t out=%t up=%ds restarts=%d dropped=%d behind=%t rtt=%s",
			e.name, st.State, st.Obs.VideoKbps, st.Obs.AudioKbps, st.Obs.Flowing,
			st.RelayRunning, st.BackupRunning, st.Output.Running, st.Output.UptimeSec,
			st.Output.Restarts, st.Output.Dropped, st.Output.Behind, rtt))
	}
	if session == platform.StateOffline && len(parts) == 0 {
		return ""
	}

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	return fmt.Sprintf("status: session=%s heap=%dMB sys=%dMB goroutines=%d | %s",
		session, mem.HeapAlloc>>20, mem.Sys>>20, runtime.NumGoroutine(), strings.Join(parts, " | "))
}
