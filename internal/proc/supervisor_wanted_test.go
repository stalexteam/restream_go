package proc

import (
	"testing"
	"time"
)

// A launch tells whoever reads its output whether the supervisor still wants
// it: an EOF on a wanted launch means the process died on its own, an EOF on
// an unwanted one is just our own Stop.
func TestStartedReportsWhetherTheLaunchIsStillWanted(t *testing.T) {
	launched := make(chan *Started, 1)
	s := NewSupervisor("wanted", func() []string { return []string{"ffmpeg"} }, t.TempDir(), Options{
		OnStart: func(st *Started) { launched <- st },
	})
	s.spawn = func(spawnSpec) (child, error) { return newFakeChild(time.Hour, 7), nil }
	s.Start()

	var st *Started
	select {
	case st = <-launched:
	case <-time.After(5 * time.Second):
		t.Fatal("OnStart never fired")
	}
	if st.Wanted == nil || !st.Wanted() {
		t.Fatal("a running launch must report itself as wanted")
	}
	s.Stop(50 * time.Millisecond)
	if st.Wanted() {
		t.Fatal("a stopped launch must not report itself as wanted")
	}
}

// Stop followed by Start supersedes the old launch: it stays unwanted even
// though the supervisor as a whole is wanted again.
func TestStartedOfASupersededLaunchIsNotWanted(t *testing.T) {
	launched := make(chan *Started, 2)
	s := NewSupervisor("superseded", func() []string { return []string{"ffmpeg"} }, t.TempDir(), Options{
		OnStart: func(st *Started) { launched <- st },
	})
	s.spawn = func(spawnSpec) (child, error) { return newFakeChild(time.Hour, 8), nil }
	s.Start()

	var first *Started
	select {
	case first = <-launched:
	case <-time.After(5 * time.Second):
		t.Fatal("OnStart never fired")
	}
	s.Stop(50 * time.Millisecond)
	s.Start()
	defer s.Stop(50 * time.Millisecond)

	if first.Wanted == nil || first.Wanted() {
		t.Fatal("the launch before Stop/Start must not report itself as wanted")
	}
}
