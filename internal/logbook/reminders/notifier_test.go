package reminders

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/notify"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

type recorder struct {
	mu   sync.Mutex
	msgs []notify.Message
}

func (r *recorder) Notify(m notify.Message) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.msgs = append(r.msgs, m)
}

func (r *recorder) all() []notify.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]notify.Message(nil), r.msgs...)
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func status(task store.Task, st State) []Status { return []Status{{Task: task, State: st}} }

func TestNotifierOncePerStatePerCycle(t *testing.T) {
	s, ctx, rec := openStore(t), context.Background(), &recorder{}
	n := NewNotifier(s, rec, stove.English)
	task := store.Task{ID: 7, Name: "Ordinary service", EveryHours: fptr(100), WarnRatio: 0.1, Enabled: true}

	for i := 0; i < 3; i++ {
		if err := n.Check(ctx, status(task, Soon)); err != nil {
			t.Fatal(err)
		}
	}
	msgs := rec.all()
	if len(msgs) != 1 {
		t.Fatalf("after 3x soon: %d messages, want 1", len(msgs))
	}
	if msgs[0].Priority != 4 || !strings.Contains(msgs[0].Title, "Ordinary service") {
		t.Errorf("soon message = %+v", msgs[0])
	}

	for i := 0; i < 2; i++ {
		if err := n.Check(ctx, status(task, Due)); err != nil {
			t.Fatal(err)
		}
	}
	msgs = rec.all()
	if len(msgs) != 2 {
		t.Fatalf("after due: %d messages, want 2", len(msgs))
	}
	if msgs[1].Priority != 6 || !strings.Contains(msgs[1].Title, "Ordinary service") || msgs[1].Title == msgs[0].Title {
		t.Errorf("due message = %+v", msgs[1])
	}

	// Going back to soon within the same cycle does not resend.
	if err := n.Check(ctx, status(task, Soon)); err != nil {
		t.Fatal(err)
	}
	if got := len(rec.all()); got != 2 {
		t.Fatalf("soon after due: %d messages, want 2", got)
	}

	// Marking the task done starts a new cycle.
	done := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	task.LastDoneAt = &done
	if err := n.Check(ctx, status(task, OK)); err != nil {
		t.Fatal(err)
	}
	if err := n.Check(ctx, status(task, Soon)); err != nil {
		t.Fatal(err)
	}
	if got := len(rec.all()); got != 3 {
		t.Fatalf("new cycle soon: %d messages, want 3", got)
	}
}

func TestNotifierOKToDueSendsOnlyDue(t *testing.T) {
	s, ctx, rec := openStore(t), context.Background(), &recorder{}
	n := NewNotifier(s, rec, stove.French)
	task := store.Task{ID: 3, Name: "Ramonage", SeasonDeadline: "10-01", WarnRatio: 0.1, Enabled: true}
	if err := n.Check(ctx, status(task, Due)); err != nil {
		t.Fatal(err)
	}
	if err := n.Check(ctx, status(task, Soon)); err != nil {
		t.Fatal(err)
	}
	msgs := rec.all()
	if len(msgs) != 1 || msgs[0].Priority != 6 {
		t.Fatalf("messages = %+v, want one due", msgs)
	}
}

func TestNotifierSkipsOKAndDisabled(t *testing.T) {
	s, ctx, rec := openStore(t), context.Background(), &recorder{}
	n := NewNotifier(s, rec, stove.English)
	off := store.Task{ID: 1, Name: "Off", EveryHours: fptr(100), WarnRatio: 0.1}
	ok := store.Task{ID: 2, Name: "Fine", EveryHours: fptr(100), WarnRatio: 0.1, Enabled: true}
	if err := n.Check(ctx, []Status{{Task: off, State: Due}, {Task: ok, State: OK}}); err != nil {
		t.Fatal(err)
	}
	if got := rec.all(); len(got) != 0 {
		t.Fatalf("messages = %+v, want none", got)
	}
}

func TestNotifierNilSenderNoop(t *testing.T) {
	s, ctx := openStore(t), context.Background()
	n := NewNotifier(s, nil, stove.English)
	task := store.Task{ID: 9, Name: "X", EveryHours: fptr(100), WarnRatio: 0.1, Enabled: true}
	if err := n.Check(ctx, status(task, Due)); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.GetKV(ctx, "remind:9:never"); err != nil || ok {
		t.Fatalf("nil sender wrote kv (ok=%v err=%v)", ok, err)
	}
}

func TestNotifierSurvivesRestart(t *testing.T) {
	dir, ctx := t.TempDir(), context.Background()
	task := store.Task{ID: 4, Name: "Gasket", EveryDays: iptr(30), WarnRatio: 0.1, Enabled: true}

	s1, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	rec1 := &recorder{}
	if err := NewNotifier(s1, rec1, stove.English).Check(ctx, status(task, Soon)); err != nil {
		t.Fatal(err)
	}
	s1.Close()
	if len(rec1.all()) != 1 {
		t.Fatalf("first run: %d messages, want 1", len(rec1.all()))
	}

	s2, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	rec2 := &recorder{}
	if err := NewNotifier(s2, rec2, stove.English).Check(ctx, status(task, Soon)); err != nil {
		t.Fatal(err)
	}
	if got := rec2.all(); len(got) != 0 {
		t.Fatalf("after restart: %+v, want none", got)
	}
}

// failingKV fails SetKV for one key and stores everything else in memory.
type failingKV struct {
	failKey string
	m       map[string]string
}

func (f *failingKV) GetKV(_ context.Context, k string) (string, bool, error) {
	v, ok := f.m[k]
	return v, ok, nil
}

func (f *failingKV) SetKV(_ context.Context, k, v string) error {
	if k == f.failKey {
		return errors.New("disk full")
	}
	f.m[k] = v
	return nil
}

func (f *failingKV) Stock(context.Context, int64) (int, error) { return 0, nil }

func TestNotifierContinuesAfterError(t *testing.T) {
	ctx, rec := context.Background(), &recorder{}
	kv := &failingKV{failKey: "remind:1:never", m: map[string]string{}}
	n := &Notifier{kv: kv, sender: rec, lang: stove.English}
	a := store.Task{ID: 1, Name: "A", EveryHours: fptr(100), WarnRatio: 0.1, Enabled: true}
	b := store.Task{ID: 2, Name: "B", EveryHours: fptr(100), WarnRatio: 0.1, Enabled: true}
	err := n.Check(ctx, []Status{{Task: a, State: Due}, {Task: b, State: Due}})
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v, want the kv failure", err)
	}
	msgs := rec.all()
	if len(msgs) != 1 || !strings.Contains(msgs[0].Title, "B") {
		t.Fatalf("messages = %+v, want only B's", msgs)
	}
	if kv.m["remind:2:never"] != "due" {
		t.Errorf("B not recorded: %v", kv.m)
	}
}

func TestReminderBodyMentionsStock(t *testing.T) {
	s, ctx, rec := openStore(t), context.Background(), &recorder{}
	part, err := s.AddPart(ctx, store.Part{Name: "Joint de porte"})
	if err != nil {
		t.Fatal(err)
	}
	n := NewNotifier(s, rec, stove.French)
	task := store.Task{ID: 3, Name: "Changer le joint", EveryHours: fptr(100), WarnRatio: 0.1, Enabled: true, PartID: &part}
	if err := n.Check(ctx, status(task, Soon)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreatePurchase(ctx, store.NewPurchase{At: time.Now(), Title: "x", Supplier: "S", Source: "manual",
		Lines: []store.NewPurchaseLine{{PartID: &part, Quantity: 1, UnitCents: 1800}}}); err != nil {
		t.Fatal(err)
	}
	if err := n.Check(ctx, status(task, Due)); err != nil {
		t.Fatal(err)
	}
	msgs := rec.all()
	if len(msgs) != 2 {
		t.Fatalf("messages = %+v", msgs)
	}
	if !strings.Contains(msgs[0].Body, "Aucun en stock : à commander") {
		t.Errorf("soon body = %q", msgs[0].Body)
	}
	if !strings.Contains(msgs[1].Body, "1 en stock") {
		t.Errorf("due body = %q", msgs[1].Body)
	}
}

func TestReminderWithoutPartHasNoStock(t *testing.T) {
	s, ctx, rec := openStore(t), context.Background(), &recorder{}
	task := store.Task{ID: 4, Name: "Ramonage", EveryHours: fptr(100), WarnRatio: 0.1, Enabled: true}
	NewNotifier(s, rec, stove.French).Check(ctx, status(task, Due))
	if msgs := rec.all(); len(msgs) != 1 || strings.Contains(msgs[0].Body, "stock") {
		t.Fatalf("messages = %+v", msgs)
	}
}
