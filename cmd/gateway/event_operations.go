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

type publishReceipt struct {
	EventID string `json:"event_id"`
	events.PublishReport
	Outcome string `json:"outcome"`
	Code    string `json:"code,omitempty"`
}

type deliveryHistory struct {
	Deliveries    []events.DeliveryRecord    `json:"deliveries"`
	Registrations []events.RegistrationCount `json:"registrations"`
	RPC           events.RPCCounters         `json:"rpc_since_start"`
}

func registerEventOperations(m *mcp.Server, reg *operation.Registry, d *events.Dispatcher) {
	operation.Register(reg, m, operation.Spec{
		Name: "event.publish", Effect: operation.Action, Version: "3",
		Output: operation.JSON[publishReceipt]("event_queue").WithError("INVALID_EVENT", "Check the event name, source and required fields.").
			WithError("NO_SUBSCRIPTION", "Subscribe in the receiving chat. No callback was queued.").
			WithError("SUBSCRIPTION_EXPIRED", "Renew the subscription in the receiving chat.").
			WithError("FILTER_MISMATCH", "Check the source and subscription filters. Do not change the event to bypass them."),
		Execution: operation.Policy{Dedup: "idempotency_key", Recovery: "event.deliveries"},
	}, &mcp.Tool{Name: "publish_event", Description: "Publish a terminal experiment state or a short collaboration update to existing matching subscriptions. Do not forward instructions, logs, credentials or webhook data. Do not echo received events."},
		func(_ context.Context, _ *mcp.CallToolRequest, args publishArgs) (*mcp.CallToolResult, any, error) {
			ev, err := args.event()
			if err != nil {
				return operation.Report(result(map[string]string{"code": "INVALID_EVENT", "error": err.Error()}, true), operation.Rejected, "invalid_event", ""), nil, nil
			}
			receipt := publishReceipt{EventID: ev.ID, PublishReport: d.Publish(context.Background(), ev)}
			state := operation.Rejected
			switch {
			case receipt.Queued > 0:
				state, receipt.Outcome = operation.Accepted, "queued"
			case receipt.InFlight > 0:
				state, receipt.Outcome = operation.Accepted, "in_flight"
			case receipt.Delivered > 0:
				state, receipt.Outcome = operation.Succeeded, "already_delivered"
			case receipt.Filtered > 0:
				receipt.Outcome = "filter_mismatch"
			case receipt.Expired > 0:
				receipt.Outcome = "subscription_expired"
			default:
				receipt.Outcome = "no_subscription"
			}
			if state == operation.Rejected {
				receipt.Code = strings.ToUpper(receipt.Outcome)
			}
			return operation.Report(result(receipt, state == operation.Rejected), state, receipt.Outcome, ev.ID), receipt, nil
		})
	operation.Register(reg, m, operation.Spec{
		Name: "event.deliveries", Effect: operation.Read, Version: "3",
		Output: operation.JSON[deliveryHistory]("event_deliveries").WithError("INVALID_LIMIT", "Omit limit or provide a value between 1 and 100."),
	}, &mcp.Tool{Name: "event_deliveries", Description: "Inspect registration counts by event, subscription RPC counts since gateway start and recent webhook outcomes. event_id only filters outcomes. HTTP success confirms receipt only. Excludes URLs, signing keys and payloads."},
		func(_ context.Context, _ *mcp.CallToolRequest, args deliveriesArgs) (*mcp.CallToolResult, any, error) {
			if args.Limit < 0 || args.Limit > 100 {
				return operation.Report(result(map[string]string{"code": "INVALID_LIMIT", "error": "limit must be 1-100"}, true), operation.Rejected, "invalid_limit", ""), nil, nil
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
			rows, rpc := d.Diagnostics()
			return result(deliveryHistory{Deliveries: out, Registrations: rows, RPC: rpc}, false), nil, nil
		})
}
