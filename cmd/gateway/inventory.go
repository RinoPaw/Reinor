package main

import (
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const pendingTTL = 7 * 24 * time.Hour

func (r joinRecord) expired(now time.Time) bool {
	if r.Mode == "temporary" {
		return !now.Before(r.ExpiresAt)
	}
	return r.State == "pending" && !now.Before(r.RequestedAt.Add(pendingTTL))
}

type bucket struct {
	Minute        int64
	Total, Failed int
}
type event struct {
	At         time.Time `json:"at"`
	Device     string    `json:"device_id"`
	Kind       string    `json:"kind"`
	Reason     string    `json:"reason,omitempty"`
	DowntimeMS *int64    `json:"downtime_ms,omitempty"`
	Before     string    `json:"before,omitempty"`
	After      string    `json:"after,omitempty"`
}
type history struct {
	OS, Alias          string
	Seen, Disconnected time.Time
	Cause              string
	Samples            []bucket
	Streak             int
}
type inventory struct {
	Devices map[string]*history
	Events  []event
	path    string
}

func (h *hub) loadInventory(path string, j *joinStore) error {
	i := &inventory{path: path, Devices: map[string]*history{}}
	b, e := os.ReadFile(path)
	if e == nil {
		if json.Unmarshal(b, i) != nil || i.Devices == nil {
			return errors.New("invalid inventory")
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	for id, d := range i.Devices {
		if d == nil || !validDeviceID.MatchString(id) {
			return errors.New("invalid inventory record")
		}
		h.known[id] = d.OS
		h.stats[id] = &connectionStats{seen: d.Seen, disconnected: d.Disconnected, cause: d.Cause}
	}
	h.inventory = i
	for _, r := range j.records {
		if r.State == "approved" && r.Mode != "temporary" {
			h.remember(r.DeviceID, r.OS)
		}
	}
	return nil
}

// All inventory mutations and snapshots are serialized by hub.mu. No tickets,
// arguments, output, window contents or browser data belong in this store.
func (h *hub) remember(id, osName string) {
	if h.inventory == nil {
		return
	}
	if h.stats[id] == nil {
		h.stats[id] = &connectionStats{}
	}
	h.known[id] = osName
	if h.inventory.Devices[id] == nil {
		h.inventory.Devices[id] = &history{}
	}
	h.inventory.Devices[id].OS = osName
	for k, d := range h.inventory.Devices {
		if k != id && strings.EqualFold(d.Alias, id) {
			h.event(k, "alias_conflict", d.Alias, k)
			d.Alias = ""
		}
	}
}
func (h *hub) event(id, kind, old, next string) {
	h.recordEvent(event{Device: id, Kind: kind, Before: old, After: next})
}

func (h *hub) recordEvent(e event) {
	i := h.inventory
	if i == nil {
		return
	}
	e.At = time.Now().UTC()
	i.Events = append(i.Events, e)
	if n := len(i.Events); n > 512 {
		i.Events = i.Events[n-512:]
	}
	log.Printf("device_event device=%s kind=%s reason=%s", e.Device, e.Kind, e.Reason)
}
func (h *hub) saveInventory() error {
	i := h.inventory
	if i == nil {
		return nil
	}
	for id, d := range i.Devices {
		if s := h.stats[id]; s != nil {
			d.Seen, d.Disconnected, d.Cause = s.seen, s.disconnected, s.cause
		}
	}
	f, err := os.CreateTemp(filepath.Dir(i.path), ".devices-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(i)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), i.path)
}
func (h *hub) persist() {
	if e := h.saveInventory(); e != nil {
		log.Printf("inventory write failed: %v", e)
	}
}
func (h *hub) checkpoint() {
	for range time.NewTicker(30 * time.Second).C {
		h.mu.Lock()
		h.persist()
		h.mu.Unlock()
	}
}
func (h *hub) name(id string) string {
	if i := h.inventory; i != nil {
		if d := i.Devices[id]; d != nil && d.Alias != "" {
			return d.Alias
		}
	}
	return id
}
func (h *hub) rename(id, name string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.inventory == nil || h.inventory.Devices[id] == nil {
		return &operationError{"DEVICE_NOT_FOUND", "unknown permanent device"}
	}
	if name != strings.TrimSpace(name) || name == "" || utf8.RuneCountInString(name) > 64 || strings.IndexFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return errors.New("invalid display name")
	}
	for k := range h.known {
		if k != id && (strings.EqualFold(k, name) || strings.EqualFold(h.name(k), name)) {
			return &operationError{"NAME_IN_USE", "name already in use"}
		}
	}
	d := h.inventory.Devices[id]
	prior := h.name(id)
	if prior == name {
		return nil
	}
	old, events := d.Alias, h.inventory.Events
	d.Alias = name
	h.event(id, "rename", prior, name)
	if e := h.saveInventory(); e != nil {
		d.Alias, h.inventory.Events = old, events
		return e
	}
	return nil
}
func (h *hub) commandResult(id string, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.inventory == nil {
		return
	}
	d := h.inventory.Devices[id]
	if d == nil {
		return
	}
	m := time.Now().Unix() / 60
	n := len(d.Samples)
	if n == 0 || d.Samples[n-1].Minute != m {
		d.Samples = append(d.Samples, bucket{Minute: m})
	}
	if n = len(d.Samples); n > 1440 {
		d.Samples = d.Samples[n-1440:]
	}
	b := &d.Samples[len(d.Samples)-1]
	b.Total++
	if ok {
		d.Streak = 0
	} else {
		b.Failed++
		d.Streak++
		if d.Streak == 3 {
			h.event(id, "repeated_failures", "", "")
		}
	}
	h.persist()
}
func (h *hub) metrics(id string, m map[string]any) {
	m["display_name"] = h.name(id)
	total, bad := 0, 0
	if h.inventory != nil {
		if d := h.inventory.Devices[id]; d != nil {
			cutoff := time.Now().Unix()/60 - 1440
			for _, b := range d.Samples {
				if b.Minute > cutoff {
					total += b.Total
					bad += b.Failed
				}
			}
			m["consecutive_failures"] = d.Streak
		}
	}
	m["commands_24h"] = total
	m["failed_24h"] = bad
	m["success_rate_24h"] = nil
	if total > 0 {
		m["success_rate_24h"] = float64(total-bad) / float64(total)
	}
}

type eventFilter struct {
	DeviceID string `json:"device_id,omitempty" jsonschema:"Only return events for this exact device ID"`
	Limit    int    `json:"limit,omitempty" jsonschema:"Recent events in chronological order (default 50, maximum 512)"`
}

func (h *hub) events(filter eventFilter) []event {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.inventory == nil {
		return []event{}
	}
	limit := filter.Limit
	if limit == 0 {
		limit = 50
	}
	rows := make([]event, 0)
	for _, e := range h.inventory.Events {
		if filter.DeviceID == "" || e.Device == filter.DeviceID {
			rows = append(rows, e)
		}
	}
	if len(rows) > limit {
		rows = rows[len(rows)-limit:]
	}
	return rows
}
func registerInventory(m *mcp.Server, h *hub, reg *operation.Registry) {
	type change struct {
		ID   string `json:"device_id"`
		Name string `json:"display_name"`
	}
	operation.Register(reg, m, operation.Spec{Name: "device.rename", Output: operation.JSON[change]("device_name").WithError("DEVICE_NOT_FOUND", "Check device.list.").WithError("NAME_IN_USE", "Choose a unique display name."), Execution: operation.Policy{Dedup: operation.GatewayKey, Recovery: "device.inspect"}, Effect: operation.Action, Version: "1"}, &mcp.Tool{Name: "rename_device", Description: "Set unique online or offline display name. Use original device_id for all commands."}, func(_ context.Context, _ *mcp.CallToolRequest, c change) (*mcp.CallToolResult, any, error) {
		if e := h.rename(c.ID, c.Name); e != nil {
			return operationFailure(e), nil, nil
		}
		return result(c, false), nil, nil
	})
	operation.Register(reg, m, operation.Spec{Name: "device.events", Output: operation.JSON[[]event]("events").WithError("INVALID_LIMIT", "Omit limit or request 1 to 512 events."), Effect: operation.Read, Version: "2"}, &mcp.Tool{Name: "device_events", Description: "Recent device connections, disconnect causes, observed downtime, repeated failures and renames."}, func(_ context.Context, _ *mcp.CallToolRequest, args eventFilter) (*mcp.CallToolResult, any, error) {
		if args.Limit < 0 || args.Limit > 512 {
			return result(map[string]string{"code": "INVALID_LIMIT", "error": "limit must be 1-512"}, true), nil, nil
		}
		return result(h.events(args), false), nil, nil
	})
}
func sortDevices(rows []map[string]any) {
	sort.Slice(rows, func(i, j int) bool { return rows[i]["device_id"].(string) < rows[j]["device_id"].(string) })
}

var dash = template.Must(template.New("devices").Parse(`<!doctype html><meta charset="utf-8"><title>Reinor devices</title>
<h1>Reinor devices</h1><table cellpadding="8"><tr><th>Name<th>ID<th>State<th>Last seen (UTC)<th>24h commands<th>Success (24h){{range .}}<tr><td>{{.display_name}}<td>{{.device_id}}<td>{{.state}}<td>{{.last_seen}}<td>{{.commands_24h}}<td>{{if .commands_24h}}{{printf "%.3f" .success_rate_24h}}{{else}}—{{end}}{{end}}</table>`))

func (h *hub) dashboard(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	if r.URL.Path == "/devices.json" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(h.list())
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = dash.Execute(w, h.list())
}
