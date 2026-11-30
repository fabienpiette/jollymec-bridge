package notify

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Sender delivers messages in the background so that a slow or unreachable
// notification service never delays the caller.
type Sender struct {
	n       Notifier
	max     int
	backoff []time.Duration

	mu    sync.Mutex
	queue []Message
	wake  chan struct{}
}

// NewSender keeps at most queue pending messages (the oldest is dropped when
// full) and retries a failed delivery once per backoff entry.
func NewSender(n Notifier, queue int, backoff []time.Duration) *Sender {
	return &Sender{n: n, max: queue, backoff: backoff, wake: make(chan struct{}, 1)}
}

// Notify queues m and returns immediately.
func (s *Sender) Notify(m Message) {
	s.mu.Lock()
	if len(s.queue) >= s.max {
		slog.Warn("notification dropped: queue full", "title", s.queue[0].Title)
		s.queue = s.queue[1:]
	}
	s.queue = append(s.queue, m)
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Sender) next() (Message, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 {
		return Message{}, false
	}
	m := s.queue[0]
	s.queue = s.queue[1:]
	return m, true
}

// Run delivers queued messages in order until ctx ends.
func (s *Sender) Run(ctx context.Context) {
	for {
		m, ok := s.next()
		if !ok {
			select {
			case <-ctx.Done():
				return
			case <-s.wake:
				continue
			}
		}
		s.deliver(ctx, m)
	}
}

func (s *Sender) deliver(ctx context.Context, m Message) {
	for attempt := 0; ; attempt++ {
		err := s.n.Send(ctx, m)
		if err == nil {
			return
		}
		if attempt >= len(s.backoff) || ctx.Err() != nil {
			slog.Warn("notification not delivered", "title", m.Title, "err", err)
			return
		}
		select {
		case <-time.After(s.backoff[attempt]):
		case <-ctx.Done():
			return
		}
	}
}
