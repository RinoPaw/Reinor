package events

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Owner is the single owner principal for all subscriptions. Reinor is a
// one-owner tool and its /mcp endpoint is already owner-authenticated, so
// subscriptions are not distinguished by client.
const Owner = "owner"

// Dispatcher matches events to subscriptions and delivers them by webhook.
type Dispatcher struct {
	store  *Store
	client *http.Client
	now    func() time.Time
	sleep  func(time.Duration)
	// DeviceKnown, when set, is consulted at delivery time to re-check that
	// a filtered device still exists. Nil disables the check.
	DeviceKnown func(deviceID string) bool
	// AllowPrivateCallbacks disables the public-address check for callback
	// URLs. It exists only for tests against a loopback callback server and
	// must never be enabled in production.
	AllowPrivateCallbacks bool

	mu          sync.Mutex
	inFlight    map[string]bool
	maxAttempts int
}

// Option configures a Dispatcher.
type Option func(*Dispatcher)

// WithHTTPClient overrides the delivery HTTP client (tests).
func WithHTTPClient(c *http.Client) Option {
	return func(d *Dispatcher) { d.client = c }
}

// WithClock overrides time.Now (tests).
func WithClock(now func() time.Time) Option {
	return func(d *Dispatcher) { d.now = now }
}

// WithSleep overrides time.Sleep (tests observe backoff without waiting).
func WithSleep(sleep func(time.Duration)) Option {
	return func(d *Dispatcher) { d.sleep = sleep }
}

// NewDispatcher builds a dispatcher backed by store.
func NewDispatcher(store *Store, opts ...Option) *Dispatcher {
	d := &Dispatcher{
		store:       store,
		client:      &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		now:         time.Now,
		sleep:       time.Sleep,
		inFlight:    map[string]bool{},
		maxAttempts: 5,
	}
	for _, o := range opts {
		o(d)
	}
	return d
}

// backoff delays between attempts: 1s, 2s, 4s, 8s, 16s.
func backoff(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	if attempt > 4 {
		attempt = 4
	}
	return time.Duration(1<<uint(attempt)) * time.Second
}

// SubscribeRequest is the validated form of an events/subscribe call.
type SubscribeRequest struct {
	Name      string
	Arguments map[string]any
	URL       string
	Secret    string
	// TTLMs is a millisecond TTL when non-nil. Nil means omitted: DefaultTTL.
	TTLMs *int64
	// NoExpiry is set when ttlMs was explicitly null: the subscription
	// never expires and refreshBefore is null.
	NoExpiry bool
}

// Subscribe validates, verifies the callback, and stores the subscription
// idempotently: a repeat for the same owner/name/URL/arguments refreshes
// the existing subscription instead of creating another.
func (d *Dispatcher) Subscribe(ctx context.Context, req SubscribeRequest) (*Subscription, error) {
	if _, ok := Definitions[req.Name]; !ok {
		return nil, invalidParams(fmt.Sprintf("unknown event %q", req.Name))
	}
	if req.Arguments == nil {
		req.Arguments = map[string]any{}
	}
	if err := ValidateArguments(req.Name, req.Arguments); err != nil {
		return nil, err
	}
	if req.URL == "" || req.Secret == "" {
		return nil, invalidParams("delivery.url and delivery.secret are required")
	}
	secret, err := ParseSecret(req.Secret)
	if err != nil {
		return nil, err
	}
	if err := ValidateCallbackURL(req.URL, d.AllowPrivateCallbacks); err != nil {
		return nil, err
	}
	id, err := SubscriptionID(Owner, req.Name, req.URL, req.Arguments)
	if err != nil {
		return nil, err
	}
	now := d.now().UTC()
	var refreshBefore *time.Time
	switch {
	case req.NoExpiry:
		refreshBefore = nil
	case req.TTLMs == nil:
		rb := now.Add(DefaultTTL)
		refreshBefore = &rb
	default:
		if *req.TTLMs < 0 {
			return nil, invalidParams("ttlMs must not be negative")
		}
		ttl := time.Duration(*req.TTLMs) * time.Millisecond
		if ttl > MaxTTL {
			ttl = MaxTTL
		}
		rb := now.Add(ttl)
		refreshBefore = &rb
	}
	sub := &Subscription{
		ID:            id,
		Owner:         Owner,
		Name:          req.Name,
		Arguments:     req.Arguments,
		CallbackURL:   req.URL,
		Secret:        secret,
		SecretHash:    secretHash(secret),
		CreatedAt:     now,
		RefreshBefore: refreshBefore,
	}
	if existing, ok := d.store.Get(id); ok {
		sub.CreatedAt = existing.CreatedAt
		sub.VerifiedAt = existing.VerifiedAt
		sub.VerifiedURL = existing.VerifiedURL
		// Reuse a recent verification for the same URL and secret.
		if existing.VerifiedURL == req.URL && existing.SecretHash == sub.SecretHash &&
			!existing.VerifiedAt.IsZero() && now.Sub(existing.VerifiedAt) < VerificationCacheTTL {
			if err := d.store.Upsert(sub); err != nil {
				return nil, err
			}
			return sub, nil
		}
	}
	if err := d.verifyCallback(ctx, sub); err != nil {
		return nil, err
	}
	sub.VerifiedAt = now
	sub.VerifiedURL = req.URL
	if err := d.store.Upsert(sub); err != nil {
		return nil, err
	}
	return sub, nil
}

// verifyCallback sends the one-time signed challenge and requires a 2xx
// response echoing the same challenge. Failure is CallbackEndpointError.
func (d *Dispatcher) verifyCallback(ctx context.Context, sub *Subscription) error {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return err
	}
	challenge := hex.EncodeToString(raw[:])
	body, _ := json.Marshal(map[string]any{"type": "verification", "challenge": challenge})
	msgID := "msg_verification_" + challenge
	now := d.now().UTC()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.CallbackURL, bytes.NewReader(body))
	if err != nil {
		return callbackError("invalid_url", "callback URL is not usable")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("webhook-id", msgID)
	req.Header.Set("webhook-timestamp", fmt.Sprint(now.Unix()))
	req.Header.Set("webhook-signature", Sign(sub.Secret, msgID, now, body))
	req.Header.Set("X-MCP-Subscription-Id", sub.ID)
	resp, err := d.client.Do(req)
	if err != nil {
		return callbackError("timeout", "callback verification request failed")
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return callbackError("challenge_failed", fmt.Sprintf("callback verification returned status %d", resp.StatusCode))
	}
	if !challengeEchoed(challenge, respBody) {
		return callbackError("challenge_failed", "callback did not echo the verification challenge")
	}
	return nil
}

// challengeEchoed accepts a JSON {"challenge": "..."} body or a raw body
// equal to the challenge, compared in constant time.
func challengeEchoed(challenge string, body []byte) bool {
	var obj struct {
		Challenge string `json:"challenge"`
	}
	if err := json.Unmarshal(body, &obj); err == nil && obj.Challenge != "" {
		return hmacEqual(obj.Challenge, challenge)
	}
	return hmacEqual(strings.TrimSpace(string(body)), challenge)
}

func hmacEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// Unsubscribe removes the matching subscription. Unknown subscriptions
// are not an error: unsubscribe is idempotent.
func (d *Dispatcher) Unsubscribe(name string, args map[string]any, url string) error {
	if _, ok := Definitions[name]; !ok {
		return invalidParams(fmt.Sprintf("unknown event %q", name))
	}
	if args == nil {
		args = map[string]any{}
	}
	if err := ValidateArguments(name, args); err != nil {
		return err
	}
	if url == "" {
		return invalidParams("delivery.url is required")
	}
	id, err := SubscriptionID(Owner, name, url, args)
	if err != nil {
		return err
	}
	return d.store.Delete(id)
}

// Publish delivers an event to every matching, unexpired subscription.
// Delivery runs in background goroutines; Publish itself never blocks on
// the network and never calls back into the hub synchronously.
func (d *Dispatcher) Publish(ctx context.Context, ev Event) {
	for _, sub := range d.store.Matching(ev) {
		sub := sub
		go d.deliverAsync(ctx, sub, ev)
	}
}

func (d *Dispatcher) deliverAsync(ctx context.Context, sub *Subscription, ev Event) {
	key := deliveredKey(sub.ID, ev.ID)
	d.mu.Lock()
	if d.inFlight[key] {
		d.mu.Unlock()
		return
	}
	d.inFlight[key] = true
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.inFlight, key)
		d.mu.Unlock()
	}()
	d.Deliver(ctx, sub, ev)
}

// Deliver synchronously delivers one event to one subscription with
// bounded exponential retry. It returns the final delivery record.
func (d *Dispatcher) Deliver(ctx context.Context, sub *Subscription, ev Event) DeliveryRecord {
	now := d.now().UTC()
	rec := DeliveryRecord{
		SubscriptionID: sub.ID,
		EventID:        ev.ID,
		EventName:      ev.Name,
		Status:         DeliveryFailed,
		UpdatedAt:      now,
	}
	finish := func() DeliveryRecord {
		rec.UpdatedAt = d.now().UTC()
		_ = d.store.RecordDelivery(rec)
		return rec
	}
	if sub.Expired(now) {
		rec.Status = DeliveryExpired
		rec.LastError = "subscription expired"
		log.Printf("events delivery subscription=%s event=%s status=expired", sub.ID, ev.ID)
		return finish()
	}
	if d.store.WasDelivered(sub.ID, ev.ID) {
		rec.Status = DeliveryDuplicate
		log.Printf("events delivery subscription=%s event=%s status=duplicate", sub.ID, ev.ID)
		return finish()
	}
	if d.DeviceKnown != nil {
		if deviceID, ok := sub.Arguments["device_id"].(string); ok && deviceID != "" && !d.DeviceKnown(deviceID) {
			rec.Status = DeliverySkipped
			rec.LastError = "device no longer known"
			log.Printf("events delivery subscription=%s event=%s status=skipped", sub.ID, ev.ID)
			return finish()
		}
	}
	body, err := json.Marshal(ev)
	if err != nil {
		rec.LastError = "event could not be encoded"
		log.Printf("events delivery subscription=%s event=%s status=failed", sub.ID, ev.ID)
		return finish()
	}
	if len(body) > MaxEventBody {
		rec.LastError = "event body exceeds 256 KiB"
		log.Printf("events delivery subscription=%s event=%s status=failed", sub.ID, ev.ID)
		return finish()
	}
	// Re-check the callback address at delivery time.
	if err := ValidateCallbackURL(sub.CallbackURL, d.AllowPrivateCallbacks); err != nil {
		rec.LastError = "callback URL no longer valid"
		log.Printf("events delivery subscription=%s event=%s status=failed", sub.ID, ev.ID)
		return finish()
	}
	for attempt := 0; attempt < d.maxAttempts; attempt++ {
		if attempt > 0 {
			d.sleep(backoff(attempt - 1))
		}
		rec.Attempts = attempt + 1
		ts := d.now().UTC()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.CallbackURL, bytes.NewReader(body))
		if err != nil {
			rec.LastError = "callback request could not be built"
			break
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("webhook-id", ev.ID)
		req.Header.Set("webhook-timestamp", fmt.Sprint(ts.Unix()))
		req.Header.Set("webhook-signature", Sign(sub.Secret, ev.ID, ts, body))
		req.Header.Set("X-MCP-Subscription-Id", sub.ID)
		resp, err := d.client.Do(req)
		if err != nil {
			rec.LastError = "callback request failed"
			log.Printf("events delivery subscription=%s event=%s status=failed attempt=%d", sub.ID, ev.ID, rec.Attempts)
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
		resp.Body.Close()
		rec.LastStatusCode = resp.StatusCode
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			rec.Status = DeliveryDelivered
			rec.LastError = ""
			_ = d.store.MarkDelivered(sub.ID, ev.ID)
			log.Printf("events delivery subscription=%s event=%s status=delivered attempt=%d code=%d", sub.ID, ev.ID, rec.Attempts, resp.StatusCode)
			return finish()
		}
		// 410 Gone and 413 Payload Too Large are never retried.
		if resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusRequestEntityTooLarge {
			rec.LastError = fmt.Sprintf("callback returned status %d; not retried", resp.StatusCode)
			log.Printf("events delivery subscription=%s event=%s status=failed attempt=%d code=%d", sub.ID, ev.ID, rec.Attempts, resp.StatusCode)
			return finish()
		}
		rec.LastError = fmt.Sprintf("callback returned status %d", resp.StatusCode)
		log.Printf("events delivery subscription=%s event=%s status=failed attempt=%d code=%d", sub.ID, ev.ID, rec.Attempts, resp.StatusCode)
	}
	return finish()
}

// Deliveries returns persisted delivery records.
func (d *Dispatcher) Deliveries() []DeliveryRecord { return d.store.Deliveries() }

// Subscriptions returns stored subscriptions.
func (d *Dispatcher) Subscriptions() []*Subscription { return d.store.List() }
