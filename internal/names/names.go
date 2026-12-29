// Package names is a very small DNS server and client: enough to answer "what is the address of this name"
// with real packets, so that a name can really stop resolving.
package names

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"time"
)

// Serve answers A questions on a UDP socket until it is closed. lookup returns the addresses for any name.
func Serve(c net.PacketConn, lookup func() []string) error {
	buf := make([]byte, 512)
	for {
		n, from, err := c.ReadFrom(buf)
		if err != nil {
			return err
		}
		if n < 17 {
			continue
		}
		end := 12 // the header, then the name: length-prefixed labels, a zero, then type and class
		for end < n && buf[end] != 0 {
			end += int(buf[end]) + 1
		}
		if end += 5; end > n {
			continue
		}
		var ips []string
		if binary.BigEndian.Uint16(buf[end-4:]) == 1 {
			ips = lookup()
		}
		out := append([]byte{}, buf[:end]...)
		out[2], out[3] = 0x84, 0 // an answer, from the owner of the name, no error
		binary.BigEndian.PutUint16(out[6:], uint16(len(ips)))
		binary.BigEndian.PutUint32(out[8:], 0)
		for _, ip := range ips {
			out = append(out, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 0, 0, 4) // same name, type A, keep for 0 seconds, 4 bytes
			out = append(out, net.ParseIP(ip).To4()...)
		}
		c.WriteTo(out, from)
	}
}

// Lookup asks one DNS server for a name, with Go's normal resolver.
func Lookup(ctx context.Context, server, name string) ([]string, error) {
	r := net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 150 * time.Millisecond}).DialContext(ctx, "udp", server)
	}}
	ips, err := r.LookupIP(ctx, "ip4", name)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(ips))
	for i, ip := range ips {
		out[i] = ip.String()
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s has no address", name)
	}
	return out, nil
}
