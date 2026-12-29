package names

import (
	"context"
	"net"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func TestLookup(t *testing.T) {
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var list atomic.Pointer[[]string]
	list.Store(&[]string{"127.0.0.11", "127.0.0.12"})
	go Serve(c, func() []string { return *list.Load() })
	ask := func() ([]string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
		defer cancel()
		return Lookup(ctx, c.LocalAddr().String(), "database.example.")
	}

	got, err := ask()
	slices.Sort(got)
	if err != nil || !slices.Equal(got, []string{"127.0.0.11", "127.0.0.12"}) {
		t.Fatalf("got %v, %v", got, err)
	}
	list.Store(&[]string{}) // the name exists, but there's nothing behind it
	if got, err := ask(); err == nil {
		t.Fatalf("an empty address gave %v", got)
	}
	c.Close() // nobody answers
	if got, err := ask(); err == nil {
		t.Fatalf("a closed server gave %v", got)
	}
}

// Broken packets must not stop the server.
func TestServeSurvivesNonsense(t *testing.T) {
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	go Serve(c, func() []string { return []string{"127.0.0.1"} })
	out, err := net.Dial("udp", c.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	for _, b := range [][]byte{{}, {1}, make([]byte, 12), append(make([]byte, 12), 63, 1, 2, 3, 4, 5), append(make([]byte, 12), 255, 255, 255, 255, 255)} {
		out.Write(b)
	}
	if _, err := Lookup(context.Background(), c.LocalAddr().String(), "still.here."); err != nil {
		t.Fatal(err)
	}
}
