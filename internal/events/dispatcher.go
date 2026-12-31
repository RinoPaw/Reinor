package events

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Owner names the single principal for embedded dispatchers without OAuth.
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
	Authorized  func(principal string) bool
	// AllowPrivateCallbacks disables the public-address check for callback
	// URLs. It exists only for tests against a loopback callback server and
	// must never be enabled in production.
	AllowPrivateCallbacks bool

	listCalls, subscribeCalls, subscribeOK atomic.Uint64
	changes                                [32]sync.Mutex
	mu                                     sync.Mutex
	inFlight                               map[string]bool
	maxAttempts                            int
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
		client:      callbackClient(),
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

// backoff delays between attempts: 1s, 2s, 4s, 8s for five attempts.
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
	Principal string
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

// Serialize refresh, verification and unsubscribe for a given subscription.
// Fixed stripes keep lock storage bounded without holding the store lock
// across a network call.
func (d *Dispatcher) lockChange(id string) func() {
	lock := &d.changes[crc32.ChecksumIEEE([]byte(id))%uint32(len(d.changes))]
	lock.Lock()
	return lock.Unlock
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
	if req.Principal == "" {
		req.Principal = Owner
	}
	if d.Authorized != nil && !d.Authorized(req.Principal) {
		return nil, invalidParams("inactive principal")
	}
	id, err := SubscriptionID(req.Principal, req.Name, req.URL, req.Arguments)
	if err != nil {
		return nil, err
	}
	defer d.lockChange(id)()
	now := d.now().UTC()
	var refreshBefore *time.Time
	switch {
	case req.NoExpiry:
		refreshBefore = nil
	case req.TTLMs == nil:
		rb := now.Add(DefaultTTL)
		refreshBefore = &rb
	default:
		if *req.TTLMs <= 0 {
			return nil, invalidParams("ttlMs must be positive")
		}
		ttl := time.Duration(min(*req.TTLMs, MaxTTL.Milliseconds())) * time.Millisecond
		rb := now.Add(ttl)
		refreshBefore = &rb
	}
	sub := &Subscription{
		ID:            id,
		Owner:         req.Principal,
		Name:          req.Name,
		Arguments:     req.Arguments,
		CallbackURL:   req.URL,
		Secret:        secret,
		SecretHash:    secretHash(secret),
		CreatedAt:     now,
		RefreshBefore: refreshBefore,
	}
	if existing, ok := d.store.Get(id); ok {
		if !existing.Expired(now) {
			sub.CreatedAt = existing.CreatedAt
			if existing.SecretHash != sub.SecretHash {
				sub.PreviousSecret = existing.Secret
				sub.RotationUntil = now.Add(5 * time.Minute)
			} else if now.Before(existing.RotationUntil) {
				sub.PreviousSecret = existing.PreviousSecret
				sub.RotationUntil = existing.RotationUntil
			}
		}
		sub.VerifiedAt = existing.VerifiedAt
		sub.VerifiedURL = existing.VerifiedURL
		// Reuse a recent verification for the same URL and secret.
		if !existing.Expired(now) && existing.VerifiedURL == req.URL && existing.SecretHash == sub.SecretHash &&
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
	if sub.Expired(d.now()) {
		return nil, invalidParams("subscription expired during verification")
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
		if e, ok := err.(interface{ Timeout() bool }); ok && e.Timeout() {
			return callbackError("timeout", "callback verification timed out")
		}
		return callbackError("challenge_failed", "callback verification request failed")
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
func (d *Dispatcher) Unsubscribe(principal, name string, args map[string]any, url string) error {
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
	if principal == "" {
		principal = Owner
	}
	if d.Authorized != nil && !d.Authorized(principal) {
		return invalidParams("inactive principal")
	}
	id, err := SubscriptionID(principal, name, url, args)
	if err != nil {
		return err
	}
	defer d.lockChange(id)()
	return d.store.Delete(id)
}

// Diagnostics intentionally have no subscriber, URL, filter or payload fields.
// Registrations are persisted; RPC counts restart with the gateway.
type RegistrationCount struct {
	Name      string `json:"name"`
	Unexpired int    `json:"unexpired"`
	Expired   int    `json:"expired"`
}
type RPCCounters struct {
	Listed     uint64 `json:"list_calls"`
	Requested  uint64 `json:"subscribe_calls"`
	Registered uint64 `json:"subscribe_ok"`
}

func (d *Dispatcher) NoteList()       { d.listCalls.Add(1) }
func (d *Dispatcher) NoteSubscribe()  { d.subscribeCalls.Add(1) }
func (d *Dispatcher) NoteRegistered() { d.subscribeOK.Add(1) }

func (d *Dispatcher) Diagnostics() ([]RegistrationCount, RPCCounters) {
	now := d.now()
	totals := make(map[string]RegistrationCount)
	for _, sub := range d.store.List() {
		n := totals[sub.Name]
		if sub.Expired(now) {
			n.Expired++
		} else {
			n.Unexpired++
		}
		totals[sub.Name] = n
	}
	rows := []RegistrationCount{}
	for _, def := range SortedDefinitions() {
		n := totals[def.Name]
		n.Name = def.Name
		rows = append(rows, n)
	}
	return rows, RPCCounters{Registered: d.subscribeOK.Load(), Requested: d.subscribeCalls.Load(), Listed: d.listCalls.Load()}
}

type PublishReport struct {
	Queued    int `json:"queued"`
	InFlight  int `json:"in_flight"`
	Delivered int `json:"already_delivered"`
	Filtered  int `json:"filtered"`
	Expired   int `json:"expired"`
}

// Publish partitions same-name registrations from one snapshot. Deliver
// rechecks authorization, cancellation and expiry before sending each POST.
func (d *Dispatcher) Publish(ctx context.Context, ev Event) PublishReport {
	var report PublishReport
	now := d.now()
	for _, sub := range d.store.List() {
		if sub.Name != ev.Name {
			continue
		}
		if sub.Expired(now) {
			report.Expired++
			continue
		}
		if !Matches(sub.Arguments, ev) {
			report.Filtered++
			continue
		}
		key := deliveredKey(sub.ID, ev.ID)
		d.mu.Lock()
		if d.inFlight[key] {
			report.InFlight++
		} else if d.store.WasDelivered(sub.ID, ev.ID) {
			report.Delivered++
		} else {
			d.inFlight[key] = true
			report.Queued++
			d.mu.Unlock()
			go func() {
				defer func() { d.mu.Lock(); delete(d.inFlight, key); d.mu.Unlock() }()
				d.Deliver(ctx, sub, ev)
			}()
			continue
		}
		d.mu.Unlock()
	}
	return report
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
		if err := d.store.RecordDelivery(rec); err != nil {
			log.Printf("events delivery subscription=%s event=%s persistence failed", sub.ID, ev.ID)
		}
		return rec
	}
	if d.store.WasDelivered(sub.ID, ev.ID) {
		rec.Status = DeliveryDuplicate
		// Preserve the original receipt and status code.
		return rec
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
		ts := d.now().UTC()
		current, active := d.store.Get(sub.ID)
		if !active || !current.CreatedAt.Equal(sub.CreatedAt) || current.Name != ev.Name || !Matches(current.Arguments, ev) {
			rec.Status = DeliverySkipped
			rec.LastError = "subscription no longer active"
			return finish()
		}
		sub = current
		if d.Authorized != nil && !d.Authorized(sub.Owner) {
			rec.Status = DeliverySkipped
			rec.LastError = "inactive principal"
			return finish()
		}
		if sub.Expired(ts) {
			rec.Status = DeliveryExpired
			rec.LastError = "subscription expired"
			return finish()
		}
		if deviceID, ok := ev.Data["device_id"].(string); ok && d.DeviceKnown != nil && !d.DeviceKnown(deviceID) {
			rec.Status = DeliverySkipped
			rec.LastError = "device no longer known"
			return finish()
		}
		if ctx.Err() != nil {
			rec.LastError = "cancelled"
			return finish()
		}
		rec.Attempts = attempt + 1
		rec.LastStatusCode = 0
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.CallbackURL, bytes.NewReader(body))
		if err != nil {
			rec.LastError = "callback request could not be built"
			break
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("webhook-id", ev.ID)
		req.Header.Set("webhook-timestamp", fmt.Sprint(ts.Unix()))
		sig := Sign(sub.Secret, ev.ID, ts, body)
		if len(sub.PreviousSecret) > 0 && ts.Before(sub.RotationUntil) {
			sig += " " + Sign(sub.PreviousSecret, ev.ID, ts, body)
		}
		req.Header.Set("webhook-signature", sig)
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

			log.Printf("events delivery subscription=%s event=%s status=delivered attempt=%d code=%d", sub.ID, ev.ID, rec.Attempts, resp.StatusCode)
			return finish()
		}
		// Only a timeout, throttling or a server error can recover on retry.
		if resp.StatusCode < 500 && resp.StatusCode != http.StatusRequestTimeout && resp.StatusCode != http.StatusTooManyRequests {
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
