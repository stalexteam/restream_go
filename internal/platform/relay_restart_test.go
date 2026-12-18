package platform

import (
	"os"
	"testing"

	"restream_go/internal/wire/flv"
)

// feedRelayRun plays one whole relay run into the pipeline: a keyframe every
// second from 0 to lastMS, then EOF. Every run counts its media time from
// zero, exactly like a freshly started relay ffmpeg.
func feedRelayRun(t *testing.T, p *Pipeline, lastMS int64) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("Pipe: %v", err)
	}
	defer r.Close()
	go func() {
		defer w.Close()
		out := flv.NewPipeOutput(w)
		if err := out.WriteHeader(); err != nil {
			t.Errorf("WriteHeader: %v", err)
			return
		}
		for ts := int64(0); ts <= lastMS; ts += 1000 {
			if err := out.WriteTag(flv.TagVideo, ts, keyframeTag); err != nil {
				t.Errorf("WriteTag: %v", err)
				return
			}
		}
	}()
	p.ReadRelay(r, notWanted)
}

// The relay process restarts while the platform is live (MediaMTX dropped the
// reader, ffmpeg died). The new run starts its media time over; its tags must
// go out, not be discarded as older than what the previous run already sent.
func TestRestartedRelayRunIsNotDroppedAsStale(t *testing.T) {
	p := testPipeline(t, plainSpec(), 0)
	sink := &recSink{}
	p.Switcher.RegisterSink(sink)
	p.Switcher.SetActive("relay")

	feedRelayRun(t, p, 60000)
	before := sink.n()

	feedRelayRun(t, p, 3000)

	if got := sink.n() - before; got != 4 {
		t.Fatalf("the restarted run delivered %d tags to the output, want 4", got)
	}
}
