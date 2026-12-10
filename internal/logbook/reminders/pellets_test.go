package reminders

import (
	"context"
	"strings"
	"testing"

	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

func TestPelletAlertOncePerPurchase(t *testing.T) {
	rec, ctx := &recorder{}, context.Background()
	n := NewNotifier(openStore(t), rec, stove.French)
	check := func(days float64, purchase string, want int) {
		t.Helper()
		if err := n.CheckPellets(ctx, PelletStock{Bags: 8, DaysLeft: &days, Purchase: purchase}); err != nil {
			t.Fatal(err)
		}
		if got := len(rec.all()); got != want {
			t.Fatalf("%v days left: %d messages, want %d", days, got, want)
		}
	}
	check(14, "5", 0)
	check(13.9, "5", 1)
	check(6, "5", 1)  // same purchase: no second message
	check(16, "5", 1) // a small rebound does not re-arm
	check(13, "5", 1)
	check(60, "6", 1) // delivered
	check(12, "6", 2)
	check(30, "6", 2) // the count was wrong: re-armed
	check(10, "6", 3)
	m := rec.all()[0]
	if m.Priority != prioritySoon || !strings.Contains(m.Body, "8 sacs") || !strings.Contains(m.Body, "13 jours") {
		t.Errorf("message = %+v", m)
	}
}

func TestPelletAlertNeedsAKnownStock(t *testing.T) {
	rec := &recorder{}
	if err := NewNotifier(openStore(t), rec, stove.French).CheckPellets(context.Background(), PelletStock{}); err != nil || len(rec.all()) != 0 {
		t.Errorf("err %v, %d messages", err, len(rec.all()))
	}
	days := 1.0
	if err := NewNotifier(openStore(t), nil, stove.French).CheckPellets(context.Background(), PelletStock{DaysLeft: &days}); err != nil {
		t.Error(err)
	}
}
