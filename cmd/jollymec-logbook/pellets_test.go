package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/reminders"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/notify"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

type sent []notify.Message

func (s *sent) Notify(m notify.Message) { *s = append(*s, m) }

func TestCheckPelletsFromTheStore(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var msgs sent
	n := reminders.NewNotifier(s, &msgs, stove.French)
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.Local)
	if err := checkPellets(ctx, s, n, now, time.Local); err != nil || len(msgs) != 0 {
		t.Fatalf("empty logbook: %v, %d messages", err, len(msgs))
	}
	for i := range 20 {
		if err := s.AddDayStats(ctx, now.AddDate(0, 0, -i).Format(time.DateOnly), 10, 15); err != nil {
			t.Fatal(err)
		}
	}
	// 20 bags ten days ago at a bag a day: 10 left.
	if err := s.SetPelletCount(ctx, store.PelletCount{Day: "2026-12-20", Bags: 20, BagKg: 15}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := checkPellets(ctx, s, n, now, time.Local); err != nil {
			t.Fatal(err)
		}
	}
	if len(msgs) != 1 || !strings.Contains(msgs[0].Body, "10 sacs") || !strings.Contains(msgs[0].Body, "10 jours") {
		t.Fatalf("messages = %+v", msgs)
	}
}
