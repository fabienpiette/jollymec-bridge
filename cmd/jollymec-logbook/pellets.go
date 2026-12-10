package main

import (
	"context"
	"math"
	"strconv"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/fuel"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/reminders"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
)

// checkPellets notifies when the pellets left will not last two weeks.
func checkPellets(ctx context.Context, s *store.Store, n *reminders.Notifier, now time.Time, loc *time.Location) error {
	rep, err := fuel.Load(ctx, s, now, loc)
	if err != nil || rep.StockKg == nil {
		return err
	}
	ps, err := s.PelletPurchases(ctx)
	if err != nil {
		return err
	}
	st := reminders.PelletStock{Bags: int(math.Round(*rep.StockKg / rep.BagKg)), DaysLeft: rep.DaysLeft}
	if len(ps) > 0 {
		st.Purchase = strconv.FormatInt(ps[len(ps)-1].EntryID, 10)
	}
	return n.CheckPellets(ctx, st)
}
