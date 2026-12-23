// Package auth protects the logbook with an OpenID Connect login (Pocket ID or
// any other provider). Only the subjects listed in Settings.Allowed get in.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	// The __Host- prefix makes browsers refuse these cookies from another
	// subdomain or without HTTPS (localhost is accepted).
	sessionCookie = "__Host-session"
	flowCookie    = "__Host-login"
	sessionLife   = 30 * 24 * time.Hour
	flowLife      = 10 * time.Minute
	maxName       = 100 // runes

	// Paths below the logbook's base path.
	LoginPath    = "/login"
	startPath    = "/auth/oidc/login"
	CallbackPath = "/auth/oidc/callback"
	LogoutPath   = "/logout"
)

// Problems the login page explains.
const (
	ProblemExpired = "expired" // the login took too long or was replayed
	ProblemRefused = "refused" // the provider refused it
	ProblemDown    = "down"    // the provider does not answer
	ProblemFailed  = "failed"  // anything else: see the logs
)

// Sessions stores who is logged in, under a hash of the cookie.
type Sessions interface {
	AddSession(ctx context.Context, hash, subject, name string, expires time.Time) error
	// Session returns "" when there is no valid session.
	Session(ctx context.Context, hash string, now time.Time) (subject, name string, err error)
	DeleteSession(ctx context.Context, hash string) error
}

// Settings configures the login.
type Settings struct {
	Issuer, ClientID, ClientSecret, RedirectURL string
	// Allowed lists the subjects (user ids) who may enter. When it is empty
	// nobody can: the refusal page shows the id to add.
	Allowed []string
	// BasePath is the logbook's path prefix, "/" or "/x/".
	BasePath string
}

// LoginFunc renders the login page. problem is one of the Problem constants
// or "", denied the subject of a refused user, start the link that logs in.
type LoginFunc func(w http.ResponseWriter, r *http.Request, status int, problem, denied, start string)

// OIDC checks logins and sessions.
type OIDC struct {
	set      Settings
	base     string // BasePath without its trailing slash
	sessions Sessions
	now      func() time.Time

	mu       sync.Mutex
	provider *oidc.Provider
}

// New checks the settings. It does not contact the provider.
func New(set Settings, s Sessions, now func() time.Time) (*OIDC, error) {
	if set.Issuer == "" || set.ClientID == "" || set.ClientSecret == "" || set.RedirectURL == "" {
		return nil, errors.New("OIDC_ISSUER, OIDC_CLIENT_ID, OIDC_CLIENT_SECRET and OIDC_REDIRECT_URL must all be set")
	}
	if u, err := url.Parse(set.Issuer); err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
		return nil, errors.New("OIDC_ISSUER must be the provider's URL")
	}
	if set.BasePath == "" {
		set.BasePath = "/"
	}
	base := strings.TrimSuffix(set.BasePath, "/")
	if u, err := url.Parse(set.RedirectURL); err != nil || u.Path != base+CallbackPath ||
		u.Scheme != "https" && !(u.Scheme == "http" && u.Hostname() == "localhost") {
		return nil, fmt.Errorf("OIDC_REDIRECT_URL must be https://<host>%s%s", base, CallbackPath)
	}
	set.Issuer = strings.TrimRight(set.Issuer, "/")
	return &OIDC{set: set, base: base, sessions: s, now: now}, nil
}

// client bounds every call to the provider.
var client = &http.Client{Timeout: 10 * time.Second}

// discover contacts the provider at the first login, not at start: the
// logbook must record the stove's events even when the provider is down.
func (a *OIDC) discover() (*oidc.Provider, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.provider == nil {
		// Not the request's context: the provider keeps it to fetch new keys.
		p, err := oidc.NewProvider(oidc.ClientContext(context.Background(), client), a.set.Issuer)
		if err != nil {
			return nil, err
		}
		a.provider = p
	}
	return a.provider, nil
}

func (a *OIDC) oauth(p *oidc.Provider) *oauth2.Config {
	return &oauth2.Config{ClientID: a.set.ClientID, ClientSecret: a.set.ClientSecret, RedirectURL: a.set.RedirectURL,
		Endpoint: p.Endpoint(), Scopes: []string{oidc.ScopeOpenID, "profile", "email"}}
}

type userKey struct{}

// User returns the name of the logged-in user, or "".
func User(ctx context.Context) string {
	s, _ := ctx.Value(userKey{}).(string)
	return s
}

// Wrap lets only allowed, logged-in users reach next. Public paths (GET only)
// stay open; a path ending in "/" opens everything below it. Paths are those
// seen below the base path.
func (a *OIDC) Wrap(next http.Handler, login LoginFunc, public ...string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+LoginPath, func(w http.ResponseWriter, r *http.Request) {
		login(w, r, http.StatusOK, "", "", a.startLink(r.URL.Query().Get("next")))
	})
	mux.HandleFunc("GET "+startPath, func(w http.ResponseWriter, r *http.Request) { a.start(w, r, login) })
	mux.HandleFunc("GET "+CallbackPath, func(w http.ResponseWriter, r *http.Request) { a.callback(w, r, login) })
	mux.HandleFunc("POST "+LogoutPath, a.logout)
	for _, p := range public {
		mux.Handle("GET "+p, next)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		name, ok, err := a.allowed(r)
		if err != nil {
			slog.Error("session", "err", err)
			http.Error(w, "session store unavailable, see the logs", http.StatusInternalServerError)
			return
		}
		if ok {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, name)))
			return
		}
		a.toLogin(w, r)
	})
	return mux
}

// toLogin sends a visitor to the login page, to come back to where they were.
func (a *OIDC) toLogin(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("HX-Request") == "true" {
		// htmx would swap the login page into a fragment: send the whole page there.
		next := ""
		if u, err := url.Parse(r.Header.Get("HX-Current-URL")); err == nil {
			next = u.RequestURI()
		}
		w.Header().Set("HX-Redirect", a.loginLink(next))
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	next := ""
	if r.Method == http.MethodGet {
		next = a.base + r.URL.RequestURI()
	}
	http.Redirect(w, r, a.loginLink(next), http.StatusSeeOther)
}

// safeNext keeps next only when it is a page of the logbook.
func (a *OIDC) safeNext(next string) string {
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || strings.HasPrefix(next, "//") || strings.Contains(next, `\`) ||
		!strings.HasPrefix(u.Path, a.base+"/") {
		return ""
	}
	return next
}

func (a *OIDC) loginLink(next string) string {
	if next = a.safeNext(next); next != "" {
		return a.base + LoginPath + "?next=" + url.QueryEscape(next)
	}
	return a.base + LoginPath
}

func (a *OIDC) startLink(next string) string {
	if next = a.safeNext(next); next != "" {
		return a.base + startPath + "?next=" + url.QueryEscape(next)
	}
	return a.base + startPath
}

func (a *OIDC) allowed(r *http.Request) (string, bool, error) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return "", false, nil
	}
	sub, name, err := a.sessions.Session(r.Context(), hash(c.Value), a.now())
	// Checked at every request: removing someone from the list is immediate.
	return name, sub != "" && slices.Contains(a.set.Allowed, sub), err
}

func (a *OIDC) start(w http.ResponseWriter, r *http.Request, login LoginFunc) {
	p, err := a.discover()
	if err != nil {
		slog.Error("oidc discovery", "err", err)
		login(w, r, http.StatusBadGateway, ProblemDown, "", a.startLink(r.URL.Query().Get("next")))
		return
	}
	state, nonce, verifier := rand.Text(), rand.Text(), oauth2.GenerateVerifier()
	next := base64.RawURLEncoding.EncodeToString([]byte(a.safeNext(r.URL.Query().Get("next"))))
	setCookie(w, flowCookie, state+"."+nonce+"."+verifier+"."+next, flowLife)
	http.Redirect(w, r, a.oauth(p).AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), http.StatusSeeOther)
}

func (a *OIDC) callback(w http.ResponseWriter, r *http.Request, login LoginFunc) {
	c, err := r.Cookie(flowCookie)
	setCookie(w, flowCookie, "", -1)
	var flow []string
	if err == nil {
		flow = strings.Split(c.Value, ".")
	}
	q := r.URL.Query()
	retry := a.startLink("")
	if len(flow) != 4 || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(flow[0])) != 1 {
		login(w, r, http.StatusBadRequest, ProblemExpired, "", retry)
		return
	}
	next := a.base + "/"
	if b, err := base64.RawURLEncoding.DecodeString(flow[3]); err == nil && a.safeNext(string(b)) != "" {
		next = string(b)
	}
	retry = a.startLink(next)
	if e := q.Get("error"); e != "" {
		slog.Warn("oidc refused", "error", e)
		login(w, r, http.StatusForbidden, ProblemRefused, "", retry)
		return
	}
	sub, name, err := a.identity(r.Context(), q.Get("code"), flow[1], flow[2])
	if err != nil {
		slog.Error("oidc login", "err", err)
		login(w, r, http.StatusBadGateway, ProblemFailed, "", retry)
		return
	}
	if !slices.Contains(a.set.Allowed, sub) {
		slog.Warn("login refused: not in OIDC_ALLOWED_SUBS", "sub", sub)
		login(w, r, http.StatusForbidden, "", sub, retry)
		return
	}
	token := rand.Text() + rand.Text()
	if err := a.sessions.AddSession(r.Context(), hash(token), sub, name, a.now().Add(sessionLife)); err != nil {
		slog.Error("session", "err", err)
		login(w, r, http.StatusInternalServerError, ProblemFailed, "", retry)
		return
	}
	setCookie(w, sessionCookie, token, sessionLife)
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// identity exchanges the code and returns the user id and name from the
// verified ID token.
func (a *OIDC) identity(ctx context.Context, code, nonce, verifier string) (string, string, error) {
	p, err := a.discover()
	if err != nil {
		return "", "", err
	}
	ctx = oidc.ClientContext(ctx, client)
	tok, err := a.oauth(p).Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return "", "", err
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok {
		return "", "", errors.New("no id_token")
	}
	id, err := p.Verifier(&oidc.Config{ClientID: a.set.ClientID, Now: a.now}).Verify(ctx, raw)
	if err != nil {
		return "", "", err
	}
	if id.Subject == "" || subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(nonce)) != 1 {
		return "", "", errors.New("id_token: wrong nonce or no subject")
	}
	var claims struct {
		Name     string `json:"name"`
		Username string `json:"preferred_username"`
		Email    string `json:"email"`
	}
	if err := id.Claims(&claims); err != nil {
		return "", "", err
	}
	name := ""
	for _, n := range []string{claims.Name, claims.Username, claims.Email} {
		if n = strings.TrimSpace(n); n != "" {
			name = n
			break
		}
	}
	if rs := []rune(name); len(rs) > maxName {
		name = string(rs[:maxName])
	}
	return id.Subject, name, nil
}

func (a *OIDC) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if err := a.sessions.DeleteSession(r.Context(), hash(c.Value)); err != nil {
			slog.Error("logout", "err", err)
			http.Error(w, "logout failed, see the logs", http.StatusInternalServerError)
			return
		}
	}
	setCookie(w, sessionCookie, "", -1)
	http.Redirect(w, r, a.base+LoginPath, http.StatusSeeOther)
}

func hash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// setCookie deletes the cookie when life is negative. Lax, because the login
// comes back from another site.
func setCookie(w http.ResponseWriter, name, value string, life time.Duration) {
	age := int(life / time.Second)
	if life < 0 {
		age = -1
	}
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: age, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
}
