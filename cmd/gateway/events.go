package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/RinoPaw/Reinor/internal/events"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MCP Events (ChatGPT webhook flavour) on the same authenticated /mcp
// endpoint as the tools.
//
// The go-sdk v1.8.0 ServerCapabilities type has no top-level "events"
// field, so the capability is advertised through
// extensions["io.modelcontextprotocol/events"] (the SEP-3415 Beta key).
// Whether ChatGPT discovers events from that key is unverified; see
// docs/openai-tunnel-events.md. The three methods below are the ChatGPT
// contract: events/list, events/subscribe, events/unsubscribe.

type eventsListParams struct {
	mcp.ParamsBase
	Cursor string `json:"cursor,omitempty"`
}

type eventsListResult struct {
	mcp.ResultBase
	Events     []events.EventDefinition `json:"events"`
	NextCursor *string                  `json:"nextCursor"`
}

type eventsDeliveryParams struct {
	Mode   string `json:"mode"`
	URL    string `json:"url"`
	Secret string `json:"secret"`
}

type eventsSubscribeParams struct {
	mcp.ParamsBase
	Name      string               `json:"name"`
	Arguments map[string]any       `json:"arguments,omitempty"`
	Delivery  eventsDeliveryParams `json:"delivery"`
	TTLMs     json.RawMessage      `json:"ttlMs,omitempty"`
	Cursor    string               `json:"cursor,omitempty"`
}

type eventsSubscribeResult struct {
	mcp.ResultBase
	ID            string  `json:"id"`
	RefreshBefore *string `json:"refreshBefore"`
	Cursor        *string `json:"cursor"`
	Truncated     bool    `json:"truncated"`
}

type eventsUnsubscribeParams struct {
	mcp.ParamsBase
	Name      string                `json:"name"`
	Arguments map[string]any        `json:"arguments,omitempty"`
	Delivery  *eventsDeliveryParams `json:"delivery,omitempty"`
	URL       string                `json:"url,omitempty"`
}

type eventsUnsubscribeResult struct {
	mcp.ResultBase
}

func eventsRPCError(err error) error {
	var evErr *events.Error
	if errors.As(err, &evErr) {
		var data json.RawMessage
		if evErr.Reason != "" {
			data, _ = json.Marshal(map[string]any{"reason": evErr.Reason})
		}
		return &jsonrpc.Error{Code: evErr.Code, Message: evErr.Message, Data: data}
	}
	return err
}

func registerEventMethods(m *mcp.Server, d *events.Dispatcher) {
	if err := mcp.AddReceivingCustomMethod(m, "events/list", func(_ context.Context, _ *mcp.ServerSession, params *eventsListParams) (*eventsListResult, error) {
		if params.Cursor != "" {
			// All definitions fit on one page.
			return &eventsListResult{Events: []events.EventDefinition{}}, nil
		}
		return &eventsListResult{Events: events.SortedDefinitions()}, nil
	}); err != nil {
		panic(err)
	}
	if err := mcp.AddReceivingCustomMethod(m, "events/subscribe", func(ctx context.Context, _ *mcp.ServerSession, params *eventsSubscribeParams) (*eventsSubscribeResult, error) {
		req := events.SubscribeRequest{
			Name:      params.Name,
			Arguments: params.Arguments,
			URL:       params.Delivery.URL,
			Secret:    params.Delivery.Secret,
		}
		if params.Delivery.Mode != "" && params.Delivery.Mode != "webhook" {
			return nil, eventsRPCError(&events.Error{Code: -32602, Message: "delivery.mode must be webhook"})
		}
		if len(params.TTLMs) > 0 {
			if string(params.TTLMs) == "null" {
				req.NoExpiry = true
			} else {
				var ttl int64
				if err := json.Unmarshal(params.TTLMs, &ttl); err != nil {
					return nil, eventsRPCError(&events.Error{Code: -32602, Message: "ttlMs must be a number of milliseconds or null"})
				}
				req.TTLMs = &ttl
			}
		}
		sub, err := d.Subscribe(ctx, req)
		if err != nil {
			return nil, eventsRPCError(err)
		}
		var refreshBefore *string
		if sub.RefreshBefore != nil {
			s := sub.RefreshBefore.UTC().Format(time.RFC3339)
			refreshBefore = &s
		}
		return &eventsSubscribeResult{ID: sub.ID, RefreshBefore: refreshBefore}, nil
	}); err != nil {
		panic(err)
	}
	if err := mcp.AddReceivingCustomMethod(m, "events/unsubscribe", func(_ context.Context, _ *mcp.ServerSession, params *eventsUnsubscribeParams) (*eventsUnsubscribeResult, error) {
		url := params.URL
		if params.Delivery != nil && params.Delivery.URL != "" {
			url = params.Delivery.URL
		}
		if err := d.Unsubscribe(params.Name, params.Arguments, url); err != nil {
			return nil, eventsRPCError(err)
		}
		return &eventsUnsubscribeResult{}, nil
	}); err != nil {
		panic(err)
	}
}
