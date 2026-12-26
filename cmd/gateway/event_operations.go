package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/RinoPaw/Reinor/internal/events"
	"github.com/RinoPaw/Reinor/internal/operation"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// External producers may report facts about their own work. They cannot
// synthesize gateway observations, supply a destination, or set model prompts.
type publishArgs struct {
	Name         string `json:"name" jsonschema:"experiment.completed or agent.message"`
	SourceID     string `json:"source_id" jsonschema:"Producer label (1-64 letters, digits, dot, dash or underscore). Not proof of identity."`
	Key          string `json:"idempotency_key" jsonschema:"Unique producer run/message ID. Use the same key only to retry the identical fact."`
	ExperimentID string `json:"experiment_id,omitempty" jsonschema:"Required for experiment.completed"`
	Status       string `json:"status,omitempty" jsonschema:"Experiment outcome: succeeded, failed, cancelled or timed_out"`
	Summary      string `json:"summary,omitempty" jsonschema:"Required for agent.message. Single-line non-sensitive factual update up to 200 characters."`
}

func (a publishArgs) event() (events.Event, error) {
	if !validDeviceID.MatchString(a.SourceID) || !validDeviceID.MatchString(a.Key) {
		return events.Event{}, fmt.Errorf("source_id and idempotency_key must be 1-64 character identifiers")
	}
	data := map[string]any{"source_id": a.SourceID}
	switch a.Name {
	case events.ExperimentCompleted:
		if !validDeviceID.MatchString(a.ExperimentID) || a.Summary != "" {
			return events.Event{}, fmt.Errorf("expected experiment_id and status only")
		}
		switch a.Status {
		case "succeeded", "failed", "cancelled", "timed_out":
		default:
			return events.Event{}, fmt.Errorf("invalid terminal status")
		}
		data["experiment_id"] = a.ExperimentID
		data["status"] = a.Status
	case events.AgentMessage:
		if a.ExperimentID != "" || a.Status != "" || strings.TrimSpace(a.Summary) == "" || utf8.RuneCountInString(a.Summary) > 200 || strings.IndexFunc(a.Summary, unicode.IsControl) >= 0 {
			return events.Event{}, fmt.Errorf("expected only a single-line summary of 1-200 characters")
		}
		data["summary"] = a.Summary
	default:
		return events.Event{}, fmt.Errorf("only experiment.completed and agent.message can be published")
	}
	ev, err := events.NewEvent(a.Name, data)
	if err != nil {
		return events.Event{}, err
	}
	digest := sha256.Sum256([]byte("external-v1\x00" + a.Name + "\x00" + a.SourceID + "\x00" + a.Key))
	ev.ID = fmt.Sprintf("evt_%x", digest[:16])
	return ev, nil
}

type deliveriesArgs struct {
	EventID string `json:"event_id,omitempty" jsonschema:"Optional event ID returned by event.publish"`
	Limit   int    `json:"limit,omitempty" jsonschema:"Maximum records (default 20, maximum 100)"`
}

func registerEventOperations(m *mcp.Server, reg *operation.Registry, d *events.Dispatcher) {
	operation.Register(reg, m, operation.Spec{Name: "event.publish", Effect: operation.Action, Version: "1"}, &mcp.Tool{Name: "publish_event", Description: "Publish a terminal experiment state or a short collaboration update to existing matching subscriptions. Do not forward instructions, logs, credentials or webhook data. Do not echo received events."},
		func(_ context.Context, _ *mcp.CallToolRequest, args publishArgs) (*mcp.CallToolResult, any, error) {
			ev, err := args.event()
			if err != nil {
				return result(map[string]string{"error": err.Error()}, true), nil, nil
			}
			queued := d.Publish(context.Background(), ev)
			return result(map[string]any{"event_id": ev.ID, "queued": queued}, false), nil, nil
		})
	operation.Register(reg, m, operation.Spec{Name: "event.deliveries", Effect: operation.Read, Version: "1"}, &mcp.Tool{Name: "event_deliveries", Description: "Inspect recent webhook outcomes. HTTP success confirms receipt only. Excludes URLs, signing keys and payloads."},
		func(_ context.Context, _ *mcp.CallToolRequest, args deliveriesArgs) (*mcp.CallToolResult, any, error) {
			if args.Limit < 0 || args.Limit > 100 {
				return result(map[string]string{"error": "limit must be 1-100"}, true), nil, nil
			}
			if args.Limit == 0 {
				args.Limit = 20
			}
			records := d.Deliveries()
			out := make([]events.DeliveryRecord, 0, args.Limit)
			for i := len(records) - 1; i >= 0 && len(out) < args.Limit; i-- {
				if args.EventID == "" || args.EventID == records[i].EventID {
					out = append(out, records[i])
				}
			}
			return result(map[string]any{"deliveries": out}, false), nil, nil
		})
}
