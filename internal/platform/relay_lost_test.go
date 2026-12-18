package platform

import (
	"os"
	"testing"

	"restream_go/internal/wire/flv"
)

// relayEvents counts the stall/resume callbacks a pipeline raises.
type relayEvents struct{ stalled, resumed int }

func watchRelay(p *Pipeline) *relayEvents {
	ev := &relayEvents{}
	p.OnRelayStalled = func() { ev.stalled++ }
	p.OnRelayResumed = func() { ev.resumed++ }
	return ev
}

// runRelay feeds one relay run: the FLV prologue (a keyframe) when withData,
// then EOF. ReadRelay is synchronous, so callbacks have fired on return.
func runRelay(t *testing.T, p *Pipeline, withData bool, wanted func() bool) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("Pipe: %v", err)
	}
	defer r.Close()
	if withData {
		writeFLVPrologue(t, w)
		if err := flv.NewPipeOutput(w).WriteTag(flv.TagAudio, 10, audioTag); err != nil {
			t.Fatalf("WriteTag: %v", err)
		}
	}
	w.Close()
	p.ReadRelay(r, wanted)
}

func stillWanted() bool { return true }
func notWanted() bool   { return false }

// A relay run that delivered data and then ended while still wanted (ffmpeg
// died, MediaMTX went away) is a lost feed: the platform must be told, or it
// stays LIVE with nothing to send.
func TestRelayRunEndingOnItsOwnReportsAStall(t *testing.T) {
	p := testPipeline(t, plainSpec(), 0)
	ev := watchRelay(p)

	runRelay(t, p, true, stillWanted)

	if ev.stalled != 1 {
		t.Fatalf("stalled %d times, want 1", ev.stalled)
	}
}

// Our own Stop ends the run too; that is not a lost feed.
func TestRelayRunStoppedOnPurposeReportsNothing(t *testing.T) {
	p := testPipeline(t, plainSpec(), 0)
	ev := watchRelay(p)

	runRelay(t, p, true, notWanted)

	if ev.stalled != 0 {
		t.Fatalf("stalled %d times after a deliberate stop, want 0", ev.stalled)
	}
}

// A run that never delivered anything (ffmpeg could not connect yet) has not
// lost a feed: the start of a broadcast must not flip to the backup video.
func TestRelayRunEndingBeforeAnyDataReportsNothing(t *testing.T) {
	p := testPipeline(t, plainSpec(), 0)
	ev := watchRelay(p)

	runRelay(t, p, false, stillWanted)

	if ev.stalled != 0 {
		t.Fatalf("stalled %d times for a run with no data, want 0", ev.stalled)
	}
}

// The run that died cannot report the recovery, so the restarted run does:
// its first data after a lost run is a resume.
func TestRestartedRelayReportsTheResume(t *testing.T) {
	p := testPipeline(t, plainSpec(), 0)
	ev := watchRelay(p)

	runRelay(t, p, true, stillWanted)
	runRelay(t, p, true, notWanted)

	if ev.resumed != 1 {
		t.Fatalf("resumed %d times, want 1", ev.resumed)
	}
}

// Failed reconnect attempts after a lost run stay silent: one stall per loss.
func TestEmptyRunsAfterALostRunDoNotRepeatTheStall(t *testing.T) {
	p := testPipeline(t, plainSpec(), 0)
	ev := watchRelay(p)

	runRelay(t, p, true, stillWanted)
	runRelay(t, p, false, stillWanted)
	runRelay(t, p, false, stillWanted)

	if ev.stalled != 1 || ev.resumed != 0 {
		t.Fatalf("stalled %d / resumed %d, want 1 / 0", ev.stalled, ev.resumed)
	}
}

// StopRelay hands recovery to the hooks (source available -> resume with the
// End segment); a later run must not raise its own resume on top of that.
func TestStopRelayForgetsTheLostRun(t *testing.T) {
	p := testPipeline(t, plainSpec(), 0)
	ev := watchRelay(p)

	runRelay(t, p, true, stillWanted)
	p.StopRelay()
	runRelay(t, p, true, notWanted)

	if ev.resumed != 0 {
		t.Fatalf("resumed %d times after StopRelay, want 0", ev.resumed)
	}
}
