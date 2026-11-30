package notify

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type recorder struct {
	mu       sync.Mutex
	attempts int
	failFor  int           // fail the first n attempts
	block    chan struct{} // when set, Send waits on it
	got      []Message
}

func (r *recorder) Send(ctx context.Context, m Message) error {
	if r.block != nil {
		select {
		case <-r.block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attempts++
	if r.attempts <= r.failFor {
		return errors.New("boom")
	}
	r.got = append(r.got, m)
	return nil
}

func (r *recorder) delivered() []Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Message(nil), r.got...)
}

func waitDelivered(t *testing.T, r *recorder, n int) []Message {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := r.delivered(); len(got) >= n {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("delivered %d, want %d", len(r.delivered()), n)
	return nil
}

func TestSenderRetries(t *testing.T) {
	r := &recorder{failFor: 2}
	s := NewSender(r, 8, []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	s.Notify(Message{Title: "x"})
	got := waitDelivered(t, r, 1)
	if len(got) != 1 || r.attempts != 3 {
		t.Fatalf("delivered %d after %d attempts", len(got), r.attempts)
	}
}

func TestSenderNeverBlocks(t *testing.T) {
	r := &recorder{block: make(chan struct{})}
	s := NewSender(r, 2, []time.Duration{time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)

	start := time.Now()
	for i := 0; i < 100; i++ {
		s.Notify(Message{Title: string(rune('a' + i%26)), Priority: i})
	}
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Fatalf("Notify blocked for %v", d)
	}
	close(r.block)
	got := waitDelivered(t, r, 2)
	time.Sleep(50 * time.Millisecond)
	got = r.delivered()
	// One message may already be in flight when the queue fills; the queue
	// itself keeps the newest two.
	last := got[len(got)-2:]
	if last[0].Priority != 98 || last[1].Priority != 99 {
		t.Fatalf("kept %+v, want the two newest (98, 99)", last)
	}
	if len(got) > 3 {
		t.Fatalf("delivered %d messages, queue of 2 (+1 in flight) expected", len(got))
	}
}
