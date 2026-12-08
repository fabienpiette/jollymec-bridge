package web

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"sync"
	"time"
)

// onceGuard makes a form save at most once per nonce. Plain POST forms are
// easy to send twice (double click, back and resubmit): the second request
// waits for the first and is redirected to the same result.
type onceGuard struct {
	mu sync.Mutex
	m  map[string]*onceEntry
}

type onceEntry struct {
	at   time.Time
	loc  string
	done chan struct{}
}

var submitted = &onceGuard{m: map[string]*onceEntry{}}

func newNonce() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}

// begin claims nonce. first is true for the first request; later requests
// get the first one's redirect target, or "" if it did not save.
func (g *onceGuard) begin(nonce string) (first bool, loc string) {
	if !holdTokenRe.MatchString(nonce) {
		return true, "" // no or bad nonce: unguarded
	}
	g.mu.Lock()
	for k, e := range g.m {
		if time.Since(e.at) > time.Hour {
			delete(g.m, k)
		}
	}
	e, ok := g.m[nonce]
	if !ok {
		g.m[nonce] = &onceEntry{at: time.Now(), done: make(chan struct{})}
		g.mu.Unlock()
		return true, ""
	}
	g.mu.Unlock()
	select {
	case <-e.done:
	case <-time.After(15 * time.Second):
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return false, e.loc
}

// end records the outcome of a claimed nonce: loc "" means nothing was saved
// and the nonce may be used again.
func (g *onceGuard) end(nonce, loc string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	e, ok := g.m[nonce]
	if !ok || e.loc != "" {
		return
	}
	e.loc = loc
	close(e.done)
	if loc == "" {
		delete(g.m, nonce)
	}
}

// guardOnce runs save once per form nonce. save returns the redirect target
// on success, "" when it wrote its own response.
func guardOnce(w http.ResponseWriter, r *http.Request, nonce string, save func() string) {
	first, loc := submitted.begin(nonce)
	if !first && loc != "" {
		http.Redirect(w, r, loc, http.StatusSeeOther)
		return
	}
	loc = ""
	defer func() { submitted.end(nonce, loc) }()
	if loc = save(); loc != "" {
		http.Redirect(w, r, loc, http.StatusSeeOther)
	}
}
