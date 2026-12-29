package main

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/RinoPaw/Reinor/internal/browser"
	"github.com/RinoPaw/Reinor/internal/execution"
	"github.com/RinoPaw/Reinor/internal/ui"
	"github.com/RinoPaw/Reinor/internal/upgrade"
	"github.com/RinoPaw/Reinor/internal/wire"
)

func managedRequest(ctx context.Context, f wire.Envelope, id string, permanent bool) wire.Envelope {
	r := wire.Envelope{Type: "result", TaskID: f.TaskID}
	if !permanent || len(f.Data) > 32768 {
		r.Error = "invalid managed request"
		return r
	}
	ctx, cancel := context.WithTimeout(ctx, execution.Interaction)
	defer cancel()
	var err error
	switch f.Feature {
	case browser.Feature:
		var req browser.Request
		if json.Unmarshal(f.Data, &req) != nil || req.Device != id {
			err = errors.New("invalid browser request")
			break
		}
		clean, _ := json.Marshal(req)
		r.Stdout, err = browser.Call(ctx, clean)
	case ui.WindowFeature:
		var req ui.WindowRequest
		if json.Unmarshal(f.Data, &req) != nil || req.Device != id {
			err = errors.New("invalid window request")
			break
		}
		r.Stdout, r.Data, err = ui.Window(ctx, req)
		if len(r.Data) > 0 {
			r.MIMEType = "image/png"
		}
	case upgrade.Feature:
		var j upgrade.Job
		if json.Unmarshal(f.Data, &j) != nil || j.Device != id {
			err = errors.New("invalid update request")
			break
		}
		var v any
		v, err = upgrade.Submit(j)
		if err == nil {
			r.Stdout, err = json.Marshal(v)
		}
	default:
		err = errors.New("unsupported feature")
	}
	if err != nil {
		r.Error = err.Error()
	}
	return r
}
