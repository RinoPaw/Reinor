// Package events implements the MCP Events webhook adapter for Reinor.
//
// ChatGPT's MCP Events implementation (see docs/openai-tunnel-events.md) only
// supports webhook delivery: a client subscribes with events/subscribe, the
// server verifies the callback with a signed challenge, and later POSTs one
// signed JSON body per matching event. Polling and streaming are not
// implemented here, and neither is the SEP-3415 Beta extension key: the
// go-sdk v1.8.0 ServerCapabilities type cannot emit a top-level
// "capabilities.events" field, so the capability is advertised through
// extensions["io.modelcontextprotocol/events"] instead. Whether ChatGPT
// discovers events from that key is unverified; see the doc above.
//
// Event payloads carry only fact summaries (ids, status, time). They never
// contain command text, stdout/stderr, credentials, device secrets, or
// instructions telling a model how to behave.
package events

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Event names. experiment.completed and agent.message have no live data
// source in Reinor yet: they exist as a model and a Publish() test/manual
// entry point only, and must not be presented as wired to real data.
const (
	DeviceOnline        = "device.online"
	DeviceOffline       = "device.offline"
	TaskCompleted       = "task.completed"
	TaskFailed          = "task.failed"
	ExperimentCompleted = "experiment.completed"
	AgentMessage        = "agent.message"
	ServiceUnhealthy    = "service.unhealthy"
)

// MaxEventBody is the ChatGPT per-event body limit.
const MaxEventBody = 256 * 1024

// DefaultTTL is used when events/subscribe omits ttlMs.
const DefaultTTL = 24 * time.Hour

// MaxTTL bounds a requested ttlMs.
const MaxTTL = 7 * 24 * time.Hour

// VerificationCacheTTL bounds how long a successful callback verification
// may be reused for a re-subscribe with the same URL and secret.
const VerificationCacheTTL = 10 * time.Minute

// Error is a JSON-RPC error. Code -32015 is CallbackEndpointError.
type Error struct {
	Code    int64
	Message string
	Reason  string // short machine-readable reason, exposed as data.reason
}

func (e *Error) Error() string { return e.Message }

func invalidParams(msg string) *Error {
	return &Error{Code: -32602, Message: msg}
}

func callbackError(reason, msg string) *Error {
	return &Error{Code: -32015, Message: msg, Reason: reason}
}

// Event is one publishable fact. Data must already be a minimal summary.
type Event struct {
	ID        string         `json:"eventId"`
	Name      string         `json:"name"`
	Timestamp time.Time      `json:"timestamp"`
	Data      map[string]any `json:"data"`
	Cursor    *string        `json:"cursor"`
}

// NewEvent builds an event with a globally unique ID. The ID is kept across
// retries of the same delivery, so a redelivered event is recognisable.
func NewEvent(name string, data map[string]any) (Event, error) {
	if _, ok := Definitions[name]; !ok {
		return Event{}, fmt.Errorf("unknown event %q", name)
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return Event{}, err
	}
	if data == nil {
		data = map[string]any{}
	}
	return Event{
		ID:        "evt_" + hex.EncodeToString(raw[:]),
		Name:      name,
		Timestamp: time.Now().UTC(),
		Data:      data,
	}, nil
}

// EventDefinition describes one subscribable event for events/list.
type EventDefinition struct {
	Name          string         `json:"name"`
	Description   string         `json:"description"`
	Delivery      []string       `json:"delivery"`
	InputSchema   map[string]any `json:"inputSchema"`
	PayloadSchema map[string]any `json:"payloadSchema"`
}

func strSchema(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func filterSchema(props map[string]any) map[string]any {
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
}

func payloadSchema(props map[string]any, required ...string) map[string]any {
	return map[string]any{
		"type":       "object",
		"properties": props,
		"required":   required,
	}
}

// Definitions lists every event the gateway can emit. Delivery is webhook
// only: ChatGPT does not support polling or streaming for MCP Events.
var Definitions = map[string]EventDefinition{
	DeviceOnline: {
		Name:        DeviceOnline,
		Description: "A device connected to the gateway.",
		Delivery:    []string{"webhook"},
		InputSchema: filterSchema(map[string]any{"device_id": strSchema("Only events for this device")}),
		PayloadSchema: payloadSchema(map[string]any{
			"device_id": strSchema("Device ID"),
			"os":        strSchema("Device operating system"),
		}, "device_id"),
	},
	DeviceOffline: {
		Name:        DeviceOffline,
		Description: "A device disconnected from the gateway.",
		Delivery:    []string{"webhook"},
		InputSchema: filterSchema(map[string]any{"device_id": strSchema("Only events for this device")}),
		PayloadSchema: payloadSchema(map[string]any{
			"device_id": strSchema("Device ID"),
			"reason":    strSchema("Disconnect reason observed by the gateway"),
		}, "device_id"),
	},
	TaskCompleted: {
		Name:        TaskCompleted,
		Description: "An asynchronous task finished successfully.",
		Delivery:    []string{"webhook"},
		InputSchema: filterSchema(map[string]any{
			"device_id": strSchema("Only tasks on this device"),
			"task_id":   strSchema("Only this task"),
		}),
		PayloadSchema: payloadSchema(map[string]any{
			"task_id":   strSchema("Task ID"),
			"device_id": strSchema("Device ID"),
			"status":    strSchema("Terminal task status"),
			"exit_code": map[string]any{"type": "integer", "description": "Process exit code"},
		}, "task_id", "device_id", "status"),
	},
	TaskFailed: {
		Name:        TaskFailed,
		Description: "An asynchronous task ended failed, cancelled or timed out.",
		Delivery:    []string{"webhook"},
		InputSchema: filterSchema(map[string]any{
			"device_id": strSchema("Only tasks on this device"),
			"task_id":   strSchema("Only this task"),
		}),
		PayloadSchema: payloadSchema(map[string]any{
			"task_id":   strSchema("Task ID"),
			"device_id": strSchema("Device ID"),
			"status":    strSchema("Terminal task status"),
		}, "task_id", "device_id", "status"),
	},
	ExperimentCompleted: {
		Name:        ExperimentCompleted,
		Description: "An experiment finished. No live source in Reinor yet; model and manual/test trigger only.",
		Delivery:    []string{"webhook"},
		InputSchema: filterSchema(map[string]any{"experiment_id": strSchema("Only this experiment")}),
		PayloadSchema: payloadSchema(map[string]any{
			"experiment_id": strSchema("Experiment ID"),
			"status":        strSchema("Terminal experiment status"),
		}, "experiment_id", "status"),
	},
	AgentMessage: {
		Name:        AgentMessage,
		Description: "An agent message summary. No live source in Reinor yet; model and manual/test trigger only.",
		Delivery:    []string{"webhook"},
		InputSchema: filterSchema(map[string]any{"device_id": strSchema("Only messages from this device")}),
		PayloadSchema: payloadSchema(map[string]any{
			"device_id": strSchema("Device ID"),
			"summary":   strSchema("Short factual summary, at most 200 characters"),
		}, "device_id"),
	},
	ServiceUnhealthy: {
		Name:        ServiceUnhealthy,
		Description: "A device session went stale or its heartbeat failed, as observed by the gateway.",
		Delivery:    []string{"webhook"},
		InputSchema: filterSchema(map[string]any{"device_id": strSchema("Only events for this device")}),
		PayloadSchema: payloadSchema(map[string]any{
			"device_id": strSchema("Device ID"),
			"state":     strSchema("Observed session state"),
			"reason":    strSchema("Why the session is considered unhealthy"),
		}, "device_id", "state"),
	},
}

// SortedDefinitions returns the definitions in name order for events/list.
func SortedDefinitions() []EventDefinition {
	names := make([]string, 0, len(Definitions))
	for n := range Definitions {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]EventDefinition, 0, len(names))
	for _, n := range names {
		out = append(out, Definitions[n])
	}
	return out
}

// allowedFilters is the set of filter keys accepted per event.
func allowedFilters(name string) map[string]bool {
	def, ok := Definitions[name]
	if !ok {
		return nil
	}
	props, _ := def.InputSchema["properties"].(map[string]any)
	allowed := make(map[string]bool, len(props))
	for k := range props {
		allowed[k] = true
	}
	return allowed
}

var validFilterValue = regexp.MustCompile(`^[a-zA-Z0-9_.\-]{1,64}$`)

// ValidateArguments checks subscription filter arguments for an event.
func ValidateArguments(name string, args map[string]any) error {
	if _, ok := Definitions[name]; !ok {
		return invalidParams(fmt.Sprintf("unknown event %q", name))
	}
	allowed := allowedFilters(name)
	for k, v := range args {
		if !allowed[k] {
			return invalidParams(fmt.Sprintf("unsupported filter %q for event %q", k, name))
		}
		s, ok := v.(string)
		if !ok || !validFilterValue.MatchString(s) {
			return invalidParams(fmt.Sprintf("filter %q must be a 1-64 character identifier", k))
		}
	}
	return nil
}

// Matches reports whether an event passes a subscription's filters.
func Matches(args map[string]any, ev Event) bool {
	for k, v := range args {
		want, _ := v.(string)
		got, _ := ev.Data[k].(string)
		if got != want {
			return false
		}
	}
	return true
}

// canonicalJSON marshals with sorted keys so the same arguments in a
// different key order derive the same subscription ID.
func canonicalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeCanonical(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeCanonical(buf *bytes.Buffer, v any) error {
	switch t := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, _ := json.Marshal(k)
			buf.Write(kb)
			buf.WriteByte(':')
			if err := writeCanonical(buf, t[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
		return nil
	case []any:
		buf.WriteByte('[')
		for i, e := range t {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonical(buf, e); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		buf.Write(b)
		return nil
	}
}

// SubscriptionID derives a deterministic ID from the owner, event name,
// callback URL and canonical filter arguments, so a repeated subscribe for
// the same subscription updates it instead of creating a duplicate.
func SubscriptionID(owner, name, callbackURL string, args map[string]any) (string, error) {
	canon, err := canonicalJSON(args)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte("reinor-events-v1\x00" + owner + "\x00" + name + "\x00" + callbackURL + "\x00" + string(canon)))
	return "sub_" + hex.EncodeToString(sum[:16]), nil
}

// ParseSecret validates a whsec_ signing secret: base64 decodes to 24-64 bytes.
func ParseSecret(secret string) ([]byte, error) {
	if !strings.HasPrefix(secret, "whsec_") {
		return nil, invalidParams("delivery.secret must start with whsec_")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	if err != nil {
		return nil, invalidParams("delivery.secret is not valid base64")
	}
	if len(raw) < 24 || len(raw) > 64 {
		return nil, invalidParams("delivery.secret must decode to 24-64 bytes")
	}
	return raw, nil
}

// ValidateCallbackURL rejects anything that is not a public HTTPS callback:
// non-HTTPS schemes, userinfo, and hosts resolving to loopback, private,
// link-local, multicast or otherwise non-global addresses. The check is
// repeated at delivery time; DNS rebinding between the two checks is a
// known residual risk for a personal, owner-only gateway.
func ValidateCallbackURL(raw string, allowPrivate bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return invalidParams("delivery.url must be an https URL without userinfo")
	}
	if u.Fragment != "" {
		return invalidParams("delivery.url must not contain a fragment")
	}
	// Test-only escape hatch: a loopback callback server over plain HTTP.
	// Production must never enable this.
	if allowPrivate {
		if u.Scheme != "https" && u.Scheme != "http" {
			return invalidParams("delivery.url must be an http or https URL")
		}
		return nil
	}
	if u.Scheme != "https" {
		return invalidParams("delivery.url must be an https URL without userinfo")
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() {
			return invalidParams("delivery.url must resolve to a public address")
		}
		return nil
	}
	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return invalidParams("delivery.url host does not resolve")
	}
	for _, ip := range ips {
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() {
			return invalidParams("delivery.url must resolve to a public address")
		}
	}
	return nil
}

// Sign produces a Standard Webhooks v1 signature over
// "webhook-id.webhook-timestamp.body".
func Sign(secret []byte, msgID string, ts time.Time, body []byte) string {
	payload := msgID + "." + fmt.Sprint(ts.Unix()) + "." + string(body)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(payload))
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// VerifySignature checks a Standard Webhooks signature header. The header
// may carry several space-separated signatures (key-rotation window);
// any v1 signature matching in constant time accepts.
func VerifySignature(secret []byte, msgID string, ts time.Time, body []byte, header string) bool {
	want := Sign(secret, msgID, ts, body)
	for _, part := range strings.Fields(header) {
		if !strings.HasPrefix(part, "v1,") {
			continue
		}
		got := strings.TrimPrefix(part, "v1,")
		wantB64 := strings.TrimPrefix(want, "v1,")
		if len(got) == len(wantB64) && hmac.Equal([]byte(got), []byte(wantB64)) {
			return true
		}
	}
	return false
}
