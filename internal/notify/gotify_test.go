package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGotifySend(t *testing.T) {
	var got struct {
		method, path, key string
		body              map[string]any
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.method, got.path, got.key = r.Method, r.URL.Path, r.Header.Get("X-Gotify-Key")
		_ = json.NewDecoder(r.Body).Decode(&got.body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	g := &Gotify{URL: srv.URL, Token: "tok"}
	if err := g.Send(context.Background(), Message{Title: "T", Body: "B", Priority: 8}); err != nil {
		t.Fatal(err)
	}
	if got.method != http.MethodPost || got.path != "/message" || got.key != "tok" {
		t.Fatalf("request %s %s key=%q", got.method, got.path, got.key)
	}
	if got.body["title"] != "T" || got.body["message"] != "B" || got.body["priority"] != 8.0 {
		t.Fatalf("body %v", got.body)
	}
}

func TestGotifyURLPathAndNoTokenLeak(t *testing.T) {
	var path, rawQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, rawQuery = r.URL.Path, r.URL.RawQuery
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	g := &Gotify{URL: srv.URL + "/gotify/", Token: "tok"}
	err := g.Send(context.Background(), Message{Title: "T"})
	if path != "/gotify/message" {
		t.Fatalf("path %q", path)
	}
	if strings.Contains(rawQuery, "tok") {
		t.Fatal("token sent in the URL")
	}
	if err == nil || strings.Contains(err.Error(), "tok") {
		t.Fatalf("err = %v (must exist and not contain the token)", err)
	}
}
