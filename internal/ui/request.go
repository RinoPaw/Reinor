// Package ui defines the platform-independent foreground interaction contract.
package ui

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/RinoPaw/Reinor/internal/execution"
	"github.com/RinoPaw/Reinor/internal/wire"
)

type Request struct {
	Ref        string  `json:"ref,omitempty" jsonschema:"Exact node reference from the last observation."`
	Class      string  `json:"class,omitempty"`
	Editable   bool    `json:"editable,omitempty"`
	Focused    bool    `json:"focused,omitempty"`
	DynamicRef string  `json:"dynamic_ref,omitempty" jsonschema:"First step with ref only. Permit only text changes on this separate static leaf. Requires a content transition."`
	WaitGone   string  `json:"wait_gone,omitempty" jsonschema:"Old visible label that must disappear. Combine with wait_text or wait_id."`
	ReadRef    string  `json:"read_ref,omitempty" jsonschema:"Read a text segment from this exact current non-password node. Requires package."`
	Offset     int     `json:"offset,omitempty" jsonschema:"Zero-based Unicode code point offset."`
	Limit      int     `json:"limit,omitempty" jsonschema:"1..1024 code points. Default 256."`
	Since      string  `json:"since,omitempty"`
	Device     string  `json:"device_id"`
	Package    string  `json:"package,omitempty" jsonschema:"Expected foreground package from ui.observe"`
	Window     *int    `json:"window_id,omitempty" jsonschema:"Required for changes. Window ID from ui.observe"`
	Text       string  `json:"text,omitempty" jsonschema:"Exact visible label or description"`
	Resource   string  `json:"resource_id,omitempty"`
	X          *int    `json:"x,omitempty"`
	Y          *int    `json:"y,omitempty"`
	ToX        *int    `json:"to_x,omitempty"`
	ToY        *int    `json:"to_y,omitempty"`
	Duration   int     `json:"duration_ms,omitempty"`
	Key        string  `json:"key,omitempty"`
	Value      *string `json:"value,omitempty"`
	Screenshot bool    `json:"screenshot,omitempty"`
	MaxWidth   int     `json:"max_width,omitempty"`
	Quality    int     `json:"quality,omitempty"`
	WaitText   string  `json:"wait_text,omitempty" jsonschema:"Optional exact label to wait for after action"`
	WaitID     string  `json:"wait_id,omitempty"`
	WaitMS     int     `json:"wait_ms,omitempty"`
}
type Command struct {
	Request
	Op   string `json:"op"`
	Plan *Flow  `json:"plan,omitempty"`
}

func (c Command) hasSelector() bool {
	return c.Text != "" || c.Resource != "" || c.Ref != "" || c.Class != "" || c.Editable || c.Focused
}

func (c Command) Validate() error {
	if c.Op == "act" {
		if c.Plan == nil || c.Device != c.Plan.Device {
			return errors.New("invalid action plan")
		}
		return c.Plan.Validate()
	}
	if c.Plan != nil || c.Since != "" && (c.Op != "observe" || !validState(c.Since)) {
		return errors.New("unexpected plan or invalid state")
	}
	if c.Device == "" || len(c.Package) > 255 || len(c.Text) > 1024 || len(c.Resource) > 1024 || len(c.WaitText) > 1024 || len(c.WaitID) > 1024 || (c.Value != nil && len(*c.Value) > 8192) {
		return errors.New("invalid device or oversized UI argument")
	}
	if c.MaxWidth != 0 && (c.MaxWidth < 320 || c.MaxWidth > 3840) || c.Quality != 0 && (c.Quality < 35 || c.Quality > 90) {
		return errors.New("width must be 320..3840 and quality 35..90")
	}
	wait := c.WaitText != "" || c.WaitID != ""
	if c.WaitMS < 0 || c.WaitMS > 10000 || c.Op == "observe" && !wait && c.Since == "" && c.WaitMS != 0 {
		return errors.New("wait_ms requires a condition and must be 0..10000")
	}
	if c.ReadRef != "" || c.Offset != 0 || c.Limit != 0 {
		if c.Op != "observe" || c.Package == "" || !nodeRef.MatchString(c.ReadRef) || c.Offset < 0 || c.Offset > 2147483647 || c.Limit < 0 || c.Limit > 1024 || wait || c.Since != "" || c.Screenshot {
			return errors.New("read_ref requires package, offset >= 0, limit <= 1024 and no screenshot or wait")
		}
	}
	if len(c.Class) > 255 || c.Ref != "" && !nodeRef.MatchString(c.Ref) {
		return errors.New("invalid node class or ref")
	}
	if c.WaitGone != "" && (len(c.WaitGone) > 1024 || !wait || c.WaitText == c.WaitGone || c.Op == "observe" || c.Op == "capture") {
		return errors.New("wait_gone requires a distinct positive action condition")
	}
	if c.DynamicRef != "" && (!nodeRef.MatchString(c.DynamicRef) || c.Ref == "" || c.Ref == c.DynamicRef || !wait || (c.Op != "tap" && c.Op != "input")) {
		return errors.New("dynamic_ref requires a separate target ref and an explicit content condition")
	}
	selector := c.hasSelector()
	point := c.X != nil || c.Y != nil
	for _, n := range []*int{c.X, c.Y, c.ToX, c.ToY} {
		if n != nil && (*n < -32768 || *n > 32767) {
			return errors.New("invalid physical coordinates")
		}
	}
	if point && (c.X == nil || c.Y == nil) {
		return errors.New("both x and y required")
	}
	if c.Op != "swipe" && (c.ToX != nil || c.ToY != nil || c.Duration != 0) || c.Op != "key" && c.Key != "" || c.Op != "input" && c.Value != nil || c.Op != "tap" && point && c.Op != "swipe" || selector && c.Op != "input" && c.Op != "tap" {
		return errors.New("unexpected arguments for UI operation")
	}
	if c.Op == "observe" || c.Op == "capture" {
		if c.Window != nil || c.Op == "capture" && (wait || c.WaitMS != 0) {
			return errors.New("unexpected condition on observation")
		}
		return nil
	}
	if c.Screenshot || c.MaxWidth != 0 || c.Quality != 0 || c.Package == "" {
		return errors.New("expected foreground package required and capture options disallowed")
	}
	if c.Window == nil || *c.Window < 0 {
		return errors.New("window_id from ui.observe required")
	}
	switch c.Op {
	case "tap":
		if point == selector {
			return errors.New("specify one selector or one point")
		}
	case "swipe":
		if !point || c.ToX == nil || c.ToY == nil || c.Duration != 0 && (c.Duration < 50 || c.Duration > 2000) {
			return errors.New("swipe requires both points and duration 50..2000")
		}
	case "key":
		if c.Key != "HOME" && c.Key != "BACK" && c.Key != "ENTER" {
			return errors.New("unsupported key")
		}
	case "input":
		if !selector || c.Value == nil {
			return errors.New("selector and value required")
		}
	default:
		return errors.New("unsupported UI operation")
	}
	return nil
}

func (b *Bridge) Handle(ctx context.Context, f wire.Envelope, device string) (r wire.Envelope) {
	r = wire.Envelope{Type: "result", TaskID: f.TaskID}
	var c Command
	if len(f.Data) > 32768 || json.Unmarshal(f.Data, &c) != nil || c.Device != device {
		r.Error = "invalid UI request"
		return r
	}
	if (c.Op != "observe" && c.Op != "capture" && c.Op != "act") || c.Validate() != nil {
		r.Error = "invalid UI request"
		return r
	}
	defer func() { r.Capabilities = b.measurements() }()
	if c.Op == "act" {
		ctx, cancel := context.WithTimeout(ctx, execution.Interaction)
		defer cancel()
		var err error
		call := func(ctx context.Context, step Command, data []byte) ([]byte, []byte, error) {
			meta, img, err := b.Call(ctx, data)
			b.record(step, meta)
			return meta, img, err
		}
		if c.Plan.WaitRegion != nil {
			r.Stdout, r.Data, err = visualTap(ctx, *c.Plan, call)
		} else {
			r.Stdout, r.Data, err = runFlow(ctx, *c.Plan, call)
		}
		if len(r.Data) > 0 {
			r.MIMEType = "image/jpeg"
		}
		if err != nil {
			r.Error = err.Error()
		}
		return r
	}
	data, _ := json.Marshal(c)
	ctx, cancel := context.WithTimeout(ctx, execution.Interaction)
	defer cancel()
	var err error
	r.Stdout, r.Data, err = b.Call(ctx, data)
	if err != nil {
		r.Error = err.Error()
		r.Data = nil
		r.Stdout = nil
	} else {
		b.record(c, r.Stdout)
	}
	if len(r.Data) > 0 {
		r.MIMEType = "image/jpeg"
	}
	return r
}
