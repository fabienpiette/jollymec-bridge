// Package notify sends stove alerts to Gotify, independently of Home Assistant.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Message is one notification.
type Message struct {
	Title    string
	Body     string
	Priority int // Gotify scale, 0–10
}

// Notifier delivers a message to a notification service.
type Notifier interface {
	Send(ctx context.Context, m Message) error
}

// Gotify posts messages to a Gotify server with an application token.
type Gotify struct {
	URL    string // base URL, may include a path prefix (reverse proxy)
	Token  string
	Client *http.Client // nil: a client with a 10 s timeout
}

var defaultClient = &http.Client{Timeout: 10 * time.Second}

// Send posts m to <URL>/message. The token travels in the X-Gotify-Key
// header, never in the URL, and never appears in returned errors.
func (g *Gotify) Send(ctx context.Context, m Message) error {
	body, err := json.Marshal(map[string]any{"title": m.Title, "message": m.Body, "priority": m.Priority})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(g.URL, "/")+"/message", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("gotify request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Gotify-Key", g.Token)
	c := g.Client
	if c == nil {
		c = defaultClient
	}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("gotify: %w", err) // *url.Error: carries the URL, which holds no token
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("gotify: HTTP %d", resp.StatusCode)
	}
	return nil
}
