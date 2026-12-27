package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

var errNotFound = errors.New("TRMNL object not found")

// One provider instance shares a request budget across parallel resources.
// A canceled waiter does not reserve a slot or delay the next request.
type requestPacer struct {
	gate chan struct{}
	next time.Time
}

func (p *requestPacer) wait(ctx context.Context) error {
	select {
	case p.gate <- struct{}{}:
		defer func() { <-p.gate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if delay := time.Until(p.next); delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Leave headroom below the account API's 120 requests per minute.
	p.next = time.Now().Add(550 * time.Millisecond)
	return nil
}

type client struct {
	pacer           *requestPacer
	baseURL, apiKey string
	http            *http.Client
}

func newClient(baseURL, apiKey string) *client {
	return &client{baseURL: baseURL, apiKey: apiKey, http: &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// A failed write may already have taken effect. Never retry a mutation here.
// API errors and validation messages can echo credentials or private markup.
func (c *client) do(ctx context.Context, method, path string, body, out any) error {
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return errors.New("cannot encode TRMNL request")
		}
		payload = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, payload)
	if err != nil {
		return errors.New("invalid TRMNL request")
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "terraform-provider-trmnl")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.pacer != nil {
		if err := c.pacer.wait(ctx); err != nil {
			return err
		}
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("TRMNL %s %s: network request failed; check connectivity and timeout", method, path)
	}
	defer res.Body.Close()
	if res.StatusCode == 404 {
		return fmt.Errorf("%s %s: %w", method, path, errNotFound)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		hint := map[int]string{401: "check the account API key", 403: "check the key's capabilities and allowed devices or plugins", 409: "refresh state before retrying", 422: "check the requested settings and account plan", 429: "rate limited; retry later"}[res.StatusCode]
		if hint == "" {
			hint = http.StatusText(res.StatusCode)
		}
		return fmt.Errorf("TRMNL %s %s: HTTP %d (%s)", method, path, res.StatusCode, hint)
	}
	if res.StatusCode == http.StatusNoContent && out == nil {
		return nil
	}
	const maxResponse = 16 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil || len(raw) > maxResponse {
		return errors.New("TRMNL response incomplete or larger than 16 MiB")
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) != nil || len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return fmt.Errorf("TRMNL %s %s: missing or invalid response data", method, path)
	}
	var result struct {
		Success *bool `json:"success"`
	}
	if json.Unmarshal(envelope.Data, &result) == nil && result.Success != nil && !*result.Success {
		return fmt.Errorf("TRMNL %s %s: operation rejected", method, path)
	}
	if out != nil && json.Unmarshal(envelope.Data, out) != nil {
		return fmt.Errorf("TRMNL %s %s: unexpected response format", method, path)
	}
	return nil
}
