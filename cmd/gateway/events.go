package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/RinoPaw/Reinor/internal/events"
	"github.com/RinoPaw/Reinor/internal/oauthlocal"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// go-sdk v1.8 has no events field. Embed its original typed result so the
// SDK still populates MCP 2.0 metadata, cache hints and resultType. Override
// only the serialized capabilities, leaving tools and all other RPCs alone.
type eventCapabilities struct {
	*mcp.ServerCapabilities
	Events struct{} `json:"events"`
}

type eventsInitialize struct {
	*mcp.InitializeResult
	Capabilities eventCapabilities `json:"capabilities"`
}

type eventsDiscover struct {
	*mcp.DiscoverResult
	Capabilities eventCapabilities `json:"capabilities"`
}

func advertiseEvents(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		res, err := next(ctx, method, req)
		if err != nil {
			return res, err
		}
		switch r := res.(type) {
		case *mcp.InitializeResult:
			return &eventsInitialize{r, eventCapabilities{ServerCapabilities: r.Capabilities}}, nil
		case *mcp.DiscoverResult:
			return &eventsDiscover{r, eventCapabilities{ServerCapabilities: r.Capabilities}}, nil
		default:
			return res, nil
		}
	}
}

// Custom results do not implement the SDK's private result-type setter.
type eventResult struct {
	mcp.ResultBase
	ResultType string `json:"resultType,omitempty"`
}

func eventReply(p mcp.Params) eventResult {
	var res eventResult
	if version, _ := p.GetMeta()[mcp.MetaKeyProtocolVersion].(string); version >= "2026-07-28" {
		res.ResultType = "complete"
	}
	return res
}

type eventsListParams struct {
	mcp.ParamsBase
	Cursor string `json:"cursor,omitempty"`
}

type eventsListResult struct {
	eventResult
	Events     []events.EventDefinition `json:"events"`
	NextCursor *string                  `json:"nextCursor,omitempty"`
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
	eventResult
	ID            string  `json:"id"`
	RefreshBefore *string `json:"refreshBefore"`
	Cursor        *string `json:"cursor"`
	Truncated     bool    `json:"truncated"`
}

type eventsUnsubscribeParams struct {
	mcp.ParamsBase
	Name      string               `json:"name"`
	Arguments map[string]any       `json:"arguments,omitempty"`
	Delivery  eventsDeliveryParams `json:"delivery"`
}

type eventsUnsubscribeResult struct {
	eventResult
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
	m.AddReceivingMiddleware(advertiseEvents)
	if err := mcp.AddReceivingCustomMethod(m, "events/list", func(_ context.Context, _ *mcp.ServerSession, params *eventsListParams) (*eventsListResult, error) {
		d.NoteList()
		if params.Cursor != "" {
			// All definitions fit on one page.
			return &eventsListResult{eventResult: eventReply(params), Events: []events.EventDefinition{}}, nil
		}
		return &eventsListResult{eventResult: eventReply(params), Events: events.SortedDefinitions()}, nil
	}); err != nil {
		panic(err)
	}
	if err := mcp.AddReceivingCustomMethod(m, "events/subscribe", func(ctx context.Context, _ *mcp.ServerSession, params *eventsSubscribeParams) (*eventsSubscribeResult, error) {
		d.NoteSubscribe()
		req := events.SubscribeRequest{Principal: oauthlocal.Principal(ctx),
			Name:      params.Name,
			Arguments: params.Arguments,
			URL:       params.Delivery.URL,
			Secret:    params.Delivery.Secret,
		}
		if params.Delivery.Mode != "webhook" {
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
		d.NoteRegistered()
		var refreshBefore *string
		if sub.RefreshBefore != nil {
			s := sub.RefreshBefore.UTC().Format(time.RFC3339Nano)
			refreshBefore = &s
		}
		return &eventsSubscribeResult{eventResult: eventReply(params), ID: sub.ID, RefreshBefore: refreshBefore}, nil
	}); err != nil {
		panic(err)
	}
	if err := mcp.AddReceivingCustomMethod(m, "events/unsubscribe", func(ctx context.Context, _ *mcp.ServerSession, params *eventsUnsubscribeParams) (*eventsUnsubscribeResult, error) {
		if params.Delivery.Mode != "webhook" {
			return nil, eventsRPCError(&events.Error{Code: -32602, Message: "delivery.mode must be webhook"})
		}
		if err := d.Unsubscribe(oauthlocal.Principal(ctx), params.Name, params.Arguments, params.Delivery.URL); err != nil {
			return nil, eventsRPCError(err)
		}
		return &eventsUnsubscribeResult{eventResult: eventReply(params)}, nil
	}); err != nil {
		panic(err)
	}
}
