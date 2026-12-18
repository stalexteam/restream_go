package mtx

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The test binary doubles as a fake MediaMTX: with fakeMtxEnv set it records
// each launch in <dir>/runs and then follows <dir>/mode.
const fakeMtxEnv = "RESTREAM_TEST_FAKE_MEDIAMTX"

func TestMain(m *testing.M) {
	if dir := os.Getenv(fakeMtxEnv); dir != "" {
		runFakeMediamtx(dir)
		return
	}
	os.Exit(m.Run())
}

// runFakeMediamtx — mode "crash-first" dies on the first launch only; any
// other mode idles until killed.
func runFakeMediamtx(dir string) {
	runsPath := filepath.Join(dir, "runs")
	if f, err := os.OpenFile(runsPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		_, _ = f.WriteString("run\n")
		_ = f.Close()
	}
	mode, _ := os.ReadFile(filepath.Join(dir, "mode"))
	if strings.TrimSpace(string(mode)) == "crash-first" && fakeRuns(dir) == 1 {
		os.Exit(3)
	}
	time.Sleep(time.Minute)
	os.Exit(0)
}

func fakeRuns(dir string) int {
	raw, _ := os.ReadFile(filepath.Join(dir, "runs"))
	return strings.Count(string(raw), "\n")
}

// newFakeController points a controller at the test binary. start bypasses
// Render (the template is not what is under test here).
func newFakeController(t *testing.T, mode string, backoff time.Duration) (*Controller, string, *atomic.Int32) {
	t.Helper()
	state := t.TempDir()
	if err := os.WriteFile(filepath.Join(state, "mode"), []byte(mode), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeMtxEnv, state)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := NewController(base)
	c.binPath = exe
	c.stopTimeout = 2 * time.Second
	c.startupCheckDelay = 50 * time.Millisecond
	c.restartBackoffMin = backoff
	c.restartBackoffMax = backoff
	var lost atomic.Int32
	c.OnUnexpectedExit = func() { lost.Add(1) }
	t.Cleanup(func() { _ = c.Stop() })
	return c, state, &lost
}

func startFake(t *testing.T, c *Controller) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.startLocked(); err != nil {
		t.Fatalf("start: %v", err)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (c *Controller) aliveForTest() bool {
	c.mu.Lock()
	p := c.proc
	c.mu.Unlock()
	if p == nil {
		return false
	}
	select {
	case <-p.exited:
		return false
	default:
		return true
	}
}

// MediaMTX dying on its own is reported once and then MediaMTX comes back:
// without it no source can publish for the rest of the controller's life.
func TestControllerRestartsMediaMTXAfterAnUnexpectedExit(t *testing.T) {
	c, state, lost := newFakeController(t, "crash-first", 10*time.Millisecond)

	startFake(t, c)

	waitFor(t, "a second launch", func() bool { return fakeRuns(state) >= 2 })
	waitFor(t, "the relaunched MediaMTX to be tracked", c.aliveForTest)
	if got := lost.Load(); got != 1 {
		t.Fatalf("OnUnexpectedExit fired %d times, want 1", got)
	}
}

// Our own Stop is not a crash: no report, no relaunch.
func TestControllerStopIsNotAnUnexpectedExit(t *testing.T) {
	c, state, lost := newFakeController(t, "idle", 10*time.Millisecond)
	startFake(t, c)

	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)

	if runs := fakeRuns(state); runs != 1 {
		t.Fatalf("%d launches after Stop, want 1", runs)
	}
	if got := lost.Load(); got != 0 {
		t.Fatalf("OnUnexpectedExit fired %d times after Stop, want 0", got)
	}
}

// Stop during the restart backoff (controller shutdown right after a crash)
// wins: MediaMTX must not be resurrected behind the shutdown.
func TestControllerStopDuringRestartBackoffWins(t *testing.T) {
	c, state, lost := newFakeController(t, "crash-first", 500*time.Millisecond)
	startFake(t, c)
	waitFor(t, "the crash to be reported", func() bool { return lost.Load() == 1 })

	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)

	if runs := fakeRuns(state); runs != 1 {
		t.Fatalf("%d launches, want 1 (no relaunch after Stop)", runs)
	}
	if c.aliveForTest() {
		t.Fatal("a MediaMTX is tracked after Stop")
	}
}
