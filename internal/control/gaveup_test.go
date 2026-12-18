package control

import (
	"testing"

	"restream_go/internal/platform"
)

// stateRuntime — a platform stub with a settable state for the give-up and
// MediaMTX-loss rules.
type stateRuntime struct {
	stubRuntime
	state       platform.State
	enabled     bool
	failed      bool
	unavailable int
}

func (s *stateRuntime) State() platform.State  { return s.state }
func (s *stateRuntime) EffectiveEnabled() bool { return s.enabled }
func (s *stateRuntime) Failed() bool           { return s.failed }
func (s *stateRuntime) OnSourceUnavailable()   { s.unavailable++ }

// twoSourceConfig — Twitch on the default OBS source, YouTube on a second one.
func twoSourceConfig() *Dict {
	raw := []byte(`{
		"sources": [
			{"name": "Main", "is_default": true, "type": "rtmp", "live_path": "live/main"},
			{"name": "Cam", "type": "rtmp", "live_path": "live/cam"}
		],
		"platforms": [
			{"name": "Twitch", "type": "rtmp", "enabled": true, "source": "Main"},
			{"name": "YouTube", "type": "rtmp", "enabled": true, "source": "Cam"}
		]
	}`)
	config, err := Loads(raw)
	if err != nil {
		panic(err)
	}
	return config
}

func newStateStand(t *testing.T) (*Manager, map[string]*stateRuntime, *[]string) {
	t.Helper()
	runtimes := map[string]*stateRuntime{}
	mgr := newTestManager(t, twoSourceConfig(), func(m *Manager, e *platformEntry) Runtime {
		rt := &stateRuntime{stubRuntime: stubRuntime{mgr: m, name: e.name}, enabled: true}
		runtimes[e.name] = rt
		return rt
	})
	var controls []string
	mgr.OnControl = func(command string) { controls = append(controls, command) }
	return mgr, runtimes, &controls
}

func markPublishing(t *testing.T, mgr *Manager, sourceName, path string) {
	t.Helper()
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	src, ok := mgr.sources.Get(sourceName)
	if !ok {
		t.Fatalf("no source %s", sourceName)
	}
	src.available = true
	src.activePath = path
}

// YouTube's source is already publishing and its contract check is still
// running, so YouTube is about to go live. Twitch giving up must not stop OBS
// and take YouTube down with it.
func TestGivingUpPlatformLeavesOBSAloneWhileAnotherIsStarting(t *testing.T) {
	mgr, runtimes, controls := newStateStand(t)
	runtimes["Twitch"].failed = true
	markPublishing(t, mgr, "Cam", "live/cam")

	mgr.OnPlatformGaveUp("Twitch")

	if len(*controls) != 0 {
		t.Fatalf("OBS got %v, want nothing while YouTube is starting", *controls)
	}
}

// A publishing source whose contract check failed holds its platforms back:
// they are not about to start, so they do not keep OBS running.
func TestGivingUpPlatformStopsOBSWhenTheOtherSourceFailedItsCheck(t *testing.T) {
	mgr, runtimes, controls := newStateStand(t)
	runtimes["Twitch"].failed = true
	markPublishing(t, mgr, "Cam", "live/cam")
	mgr.mu.Lock()
	src, _ := mgr.sources.Get("Cam")
	src.contractError = "declared 2 audio tracks, got 1"
	mgr.mu.Unlock()

	mgr.OnPlatformGaveUp("Twitch")

	if len(*controls) != 1 || (*controls)[0] != "stop_streaming" {
		t.Fatalf("OBS got %v, want [stop_streaming]", *controls)
	}
}

// Once a source passed its check its platforms have started; one still
// OFFLINE was taken off air on purpose and will not come back by itself.
func TestGivingUpPlatformStopsOBSWhenTheOtherPlatformIsDoneForThisBroadcast(t *testing.T) {
	mgr, runtimes, controls := newStateStand(t)
	runtimes["Twitch"].failed = true
	markPublishing(t, mgr, "Cam", "live/cam")
	mgr.mu.Lock()
	src, _ := mgr.sources.Get("Cam")
	src.validated = true
	mgr.mu.Unlock()

	mgr.OnPlatformGaveUp("Twitch")

	if len(*controls) != 1 || (*controls)[0] != "stop_streaming" {
		t.Fatalf("OBS got %v, want [stop_streaming]", *controls)
	}
}

// Nothing else can go out: OBS is still told to stop, as before.
func TestGivingUpLastPlatformStopsOBS(t *testing.T) {
	mgr, runtimes, controls := newStateStand(t)
	runtimes["Twitch"].failed = true

	mgr.OnPlatformGaveUp("Twitch")

	if len(*controls) != 1 || (*controls)[0] != "stop_streaming" {
		t.Fatalf("OBS got %v, want [stop_streaming]", *controls)
	}
}

// A dead MediaMTX sends no unavailable hooks. The controller runs them itself,
// so the platforms fall back to the backup video and the session timer starts
// exactly as for a real disconnect.
func TestMediaMTXLossUnpublishesEverySource(t *testing.T) {
	mgr, runtimes, _ := newStateStand(t)
	markPublishing(t, mgr, "Main", "live/main")
	markPublishing(t, mgr, "Cam", "live/cam")
	mgr.mu.Lock()
	mgr.setSessionState(stateLive)
	mgr.mu.Unlock()

	mgr.OnMediaMTXLost()

	for name, rt := range runtimes {
		if rt.unavailable != 1 {
			t.Errorf("%s got %d unavailable events, want 1", name, rt.unavailable)
		}
	}
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	for _, name := range []string{"Main", "Cam"} {
		if src, _ := mgr.sources.Get(name); src.available {
			t.Errorf("source %s still marked available", name)
		}
	}
	if got := platform.State(mgr.sessionState.Load()); got != stateFallback {
		t.Errorf("session %v, want FALLBACK", got)
	}
}
