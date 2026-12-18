package platform

import (
	"sync"
	"testing"
	"time"
)

// fakeOut — an output whose record behaves like the real ones: EverRanLong
// only turns true once a long run has ended on its own, a run in progress
// shows up as uptime, and Start forgets both.
type fakeOut struct {
	mu          sync.Mutex
	running     bool
	uptime      float64
	everRanLong bool
}

func (f *fakeOut) Start() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.everRanLong = false
	f.uptime = 0
}

func (f *fakeOut) Stop(time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running = false
	f.uptime = 0
}

func (f *fakeOut) IsRunning() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running
}

func (f *fakeOut) EverRanLong() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.everRanLong
}

func (f *fakeOut) UptimeSec() float64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.uptime
}

// streamingForAnHour — one connection, up for an hour and still going: the
// state of a platform that has been live all along.
func (f *fakeOut) streamingForAnHour() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running = true
	f.uptime = 3600
}

func (f *fakeOut) PID() (int, bool)  { return 0, false }
func (f *fakeOut) RestartCount() int { return 0 }

func pipelineWithFakeOut(t *testing.T) (*Pipeline, *fakeOut, *[]bool) {
	t.Helper()
	p := testPipeline(t, plainSpec(), 0)
	out := &fakeOut{}
	p.Out = out
	var flaps []bool
	p.OnOutFlapping = func(neverSucceeded bool) { flaps = append(flaps, neverSucceeded) }
	return p, out, &flaps
}

// A platform that streamed fine and then had its output bounced (new
// parameters after a fallback) was reached this broadcast: one failed
// reconnect must not brand it unreachable.
func TestOutputReachedThisBroadcastSurvivesABounce(t *testing.T) {
	p, out, flaps := pipelineWithFakeOut(t)
	out.streamingForAnHour()

	p.BounceOutput()
	p.outFlapping(true)

	if len(*flaps) != 1 || (*flaps)[0] {
		t.Fatalf("flapping reported %v, want [false] (the platform was reached earlier)", *flaps)
	}
	if !p.OutputAlive() {
		t.Fatal("OutputAlive must stay true for a platform reached earlier this broadcast")
	}
}

// The same holds across StopOutput/StartOutput (EB ladder off air, gate).
func TestOutputReachedThisBroadcastSurvivesStopStart(t *testing.T) {
	p, out, flaps := pipelineWithFakeOut(t)
	out.streamingForAnHour()

	p.StopOutput()
	p.StartOutput()
	p.outFlapping(true)

	if len(*flaps) != 1 || (*flaps)[0] {
		t.Fatalf("flapping reported %v, want [false]", *flaps)
	}
}

// A short-lived connection proves nothing: an invalid key is still caught.
func TestOutputNeverReachedStillGivesUp(t *testing.T) {
	p, _, flaps := pipelineWithFakeOut(t)

	p.BounceOutput()
	p.outFlapping(true)

	if len(*flaps) != 1 || !(*flaps)[0] {
		t.Fatalf("flapping reported %v, want [true]", *flaps)
	}
}

// A new broadcast starts from scratch: an invalid key must still be detected.
func TestOutputHistoryIsForgottenBetweenBroadcasts(t *testing.T) {
	p, out, flaps := pipelineWithFakeOut(t)
	out.streamingForAnHour()
	p.BounceOutput()

	p.ResetOutputHistory()
	p.outFlapping(true)

	if len(*flaps) != 1 || !(*flaps)[0] {
		t.Fatalf("flapping reported %v, want [true] after the history reset", *flaps)
	}
	if p.OutputAlive() {
		t.Fatal("OutputAlive must be false for a fresh broadcast that never connected")
	}
}
