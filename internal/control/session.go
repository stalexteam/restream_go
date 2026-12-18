package control

import (
	"log"
	"strconv"

	"restream_go/internal/platform"
)

const (
	stateOffline  = platform.StateOffline
	stateLive     = platform.StateLive
	stateFallback = platform.StateFallback
)

func (m *Manager) setSessionState(s platform.State) { m.sessionState.Store(int32(s)) }

func (m *Manager) isDefaultSourceLocked(sourceName string) bool {
	src, ok := m.sources.Get(sourceName)
	return ok && src.isDefault
}

// --- сигнали платформ (у клоні — синхронно з горутини-власника машини) ---

// OnPlatformStalled — relay платформи застояв: для дефолтного source це
// відкриває сесійне вікно очікування.
func (m *Manager) OnPlatformStalled(platformName string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.platforms.Get(platformName)
	if !ok || !m.isDefaultSourceLocked(e.sourceName) {
		return
	}
	if m.sessionState.Load() == int32(stateLive) {
		log.Printf("platform %s reports a stalled relay -> session LIVE -> FALLBACK", platformName)
		m.setSessionState(stateFallback)
		m.scheduleSessionTimeoutLocked()
		m.notify()
	}
}

// OnPlatformRecovered — платформа безшовно повернулась на relay.
func (m *Manager) OnPlatformRecovered(platformName string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.platforms.Get(platformName)
	if !ok || !m.isDefaultSourceLocked(e.sourceName) {
		return
	}
	if m.sessionState.Load() == int32(stateFallback) {
		log.Printf("platform %s is back on the live feed -> session FALLBACK -> LIVE, offline timer cancelled",
			platformName)
		m.setSessionState(stateLive)
		m.cancelSessionTimeoutLocked()
		m.notify()
	}
}

// OnPlatformGaveUp — платформа заглушила себе; стоп OBS лише коли не лишилось
// жодної живої платформи (P7,:2046).
func (m *Manager) OnPlatformGaveUp(platformName string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.anyPlatformAliveLocked() {
		log.Printf("no platform is left alive -- asking OBS to stop the whole stream")
		m.emitEvent("error",
			"No enabled platform could be reached -- check the URLs/keys in Settings. "+
				"Broadcast stopped, and a stop command was sent to the OBS browser-source. "+
				"If OBS is still streaming, set its Page permission to \"Full access to OBS\".")
		m.requestStopStreamingInOBS()
		return
	}
	log.Printf("platform %s gave up -- other platforms keep streaming, OBS not touched", platformName)
	m.emitEvent("warning", platformName+": couldn't connect -- this platform stopped. "+
		"The broadcast keeps going on the others.")
}

// anyPlatformAliveLocked — «жива» = обидва гейти відкриті, не failed, and
// either on air or about to be: its source is already publishing and its
// contract check is still running. Stopping OBS then would take that platform
// down with the one that gave up.
func (m *Manager) anyPlatformAliveLocked() bool {
	for _, e := range m.platforms.Values() {
		if !e.rt.EffectiveEnabled() || e.rt.Failed() {
			continue
		}
		if e.rt.State() != stateOffline {
			return true
		}
		if src, ok := m.sources.Get(e.sourceName); ok && src.checkPendingLocked() {
			return true
		}
	}
	return false
}

// checkPendingLocked — the source is publishing and its contract check has not
// finished: its platforms start as soon as it passes.
func (s *Source) checkPendingLocked() bool {
	return s.available && !s.validated && s.contractError == ""
}

func (m *Manager) anyPlatformActiveLocked() bool {
	for _, e := range m.platforms.Values() {
		if e.rt.State() != stateOffline {
			return true
		}
	}
	return false
}

// --- сигнали OBS / латч / детектор штатного стопу ---

// OnManualStop — штатний стоп OBS з obs-source.html.
func (m *Manager) OnManualStop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastStartedObsID = ""
	m.lastHaltedObsID = ""
	now := m.clock.Now()
	m.gracefulStopAt.Store(&now)
	wasActive := m.sessionState.Load() != int32(stateOffline)
	// Logged unconditionally: OBS sends this on ANY streaming -> not streaming
	// transition (a click on Stop, but also an output that failed on its own).
	log.Printf("stop_broadcast received from obs-source (session %s) -> treating it as a deliberate stop",
		platform.State(m.sessionState.Load()))
	m.setSessionState(stateOffline)
	m.cancelSessionTimeoutLocked()
	defaultName := ""
	if src := m.defaultSource.Load(); src != nil {
		defaultName = src.name
	}
	anyStopped := false
	for _, e := range m.platforms.Values() {
		if e.sourceName == defaultName {
			if e.rt.Halt() {
				anyStopped = true
			}
		} else {
			e.rt.GracefulStopIfFallback()
		}
	}
	if wasActive || anyStopped {
		log.Printf("OBS reports streaming stopped -> ending the broadcast")
		m.emitEvent("info", "Broadcast ended")
	}
	m.notify()
}

// OnDashboardHalt — ручний HALT із дашборда: стоп усього + латч сесії.
func (m *Manager) OnDashboardHalt() {
	m.mu.Lock()
	defer m.mu.Unlock()
	anyActive := m.sessionState.Load() != int32(stateOffline)
	for _, e := range m.platforms.Values() {
		if e.rt.Halt() {
			anyActive = true
		}
	}
	m.setSessionState(stateOffline)
	m.cancelSessionTimeoutLocked()
	if !anyActive {
		return
	}
	log.Printf("HALT requested from the dashboard -> stopping everything and asking OBS to stop")
	m.emitEvent("warning", "Broadcast halted from the dashboard")
	m.lastHaltedObsID = m.lastStartedObsID
	m.requestStopStreamingInOBS()
}

// ReportOBSSession — obs-source.html доповів id поточної сесії стриму.
func (m *Manager) ReportOBSSession(obsID string) {
	if obsID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastStartedObsID = obsID
}

// IsSessionHalted — чи саме ця сесія OBS заглушена.
func (m *Manager) IsSessionHalted(obsID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return obsID != "" && obsID == m.lastHaltedObsID
}

func (m *Manager) isCurrentSessionHaltedLocked() bool {
	return m.lastHaltedObsID != "" && m.lastStartedObsID == m.lastHaltedObsID
}

// OnOBSStreamingStarted — obs-source.html повідомив про старт стриму.
func (m *Manager) OnOBSStreamingStarted() {
	log.Printf("OBS reports streaming started (obs-source.html, session %s)",
		platform.State(m.sessionState.Load()))
}

// OnMediaMTXConnectTimeout — MediaMTX закрив з'єднання по readTimeout, не
// дочекавшись публікації; попередження глобальне.
func (m *Manager) OnMediaMTXConnectTimeout() {
	m.mu.Lock()
	if m.anyPlatformActiveLocked() || m.sessionState.Load() != int32(stateOffline) {
		m.mu.Unlock()
		return
	}
	now := m.clock.Now()
	if now-m.lastConnectTimeoutToastAt < ConnectTimeoutToastCooldownSec {
		m.mu.Unlock()
		return
	}
	m.lastConnectTimeoutToastAt = now
	m.mu.Unlock()

	log.Printf("a source failed to finish connecting to MediaMTX within the connect timeout -- " +
		"consider raising it in Settings")
	m.emitEvent("warning",
		"The source didn't finish connecting in time -- try raising the connect timeout in Settings")
}

// OnMediaMTXLost — MediaMTX died on its own. Every publisher and reader went
// with it, and a dead MediaMTX sends no unavailable hooks: run them here, so
// the platforms fall back to the backup video and the session timer starts
// exactly as for a real disconnect. The restarted MediaMTX sends a fresh
// available hook once the source reconnects.
func (m *Manager) OnMediaMTXLost() {
	m.mu.Lock()
	var paths []string
	for _, src := range m.sources.Values() {
		if src.available && src.activePath != "" {
			paths = append(paths, src.activePath)
		}
	}
	m.mu.Unlock()
	if len(paths) == 0 {
		log.Printf("mediamtx is gone -- no source was publishing")
		return
	}
	for _, path := range paths {
		log.Printf("mediamtx is gone -> treating %s as unpublished", path)
		m.OnUnavailable(path)
	}
}

// --- сесійний offline-таймер ---

func (m *Manager) scheduleSessionTimeoutLocked() {
	m.cancelSessionTimeoutLocked()
	timeoutSec := intOr(m.config, "offline_timeout_sec", DefaultOfflineTimeoutSec)
	deadline := m.wall() + float64(timeoutSec)
	m.fallbackDeadline = &deadline
	log.Printf("session offline timer armed: the broadcast ends in %d s unless the source comes back", timeoutSec)
	m.timeoutTimer = m.timers("session", floatSeconds(float64(timeoutSec)), m.onSessionTimeout)
}

func (m *Manager) cancelSessionTimeoutLocked() {
	if m.timeoutTimer != nil {
		m.timeoutTimer.Stop()
		m.timeoutTimer = nil
	}
	m.fallbackDeadline = nil
}

// onSessionTimeout — source не повернувся у вікні: гасимо всі платформи.
func (m *Manager) onSessionTimeout() {
	m.mu.Lock()
	if m.sessionState.Load() != int32(stateFallback) {
		m.mu.Unlock()
		return
	}
	m.cancelSessionTimeoutLocked()
	m.setSessionState(stateOffline)
	log.Printf("gave up waiting for the source to recover after %s s -> ending the broadcast (all platforms)",
		strconv.Itoa(intOr(m.config, "offline_timeout_sec", DefaultOfflineTimeoutSec)))
	for _, e := range m.platforms.Values() {
		e.rt.Halt()
	}
	m.notify()
	m.mu.Unlock()
	m.emitEvent("warning", "Broadcast ended -- the source did not reconnect in time")
}
