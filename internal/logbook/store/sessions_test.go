package store

import (
	"context"
	"testing"
	"time"
)

func TestSessions(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	now := time.Now()
	if err := s.AddSession(ctx, "old", "me", "Moi", now.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := s.AddSession(ctx, "h", "me", "Moi", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		hash     string
		at       time.Time
		sub, who string
	}{{"h", now, "me", "Moi"}, {"h", now.Add(time.Hour), "", ""}, {"x", now, "", ""}, {"old", now.Add(-time.Hour), "", ""}} {
		sub, who, err := s.Session(ctx, c.hash, c.at)
		if err != nil || sub != c.sub || who != c.who {
			t.Errorf("Session(%s, %v) = %q %q %v", c.hash, c.at, sub, who, err)
		}
	}
	if err := s.DeleteSession(ctx, "h"); err != nil {
		t.Fatal(err)
	}
	if sub, _, _ := s.Session(ctx, "h", now); sub != "" {
		t.Error("session left after delete")
	}
}
