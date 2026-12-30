package exhibits

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/builtbyshailendra/outage-museum/internal/world"
)

var ripe2026 = Exhibit{
	ID: "ripe-2026", Company: "RIPE NCC", Title: "The certificate from the future", Date: "18 November 2026",
	Source: "https://labs.ripe.net/author/job/engineering-for-continuity-in-rpki-certification/",
	Unit:   failedRequests,
	Took:   "About 15 minutes",
	Happened: "Networks check who may announce which addresses with RPKI. At the top for Europe is one certificate from the RIPE NCC, and it is renewed now and then. " +
		"The new one was signed on an offline machine whose clock was ahead, so it was valid only from 14:25, and it was published at 14:10. " +
		"Validators that saw it threw away everything below it, not only the new certificate. For 15 minutes, routes that had been refused were accepted, and routers that take only checked routes lost good ones. " +
		"rpki-client kept the last certificate that was still valid, as RFC 10097 says, and wasn't affected.",
	Rebuilt: "A real certificate from Go's crypto/x509, signed on a clock that is three seconds fast, and a signed list of who owns four address blocks. " +
		"Three validators check it the way Go checks any certificate. Two of them drop everything when it fails, and one keeps the last good one. " +
		"Six routers check every route against a validator. Half of them take only checked routes. One network announces a part of somebody else's block.",
	Different: "Here half of the routers take only checked routes, and one announcement takes away a whole half block. The real damage was much smaller: " +
		"at most 85 address blocks disappeared, and only for networks that take only checked routes. Most of the thousands of refused routes that came back pointed to the right network anyway. " +
		"Validators look every half second here. Real ones look every 10 to 15 minutes, so some of them never saw the certificate. Routes are read from a list, not learned over BGP.",
	Places: map[world.Safeguard]string{
		world.TryFirst: "Before it publishes, the registry runs a validator against a copy of the repository with the new certificate, and publishes only if that validator still has its routes.",
		world.LastGood: "A validator that can't use the new certificate keeps the last one that is still valid. This is RFC 10097.",
		world.AutoUndo: "The registry puts the old certificate back as soon as requests fail.",
		world.Cap:      "A validator never removes more than a tenth of its routes at once.",
	},
	Why: map[world.Safeguard]string{
		world.AutoUndo: "The alarm needs 30% of requests to fail, and validators only see the old certificate again the next time they look.",
	},
	Nowhere: map[world.Safeguard]string{
		world.Staged:     "There is one certificate in one public place, and every validator in the world reads it. It can't be given to some of them first.",
		world.Fence:      "Nothing acted on old information. The certificate was too new, not too old.",
		world.ServeStale: "The repository didn't fail. It answered at once, with a certificate that wasn't valid yet. Keeping the last good certificate is a different safeguard.",
	},
	Run: runRipe2026,
}

// Who owns what. Every block has a signed record: these four networks may announce these blocks, and nothing smaller.
var (
	owners   = []string{"10.1.0.0/16 16 64500", "10.2.0.0/16 16 64501", "10.3.0.0/16 16 64502", "10.4.0.0/16 16 64503"}
	announce = []string{"10.1.0.0/16 64500", "10.2.0.0/16 64501", "10.3.0.0/16 64502", "10.4.0.0/16 64503",
		"10.1.128.0/17 64666"} // somebody else's half of 10.1: refused while the records are there
)

const (
	clockAhead = 3 * time.Second // the signing machine's clock. At the RIPE NCC it was 15 minutes.
	lookEvery  = 500 * time.Millisecond
)

func init() {
	// The repository is where validators fetch the certificate and the signed records.
	world.Roles["rpki-repository"] = func(self world.Self) {
		var mu sync.Mutex
		files := map[string][]byte{}
		mux := http.NewServeMux()
		mux.HandleFunc("GET /ok", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
		mux.HandleFunc("GET /{file}", func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			b, ok := files[r.PathValue("file")]
			mu.Unlock()
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Write(b)
		})
		mux.HandleFunc("PUT /{file}", func(_ http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			files[r.PathValue("file")] = b
			mu.Unlock()
		})
		self.Serve(mux)
	}

	// A validator: args are the repository and the trust anchor's public key, as a validator's TAL file has it,
	// and "drop" or "keep" for what it does when the certificate doesn't check out.
	world.Roles["rpki-validator"] = func(self world.Self) {
		repo, tal, mode := self.Args[0], self.Args[1], self.Args[2]
		keep := mode == "keep" || self.Has(world.LastGood)
		var mu sync.Mutex
		var good *x509.Certificate // the last certificate that checked out
		var records []string
		have := false
		mux := http.NewServeMux()
		mux.HandleFunc("GET /ok", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
		mux.HandleFunc("GET /records", func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			if !have {
				http.Error(w, "not validated yet", http.StatusServiceUnavailable)
				return
			}
			fmt.Fprint(w, strings.Join(records, "\n"))
		})
		go func() {
			for ; ; time.Sleep(lookEvery) {
				cert, err := fetchAnchor(repo, tal)
				mu.Lock()
				switch {
				case err == nil:
					good = cert
				case keep && good != nil && checkTime(good) == nil:
					fmt.Fprintf(os.Stderr, "%s: %v; keeping the certificate from %s\n", self.Name, err, good.NotBefore.Format(time.TimeOnly))
					cert = good
				default:
					fmt.Fprintf(os.Stderr, "%s: %v; nothing below this trust anchor can be trusted\n", self.Name, err)
					cert = nil
				}
				var next []string
				if cert != nil {
					next, err = fetchRecords(repo, cert)
					if err != nil {
						fmt.Fprintf(os.Stderr, "%s: %v\n", self.Name, err)
						next = nil
					}
				}
				if self.Has(world.Cap) && have {
					gone := 0
					for _, r := range records {
						if !slices.Contains(next, r) {
							gone++
						}
					}
					if err := world.Allowed(gone, len(records), 0.1); err != nil && gone > 0 {
						fmt.Fprintf(os.Stderr, "%s: removing %d records %v, so the old ones stay\n", self.Name, gone, err)
						next = records
					}
				}
				records, have = next, true
				mu.Unlock()
			}
		}()
		self.Serve(mux)
	}

	// A router: args are its validator, "strict" if it only takes checked routes, and the networks' address.
	world.Roles["rpki-router"] = func(self world.Self) {
		validator, strict, networks := self.Args[0], self.Args[1] == "strict", self.Args[2]
		var mu sync.Mutex
		var table []route
		ready := false
		mux := http.NewServeMux()
		mux.HandleFunc("GET /ok", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
		mux.HandleFunc("GET /ready", func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			if !ready {
				http.Error(w, "no routes yet", http.StatusServiceUnavailable)
			}
		})
		mux.HandleFunc("GET /to/{addr}", func(w http.ResponseWriter, r *http.Request) {
			addr, err := netip.ParseAddr(r.PathValue("addr"))
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			best := -1
			for i, rt := range table {
				if rt.prefix.Contains(addr) && (best < 0 || rt.prefix.Bits() > table[best].prefix.Bits()) {
					best = i
				}
			}
			var origin int
			if best >= 0 {
				origin = table[best].origin
			}
			mu.Unlock()
			if best < 0 {
				http.Error(w, "no route to "+addr.String(), http.StatusBadGateway)
				return
			}
			b, err := world.Get(r.Context(), fmt.Sprintf("%s/as/%d/%s", networks, origin, addr))
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			fmt.Fprint(w, b)
		})
		go func() {
			for ; ; time.Sleep(200 * time.Millisecond) {
				body, err := world.Quick("GET", validator+"/records", "")
				if err != nil {
					continue
				}
				var vrps []record
				for _, l := range strings.Split(body, "\n") {
					if v, err := parseRecord(l); err == nil {
						vrps = append(vrps, v)
					}
				}
				var next []route
				for _, a := range announce {
					rt := parseRoute(a)
					if s := originState(rt, vrps); s == "valid" || (s == "not found" && !strict) {
						next = append(next, rt)
					}
				}
				mu.Lock()
				table, ready = next, true
				mu.Unlock()
			}
		}()
		self.Serve(mux)
	}

	// The networks themselves, each saying who it is.
	world.Roles["rpki-networks"] = func(self world.Self) {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /ok", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
		mux.HandleFunc("GET /as/{n}/{addr}", func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, "AS%s", r.PathValue("n"))
		})
		self.Serve(mux)
	}
}

// ---- the real checks ----

func checkTime(c *x509.Certificate) error {
	pool := x509.NewCertPool()
	pool.AddCert(c)
	_, err := c.Verify(x509.VerifyOptions{Roots: pool, CurrentTime: time.Now()})
	return err
}

// fetchAnchor gets the trust anchor's certificate and checks it like a validator: the key must be the one in the TAL,
// it must be signed by that key, and it must be valid now.
func fetchAnchor(repo, tal string) (*x509.Certificate, error) {
	b, err := world.Quick("GET", repo+"/ta.cer", "")
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate([]byte(b))
	if err != nil {
		return nil, err
	}
	key, err := x509.MarshalPKIXPublicKey(cert.PublicKey)
	if err != nil || base64.StdEncoding.EncodeToString(key) != tal {
		return nil, fmt.Errorf("the certificate's key isn't the one in the TAL")
	}
	if err := cert.CheckSignatureFrom(cert); err != nil {
		return nil, err
	}
	return cert, checkTime(cert)
}

// fetchRecords gets the list of who owns what and checks its signature with the certificate's key.
func fetchRecords(repo string, cert *x509.Certificate) ([]string, error) {
	list, err := world.Quick("GET", repo+"/records", "")
	if err != nil {
		return nil, err
	}
	sig, err := world.Quick("GET", repo+"/records.sig", "")
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(list))
	if !ecdsa.VerifyASN1(cert.PublicKey.(*ecdsa.PublicKey), sum[:], []byte(sig)) {
		return nil, fmt.Errorf("the records' signature doesn't match")
	}
	return strings.Split(list, "\n"), nil
}

type record struct {
	prefix netip.Prefix
	max    int
	origin int
}

type route struct {
	prefix netip.Prefix
	origin int
}

func parseRecord(s string) (record, error) {
	f := strings.Fields(s)
	if len(f) != 3 {
		return record{}, fmt.Errorf("not a record: %q", s)
	}
	p, err := netip.ParsePrefix(f[0])
	if err != nil {
		return record{}, err
	}
	m, _ := strconv.Atoi(f[1])
	o, _ := strconv.Atoi(f[2])
	return record{p, m, o}, nil
}

func parseRoute(s string) route {
	f := strings.Fields(s)
	o, _ := strconv.Atoi(f[1])
	return route{netip.MustParsePrefix(f[0]), o}
}

// originState is route origin validation as RFC 6811 has it.
func originState(rt route, vrps []record) string {
	covered := false
	for _, v := range vrps {
		if v.prefix.Bits() <= rt.prefix.Bits() && v.prefix.Contains(rt.prefix.Addr()) {
			covered = true
			if v.origin == rt.origin && rt.prefix.Bits() <= v.max {
				return "valid"
			}
		}
	}
	if covered {
		return "invalid"
	}
	return "not found"
}

// ---- the run ----

// registry is the RIPE NCC: it holds the key and signs.
type registry struct {
	key       *ecdsa.PrivateKey
	tal       string
	old, next []byte
}

func newRegistry() *registry {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	pub, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	g := &registry{key: key, tal: base64.StdEncoding.EncodeToString(pub)}
	now := time.Now()
	g.old = g.sign(300, now.Add(-time.Hour), now.Add(time.Hour))
	return g
}

func (g *registry) sign(serial int64, from, to time.Time) []byte {
	t := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "ripe-ncc-ta"},
		NotBefore: from, NotAfter: to, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	der, err := x509.CreateCertificate(rand.Reader, t, t, &g.key.PublicKey, g.key)
	if err != nil {
		panic(err)
	}
	return der
}

func (g *registry) publish(repo string, cert []byte) error {
	list := strings.Join(owners, "\n")
	sum := sha256.Sum256([]byte(list))
	sig, _ := ecdsa.SignASN1(rand.Reader, g.key, sum[:])
	for file, b := range map[string][]byte{"records": []byte(list), "records.sig": sig, "ta.cer": cert} {
		req, _ := http.NewRequest("PUT", repo+"/"+file, bytes.NewReader(b))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		resp.Body.Close()
	}
	return nil
}

func (g *registry) validator(w *world.World, name, repo, mode string) *world.Proc {
	v := w.Start("rpki-validator", name, repo, g.tal, mode)
	v.Ready()
	return v
}

// count is how many records a validator has, or -1.
func count(v *world.Proc) int {
	b, err := world.Quick("GET", v.URL+"/records", "")
	if err != nil {
		return -1
	}
	return len(strings.Fields(b)) / 3
}

func runRipe2026(w *world.World) world.Record {
	g := newRegistry()
	repo := w.Start("rpki-repository", "repository")
	repo.Ready()
	g.publish(repo.URL, g.old)
	nets := w.Start("rpki-networks", "networks")
	nets.Ready()
	validators := []*world.Proc{g.validator(w, "validator-1", repo.URL, "drop"), g.validator(w, "validator-2", repo.URL, "drop"),
		g.validator(w, "validator-3", repo.URL, "keep")}
	var routers []*world.Proc
	for i := range 6 {
		strict := "loose"
		if i%2 == 1 {
			strict = "strict"
		}
		r := w.Start("rpki-router", fmt.Sprintf("router-%d", i+1), validators[i/2].URL, strict, nets.URL)
		r.Ready()
		routers = append(routers, r)
	}
	for _, r := range routers {
		for _, err := world.Quick("GET", r.URL+"/ready", ""); err != nil; _, err = world.Quick("GET", r.URL+"/ready", "") {
			time.Sleep(50 * time.Millisecond)
		}
	}
	w.Begin()
	w.Load(120, func(ctx context.Context, i int) error {
		block, host := 1+(i/6)%4, (i/24)*37%256
		b, err := world.Get(ctx, fmt.Sprintf("%s/to/10.%d.%d.9", routers[i%6].URL, block, host))
		if err == nil && b != fmt.Sprintf("AS6450%d", block-1) {
			return fmt.Errorf("reached %s, not the owner", b)
		}
		return err
	})

	w.Until(1 * sec)
	// The real certificate was valid from 14:25:43 and entered publication at 14:10:02.
	signed := time.Now().Add(clockAhead)
	g.next = g.sign(301, signed, signed.Add(90*24*time.Hour))
	w.Note("a new certificate is published. The clock that signed it is %s fast, so it's valid only from %.1fs", clockAhead, (w.Now() + clockAhead).Seconds())
	w.Go(func() {
		if w.Has(world.TryFirst) {
			spare := w.Start("rpki-repository", "a-copy")
			spare.Ready()
			g.publish(spare.URL, g.next)
			check := g.validator(w, "validator-on-the-copy", spare.URL, "drop")
			for {
				time.Sleep(lookEvery + 200*ms)
				if count(check) == len(owners) {
					break
				}
				w.Note("safeguard: on the copy the validator has %d of %d records, so the certificate isn't published yet", max(0, count(check)), len(owners))
				select {
				case <-w.Context().Done():
					return
				case <-time.After(lookEvery):
				}
			}
			w.Note("safeguard: on the copy all records check out, so the certificate is published")
			check.Stop()
		}
		g.publish(repo.URL, g.next)
	})
	w.Changed(func() { g.publish(repo.URL, g.old) })

	w.Until(1*sec + clockAhead)
	w.Note("the new certificate becomes valid, and validators take it the next time they look")
	return w.Finish(7 * sec)
}
