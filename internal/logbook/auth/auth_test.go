package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"golang.org/x/oauth2"
)

// pocket plays Pocket ID.
type pocket struct {
	*httptest.Server
	key       *rsa.PrivateKey
	challenge string
	claims    map[string]any
	signWith  *rsa.PrivateKey
}

func newPocket(t *testing.T) *pocket {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &pocket{key: k, signWith: k}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"issuer": p.URL, "authorization_endpoint": p.URL + "/authorize",
			"token_endpoint": p.URL + "/token", "jwks_uri": p.URL + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: k.Public(), KeyID: "1", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("code") != "good" || oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != p.challenge {
			http.Error(w, `{"error":"invalid_grant"}`, 400)
			return
		}
		s, _ := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: p.signWith, KeyID: "1"}}, nil)
		b, _ := json.Marshal(p.claims)
		o, _ := s.Sign(b)
		raw, _ := o.CompactSerialize()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"access_token": "a", "token_type": "Bearer", "id_token": raw})
	})
	p.Server = httptest.NewServer(mux)
	t.Cleanup(p.Close)
	return p
}

type memory map[string]string

func (m memory) AddSession(_ context.Context, h, sub, name string, exp time.Time) error {
	m[h] = sub + "|" + name + "|" + exp.Format(time.RFC3339)
	return nil
}

func (m memory) Session(_ context.Context, h string, now time.Time) (string, string, error) {
	f := strings.Split(m[h], "|")
	if len(f) != 3 {
		return "", "", nil
	}
	if t, _ := time.Parse(time.RFC3339, f[2]); !now.Before(t) {
		return "", "", nil
	}
	return f[0], f[1], nil
}

func (m memory) DeleteSession(_ context.Context, h string) error { delete(m, h); return nil }

type app struct {
	*OIDC
	h    http.Handler
	now  time.Time
	mem  memory
	base string
}

const host = "https://b.test"

func newApp(t *testing.T, issuer, base string) *app {
	t.Helper()
	x := &app{now: time.Now(), mem: memory{}, base: base}
	a, err := New(Settings{Issuer: issuer, ClientID: "me", ClientSecret: "s", RedirectURL: host + strings.TrimSuffix(base, "/") + CallbackPath,
		Allowed: []string{"owner"}, BasePath: base}, x.mem, func() time.Time { return x.now })
	if err != nil {
		t.Fatal(err)
	}
	x.OIDC = a
	login := func(w http.ResponseWriter, _ *http.Request, status int, problem, denied, start string) {
		w.WriteHeader(status)
		fmt.Fprintf(w, "LOGIN problem=%s denied=%s start=%s", problem, denied, start)
	}
	secret := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "SECRET "+User(r.Context())) })
	x.h = a.Wrap(secret, login, "/healthz", "/static/")
	if base != "/" {
		x.h = http.StripPrefix(strings.TrimSuffix(base, "/"), x.h)
	}
	return x
}

// path prefixes p with the base path.
func (x *app) path(p string) string { return strings.TrimSuffix(x.base, "/") + p }

func (x *app) do(method, path string, header map[string]string, cookies ...*http.Cookie) *http.Response {
	r := httptest.NewRequest(method, x.path(path), nil)
	for k, v := range header {
		r.Header.Set(k, v)
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	x.h.ServeHTTP(w, r)
	return w.Result()
}

func cookie(t *testing.T, r *http.Response, name string) *http.Cookie {
	t.Helper()
	for _, c := range r.Cookies() {
		if c.Name == name && c.MaxAge > 0 {
			if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
				t.Errorf("weak cookie %+v", c)
			}
			return c
		}
	}
	return nil
}

func body(r *http.Response) string { b, _ := io.ReadAll(r.Body); return string(b) }

// begin starts a login that should come back to next.
func (x *app) begin(t *testing.T, p *pocket, next string) (*http.Cookie, string) {
	t.Helper()
	r := x.do("GET", startPath+"?next="+url.QueryEscape(next), nil)
	u, err := url.Parse(r.Header.Get("Location"))
	if err != nil || r.StatusCode != 303 || !strings.HasPrefix(u.String(), p.URL+"/authorize") {
		t.Fatalf("%d %s %v", r.StatusCode, u, err)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("redirect_uri") != host+x.path(CallbackPath) || !strings.Contains(q.Get("scope"), "profile") {
		t.Fatalf("%v", q)
	}
	p.challenge = q.Get("code_challenge")
	p.claims = map[string]any{"iss": p.URL, "aud": "me", "sub": "owner", "nonce": q.Get("nonce"), "name": "Fabien",
		"iat": x.now.Unix(), "exp": x.now.Add(time.Hour).Unix()}
	return cookie(t, r, flowCookie), q.Get("state")
}

func TestLogin(t *testing.T) {
	for _, base := range []string{"/", "/logbook/"} {
		p := newPocket(t)
		x := newApp(t, p.URL, base)
		r := x.do("GET", "/parts/3?tab=x", nil)
		if r.StatusCode != 303 || r.Header.Get("Location") != x.path(LoginPath)+"?next="+url.QueryEscape(x.path("/parts/3?tab=x")) {
			t.Fatalf("%s: %d %q", base, r.StatusCode, r.Header.Get("Location"))
		}
		if r := x.do("POST", "/entries", nil); r.StatusCode != 303 || r.Header.Get("Location") != x.path(LoginPath) || strings.Contains(body(r), "SECRET") {
			t.Fatalf("POST without login: %d %q", r.StatusCode, r.Header.Get("Location"))
		}
		if b := body(x.do("POST", "/static/x", nil)); strings.HasPrefix(b, "SECRET") {
			t.Error("public path open to POST")
		}
		r = x.do("GET", LoginPath+"?next="+url.QueryEscape(x.path("/parts/3")), nil)
		if b := body(r); !strings.Contains(b, "start="+x.path(startPath)+"?next="+url.QueryEscape(x.path("/parts/3"))) {
			t.Errorf("login page: %s", b)
		}
		for _, open := range []string{"/healthz", "/static/style.css"} {
			if b := body(x.do("GET", open, nil)); !strings.HasPrefix(b, "SECRET") {
				t.Errorf("%s closed", open)
			}
		}

		flow, state := x.begin(t, p, x.path("/parts/3"))
		r = x.do("GET", CallbackPath+"?code=good&state="+state, nil, flow)
		s := cookie(t, r, sessionCookie)
		if r.StatusCode != 303 || s == nil || r.Header.Get("Location") != x.path("/parts/3") {
			t.Fatalf("%d %q %s", r.StatusCode, r.Header.Get("Location"), body(r))
		}
		if b := body(x.do("GET", "/", nil, s)); b != "SECRET Fabien" {
			t.Fatal(b)
		}
		if _, plain := x.mem[s.Value]; plain {
			t.Error("cookie stored in clear")
		}
		x.set.Allowed = nil
		if b := body(x.do("GET", "/", nil, s)); strings.HasPrefix(b, "SECRET") {
			t.Error("removed user still in")
		}
		x.set.Allowed = []string{"owner"}
		x.now = x.now.Add(sessionLife)
		if b := body(x.do("GET", "/", nil, s)); strings.HasPrefix(b, "SECRET") {
			t.Error("session never ends")
		}
		x.now = x.now.Add(-time.Hour)
		if r := x.do("POST", "/logout", nil, s); r.Header.Get("Location") != x.path(LoginPath) {
			t.Errorf("logout to %q", r.Header.Get("Location"))
		}
		if b := body(x.do("GET", "/", nil, s)); strings.HasPrefix(b, "SECRET") {
			t.Error("still in after logout")
		}
	}
}

func TestHtmxRequestGoesToLogin(t *testing.T) {
	x := newApp(t, "http://127.0.0.1:1", "/logbook/")
	r := x.do("GET", "/entries?type=note", map[string]string{"HX-Request": "true", "HX-Current-URL": host + "/logbook/pellets"})
	want := "/logbook" + LoginPath + "?next=" + url.QueryEscape("/logbook/pellets")
	if r.StatusCode != http.StatusUnauthorized || r.Header.Get("HX-Redirect") != want || strings.Contains(body(r), "SECRET") {
		t.Errorf("%d %q", r.StatusCode, r.Header.Get("HX-Redirect"))
	}
	r = x.do("GET", "/entries", map[string]string{"HX-Request": "true", "HX-Current-URL": "https://evil.test//evil.test"})
	if r.Header.Get("HX-Redirect") != "/logbook"+LoginPath {
		t.Errorf("foreign page kept: %q", r.Header.Get("HX-Redirect"))
	}
}

func TestNextStaysInTheLogbook(t *testing.T) {
	p := newPocket(t)
	x := newApp(t, p.URL, "/logbook/")
	for _, bad := range []string{"https://evil.test/logbook/", "//evil.test/logbook/", "/elsewhere", "/logbook\\..", "/logbookx", ""} {
		flow, state := x.begin(t, p, bad)
		r := x.do("GET", CallbackPath+"?code=good&state="+state, nil, flow)
		if loc := r.Header.Get("Location"); loc != "/logbook/" {
			t.Errorf("next %q: sent to %q", bad, loc)
		}
	}
}

func TestNextStaysOnTheSiteAtTheRoot(t *testing.T) {
	p := newPocket(t)
	x := newApp(t, p.URL, "/")
	for _, bad := range []string{"//evil.test/", "///evil.test/", "/\\evil.test/", "https://evil.test/"} {
		flow, state := x.begin(t, p, bad)
		if loc := x.do("GET", CallbackPath+"?code=good&state="+state, nil, flow).Header.Get("Location"); loc != "/" {
			t.Errorf("next %q: sent to %q", bad, loc)
		}
	}
}

func TestNameFallsBack(t *testing.T) {
	for want, claims := range map[string]map[string]any{
		"fab":                    {"preferred_username": "fab"},
		"f@x.test":               {"email": "f@x.test"},
		"":                       {},
		strings.Repeat("é", 100): {"name": strings.Repeat("é", 150)},
	} {
		p := newPocket(t)
		x := newApp(t, p.URL, "/")
		flow, state := x.begin(t, p, "/")
		delete(p.claims, "name")
		for k, v := range claims {
			p.claims[k] = v
		}
		s := cookie(t, x.do("GET", CallbackPath+"?code=good&state="+state, nil, flow), sessionCookie)
		if b := body(x.do("GET", "/", nil, s)); b != "SECRET "+want {
			t.Errorf("%v: %q", claims, b)
		}
	}
}

func TestRefused(t *testing.T) {
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	for name, tc := range map[string]struct {
		change func(x *app, p *pocket)
		query  string // added to the callback; default code=good
		drop   bool   // no flow cookie
		want   string
	}{
		"someone else":     {change: func(_ *app, p *pocket) { p.claims["sub"] = "stranger" }, want: "denied=stranger"},
		"wrong nonce":      {change: func(_ *app, p *pocket) { p.claims["nonce"] = "x" }, want: ProblemFailed},
		"other client":     {change: func(_ *app, p *pocket) { p.claims["aud"] = "other" }, want: ProblemFailed},
		"other issuer":     {change: func(_ *app, p *pocket) { p.claims["iss"] = "https://evil.test" }, want: ProblemFailed},
		"expired":          {change: func(x *app, p *pocket) { p.claims["exp"] = x.now.Add(-time.Hour).Unix() }, want: ProblemFailed},
		"forged signature": {change: func(_ *app, p *pocket) { p.signWith = other }, want: ProblemFailed},
		"wrong verifier":   {change: func(_ *app, p *pocket) { p.challenge = "x" }, want: ProblemFailed},
		"bad code":         {query: "code=bad", want: ProblemFailed},
		"provider refuses": {query: "error=access_denied", want: ProblemRefused},
		"wrong state":      {query: "code=good&state=x", want: ProblemExpired},
		"no flow cookie":   {drop: true, want: ProblemExpired},
	} {
		p := newPocket(t)
		x := newApp(t, p.URL, "/")
		flow, state := x.begin(t, p, "/")
		if tc.change != nil {
			tc.change(x, p)
		}
		if tc.query == "" {
			tc.query = "code=good"
		}
		if !strings.Contains(tc.query, "state=") {
			tc.query += "&state=" + state
		}
		var c []*http.Cookie
		if !tc.drop {
			c = append(c, flow)
		}
		r := x.do("GET", CallbackPath+"?"+tc.query, nil, c...)
		if b := body(r); r.StatusCode < 400 || cookie(t, r, sessionCookie) != nil || len(x.mem) != 0 || !strings.Contains(b, tc.want) {
			t.Errorf("%s: %d %s", name, r.StatusCode, b)
		}
	}
}

func TestProviderDownThenBack(t *testing.T) {
	x := newApp(t, "http://127.0.0.1:1", "/") // does not stop the program from starting
	if r := x.do("GET", startPath, nil); r.StatusCode != 502 || !strings.Contains(body(r), ProblemDown) {
		t.Errorf("%d", r.StatusCode)
	}
	p := newPocket(t)
	x.set.Issuer = p.URL
	x.begin(t, p, "/")
}

func TestSettings(t *testing.T) {
	ok := Settings{Issuer: "https://id.test", ClientID: "a", ClientSecret: "b", RedirectURL: "https://b.test/logbook" + CallbackPath, BasePath: "/logbook/"}
	for name, change := range map[string]func(*Settings){
		"no secret":     func(s *Settings) { s.ClientSecret = "" },
		"plain http":    func(s *Settings) { s.RedirectURL = "http://b.test/logbook" + CallbackPath },
		"wrong path":    func(s *Settings) { s.RedirectURL = "https://b.test/" },
		"outside base":  func(s *Settings) { s.RedirectURL = "https://b.test" + CallbackPath },
		"issuer as URL": func(s *Settings) { s.Issuer = "id.test" },
	} {
		s := ok
		change(&s)
		if _, err := New(s, nil, nil); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := New(ok, nil, nil); err != nil {
		t.Error(err)
	}
}
