package world

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestWait(t *testing.T) {
	const base, most = 100 * time.Millisecond, 1500 * time.Millisecond
	for n := 1; n < 50; n++ {
		if d := Wait(false, n, base, most); d != base {
			t.Fatalf("without backoff, attempt %d waits %v", n, d)
		}
		if d := Wait(true, n, base, most); d < base/2 || d > most+most/4 {
			t.Fatalf("with backoff, attempt %d waits %v", n, d)
		}
	}
	different := map[time.Duration]bool{}
	for range 20 {
		different[Wait(true, 5, base, most)] = true
	}
	if len(different) < 10 {
		t.Fatal("the waits aren't random, so everybody comes back together")
	}
}

func TestAllowed(t *testing.T) {
	for _, x := range []struct {
		n, total int
		share    float64
		ok       bool
	}{
		{1, 60, 0.1, true}, {6, 60, 0.1, true}, {7, 60, 0.1, false},
		{1, 4, 0.25, true}, {2, 4, 0.25, false},
		{1, 3, 0.1, true}, // one thing is always allowed, or nothing could ever change
		{3, 3, 0.34, false},
	} {
		if err := Allowed(x.n, x.total, x.share); (err == nil) != x.ok {
			t.Errorf("%d of %d with a limit of %v: %v", x.n, x.total, x.share, err)
		}
	}
}

func TestShedOver(t *testing.T) {
	release := make(chan struct{})
	var inside sync.WaitGroup
	inside.Add(2)
	h := ShedOver(true, 2, func(w http.ResponseWriter, _ *http.Request) { inside.Done(); <-release })
	for range 2 {
		go h(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	}
	inside.Wait()
	third := httptest.NewRecorder()
	h(third, httptest.NewRequest("GET", "/", nil)) // returns at once, or this test hangs
	if third.Code != http.StatusServiceUnavailable {
		t.Fatal("the third request got", third.Code)
	}
	close(release)
}

func TestFailed(t *testing.T) {
	r := Record{Good: []int{10, 5, 0}, Bad: []int{0, 5, 10}}
	if r.Failed() != 50 {
		t.Fatal(r.Failed())
	}
	if (Record{}).Failed() != 0 {
		t.Fatal("no requests, so none failed")
	}
}

// The undo runs once for each change, and not at all while things are fine.
func TestChanged(t *testing.T) {
	w := New(t.TempDir(), nil, AutoUndo)
	undone := make(chan struct{}, 10)
	w.Begin()
	w.Changed(func() { undone <- struct{}{} })
	for i := range 20 {
		w.Count(time.Duration(i)*50*time.Millisecond, true)
	}
	w.Until(900 * time.Millisecond)
	if len(undone) != 0 {
		t.Fatal("the change was undone although nothing failed")
	}
	for i := range 40 {
		w.Count(time.Second+time.Duration(i)*50*time.Millisecond, false)
	}
	w.Finish(2500 * time.Millisecond)
	if len(undone) != 1 {
		t.Fatal("the change was undone", len(undone), "times")
	}
}
