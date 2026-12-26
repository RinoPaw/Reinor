package events

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// MaxDeliveryRecords bounds persisted delivery history.
const MaxDeliveryRecords = 1000

// MaxDeliveredKeys bounds the persisted dedup set.
const MaxDeliveredKeys = 5000

// Subscription is one stored webhook subscription. The signing secret is
// persisted (needed to sign deliveries after a restart); the store file is
// written 0600 and its value is never logged.
type Subscription struct {
	ID             string         `json:"id"`
	Owner          string         `json:"owner"`
	Name           string         `json:"name"`
	Arguments      map[string]any `json:"arguments"`
	CallbackURL    string         `json:"callback_url"`
	Secret         []byte         `json:"secret_b64"`
	PreviousSecret []byte         `json:"previous_secret_b64,omitempty"`
	RotationUntil  time.Time      `json:"rotation_until,omitempty"`
	SecretHash     string         `json:"secret_hash"`
	CreatedAt      time.Time      `json:"created_at"`
	RefreshBefore  *time.Time     `json:"refresh_before,omitempty"`
	VerifiedAt     time.Time      `json:"verified_at"`
	VerifiedURL    string         `json:"verified_url"`
}

// Expired reports whether the subscription must no longer receive events.
func (s *Subscription) Expired(now time.Time) bool {
	return s.RefreshBefore != nil && !now.Before(*s.RefreshBefore)
}

func secretHash(secret []byte) string {
	sum := sha256.Sum256(secret)
	return hex.EncodeToString(sum[:])
}

// DeliveryStatus is the outcome of delivering one event to one subscription.
type DeliveryStatus string

const (
	DeliveryDelivered DeliveryStatus = "delivered"
	DeliveryFailed    DeliveryStatus = "failed"
	DeliveryPending   DeliveryStatus = "pending"
	DeliveryDuplicate DeliveryStatus = "duplicate"
	DeliverySkipped   DeliveryStatus = "skipped"
	DeliveryExpired   DeliveryStatus = "expired"
)

// DeliveryRecord is one persisted delivery attempt outcome. It deliberately
// holds no callback URL, secret or payload.
type DeliveryRecord struct {
	SubscriptionID string         `json:"subscription_id"`
	EventID        string         `json:"event_id"`
	EventName      string         `json:"event_name"`
	Status         DeliveryStatus `json:"status"`
	Attempts       int            `json:"attempts"`
	LastStatusCode int            `json:"last_status_code,omitempty"`
	LastError      string         `json:"last_error,omitempty"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

type diskState struct {
	Subscriptions []Subscription   `json:"subscriptions"`
	Deliveries    []DeliveryRecord `json:"deliveries"`
	Delivered     []string         `json:"delivered"`
}

// Store persists subscriptions, delivery records and the dedup set in one
// JSON file, written atomically with 0600 permissions.
type Store struct {
	mu           sync.Mutex
	path         string
	subs         map[string]*Subscription
	deliveries   []DeliveryRecord
	delivered    map[string]bool
	deliveredOrd []string
}

// Open loads the store file, creating an empty store when it does not exist.
func Open(path string) (*Store, error) {
	s := &Store{
		path:      path,
		subs:      map[string]*Subscription{},
		delivered: map[string]bool{},
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}
		return nil, err
	}
	if len(bytesTrim(raw)) == 0 {
		return s, nil
	}
	var state diskState
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, err
	}
	for i := range state.Subscriptions {
		sub := state.Subscriptions[i]
		cp := sub
		s.subs[sub.ID] = &cp
	}
	s.deliveries = state.Deliveries
	for _, k := range state.Delivered {
		if !s.delivered[k] {
			s.delivered[k] = true
			s.deliveredOrd = append(s.deliveredOrd, k)
		}
	}
	return s, nil
}

func bytesTrim(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == ' ' || b[len(b)-1] == '\n' || b[len(b)-1] == '\r' || b[len(b)-1] == '\t') {
		b = b[:len(b)-1]
	}
	return b
}

func (s *Store) saveLocked() error {
	subs := make([]Subscription, 0, len(s.subs))
	for _, sub := range s.subs {
		if len(sub.PreviousSecret) > 0 && !time.Now().Before(sub.RotationUntil) {
			sub.PreviousSecret = nil
		}
		subs = append(subs, *sub)
	}
	sort.Slice(subs, func(i, j int) bool { return subs[i].ID < subs[j].ID })
	state := diskState{Subscriptions: subs, Deliveries: s.deliveries, Delivered: s.deliveredOrd}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".reinor-events-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(raw); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), s.path)
}

// Upsert stores a subscription (create or refresh), persisting immediately.
func (s *Store) Upsert(sub *Subscription) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.subs[sub.ID]
	cp := *sub
	s.subs[sub.ID] = &cp
	if err := s.saveLocked(); err != nil {
		if old == nil {
			delete(s.subs, sub.ID)
		} else {
			s.subs[sub.ID] = old
		}
		return err
	}
	return nil
}

// Delete removes a subscription. Missing subscriptions are not an error:
// unsubscribe is idempotent.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.subs[id]
	if old == nil {
		return nil
	}
	delete(s.subs, id)
	if err := s.saveLocked(); err != nil {
		s.subs[id] = old
		return err
	}
	return nil
}

// Get returns a copy of a subscription.
func (s *Store) Get(id string) (*Subscription, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub, ok := s.subs[id]
	if !ok {
		return nil, false
	}
	cp := *sub
	return &cp, true
}

// List returns copies of all subscriptions in ID order.
func (s *Store) List() []*Subscription {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Subscription, 0, len(s.subs))
	for _, sub := range s.subs {
		cp := *sub
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Matching returns subscriptions for an event name whose filters match.
func (s *Store) Matching(ev Event) []*Subscription {
	out := []*Subscription{}
	for _, sub := range s.List() {
		if sub.Name != ev.Name {
			continue
		}
		if Matches(sub.Arguments, ev) {
			out = append(out, sub)
		}
	}
	return out
}

func deliveredKey(subID, eventID string) string { return subID + "\x00" + eventID }

// WasDelivered reports whether an event was already delivered successfully
// to a subscription.
func (s *Store) WasDelivered(subID, eventID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.delivered[deliveredKey(subID, eventID)]
}

func (s *Store) markDeliveredLocked(subID, eventID string) {
	key := deliveredKey(subID, eventID)
	if !s.delivered[key] {
		s.delivered[key] = true
		s.deliveredOrd = append(s.deliveredOrd, key)
		for len(s.deliveredOrd) > MaxDeliveredKeys {
			old := s.deliveredOrd[0]
			s.deliveredOrd = s.deliveredOrd[1:]
			delete(s.delivered, old)
		}
	}
}

// RecordDelivery appends a delivery outcome, keeping history bounded.
func (s *Store) RecordDelivery(rec DeliveryRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec.Status == DeliveryDelivered {
		s.markDeliveredLocked(rec.SubscriptionID, rec.EventID)
	}
	found := -1
	for i, r := range s.deliveries {
		if r.SubscriptionID == rec.SubscriptionID && r.EventID == rec.EventID {
			found = i
			break
		}
	}
	if found >= 0 {
		copy(s.deliveries[found:], s.deliveries[found+1:])
		s.deliveries[len(s.deliveries)-1] = rec
	} else {
		s.deliveries = append(s.deliveries, rec)
		for len(s.deliveries) > MaxDeliveryRecords {
			s.deliveries = s.deliveries[1:]
		}
	}
	return s.saveLocked()
}

// Deliveries returns copies of delivery records, newest last.
func (s *Store) Deliveries() []DeliveryRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]DeliveryRecord, len(s.deliveries))
	copy(out, s.deliveries)
	return out
}
