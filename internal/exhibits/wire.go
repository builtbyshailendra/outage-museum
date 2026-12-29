package exhibits

import (
	"net"
	"sync"

	"github.com/builtbyshailendra/outage-museum/internal/world"
)

// wire is a TCP connection between two places that can be cut and joined again.
// While it's cut nothing arrives, and neither side is told, which is what a broken network looks like.
type wire struct {
	Port string
	mu   sync.Mutex
	cond *sync.Cond
	cut  bool
	// change may rewrite what comes back from the far side.
	change func([]byte) []byte
}

func newWire(w *world.World, target string) *wire {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	world.Must(err)
	x := &wire{change: func(b []byte) []byte { return b }}
	x.cond = sync.NewCond(&x.mu)
	_, x.Port, _ = net.SplitHostPort(l.Addr().String())
	w.Go(func() { <-w.Context().Done(); l.Close(); x.Cut(false) })
	go func() {
		for {
			near, err := l.Accept()
			if err != nil {
				return
			}
			far, err := net.Dial("tcp", target)
			if err != nil {
				near.Close()
				continue
			}
			go x.pass(far, near, nil)
			go x.pass(near, far, x.change)
		}
	}()
	return x
}

func (x *wire) pass(to, from net.Conn, change func([]byte) []byte) {
	defer to.Close()
	defer from.Close()
	buf := make([]byte, 32<<10)
	for {
		n, err := from.Read(buf)
		x.mu.Lock()
		for x.cut {
			x.cond.Wait()
		}
		x.mu.Unlock()
		b := buf[:n]
		if change != nil {
			b = change(b)
		}
		if _, werr := to.Write(b); err != nil || werr != nil {
			return
		}
	}
}

// Cut breaks the wire, or joins it again.
func (x *wire) Cut(yes bool) {
	x.mu.Lock()
	x.cut = yes
	x.mu.Unlock()
	x.cond.Broadcast()
}
