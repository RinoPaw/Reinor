package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/jpeg"
	"time"
)

type visualFrame struct {
	Package   string `json:"package"`
	Window    *int   `json:"window_id"`
	State     string `json:"state"`
	Error     string `json:"error"`
	Truncated bool   `json:"truncated"`
	W         int    `json:"physical_width"`
	H         int    `json:"physical_height"`
	OriginX   int    `json:"origin_x"`
	OriginY   int    `json:"origin_y"`
	Display   string `json:"display"`
	DPI       int    `json:"dpi"`
	meta      json.RawMessage
	image     []byte
	samples   []int
}

// Sample only the requested rectangle. Scale axes independently because
// the bridge rounds JPEG height. Ignore small compression differences.
func frame(ctx context.Context, f Flow, call bridgeCall) (visualFrame, error) {
	var v visualFrame
	c := Command{Op: "observe", Request: Request{Device: f.Device, Package: f.Package, Window: f.Window, Screenshot: true, MaxWidth: 720, Quality: 80}}
	data, _ := json.Marshal(c)
	meta, img, err := call(ctx, c, data)
	if err != nil || json.Unmarshal(meta, &v) != nil {
		return v, errors.New("OBSERVATION_FAILED")
	}
	if v.Error != "" {
		return v, errors.New(v.Error)
	}
	if v.Package != f.Package || v.Window == nil || *v.Window != *f.Window {
		return v, errors.New("WINDOW_CHANGED")
	}
	if v.Truncated || !validState(v.State) {
		return v, errors.New("INVALID_OBSERVATION")
	}
	r := f.WaitRegion
	if v.OriginX < -32768 || v.OriginX > 32767 || v.OriginY < -32768 || v.OriginY > 32767 ||
		v.W < 1 || v.H < 1 || v.W > 32768 || v.H > 32768 || r.Left < v.OriginX || r.Top < v.OriginY ||
		r.Right > v.OriginX+v.W || r.Bottom > v.OriginY+v.H {
		return v, errors.New("INVALID_REGION")
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(img))
	if err != nil || cfg.Width < 1 || cfg.Width > 720 || cfg.Height < 1 || cfg.Height > 8192 {
		return v, errors.New("INVALID_SCREENSHOT")
	}
	m, err := jpeg.Decode(bytes.NewReader(img))
	if err != nil {
		return v, errors.New("INVALID_SCREENSHOT")
	}
	for y := r.Top; y < r.Bottom; y += 1 + (r.Bottom-r.Top)/96 {
		for x := r.Left; x < r.Right; x += 1 + (r.Right-r.Left)/96 {
			red, green, blue, _ := m.At((x-v.OriginX)*cfg.Width/v.W, (y-v.OriginY)*cfg.Height/v.H).RGBA()
			v.samples = append(v.samples, int(red>>8), int(green>>8), int(blue>>8))
		}
	}
	v.meta, v.image = meta, img
	return v, nil
}

func difference(a, b visualFrame) int {
	n := 0
	for i := 0; i < len(a.samples); i += 3 {
		for j := i; j < i+3; j++ {
			if d := a.samples[j] - b.samples[j]; d > 24 || d < -24 {
				n++
				break
			}
		}
	}
	return 3000 * n / len(a.samples) // per thousand pixels
}

// A single dispatch only. A visual change is evidence, not proof of the
// intended semantic result. Never chain a dependent tap from this signal.
func visualTap(ctx context.Context, f Flow, call bridgeCall) ([]byte, []byte, error) {
	start := time.Now()
	before, err := frame(ctx, f, call)
	if err != nil {
		return nil, nil, err
	}
	if before.State != f.State {
		return nil, nil, errors.New("STALE_STATE")
	}
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	wait := f.Steps[0].WaitMS
	if wait == 0 {
		wait = 2000
	}
	f.Steps = []Step{f.Steps[0]}
	f.Steps[0].WaitMS = 1 // delegate feedback to the pixel loop, not the tree
	f2 := f
	f2.WaitRegion = nil
	raw, _, err := runFlow(ctx, f2, call)
	if err != nil {
		return nil, nil, err
	}
	var report map[string]any
	if err = json.Unmarshal(raw, &report); err != nil {
		return nil, nil, err
	}
	if report["status"] != "completed" && !(report["status"] == "accepted_unconfirmed" && report["error"] == "WAIT_TIMEOUT") {
		return raw, nil, nil
	}
	report["completed"] = 0
	report["action_accepted"] = true
	report["status"] = "accepted_unconfirmed"
	report["error"] = "VISUAL_TIMEOUT"
	delete(report, "observation")
	var last visualFrame
	finish := func() ([]byte, []byte, error) {
		report["elapsed_ms"] = time.Since(start).Milliseconds()
		if last.meta != nil {
			report["observation"] = last.meta
		}
		data, e := json.Marshal(report)
		return data, last.image, e
	}
	deadline := time.Now().Add(time.Duration(wait) * time.Millisecond)
	for {
		remaining := time.Until(deadline)
		if remaining < 120*time.Millisecond {
			return finish()
		}
		select {
		case <-ctx.Done():
			report["error"] = "CANCELLED"
			return finish()
		case <-time.After(120 * time.Millisecond):
		}
		v, e := frame(ctx, f, call)
		if e != nil || v.W != before.W || v.H != before.H || v.OriginX != before.OriginX || v.OriginY != before.OriginY ||
			v.Display != before.Display || v.DPI != before.DPI {
			last = visualFrame{}
			report["error"] = "DISPLAY_CHANGED"
			if e != nil {
				report["error"] = e.Error()
			}
			return finish()
		}
		changed := difference(before, v)
		report["changed_per_mille"] = changed
		stable := last.meta != nil && difference(before, last) >= 10 && difference(last, v) <= 2
		last = v
		if changed >= 10 && stable && !time.Now().After(deadline) {
			report["completed"] = 1
			report["status"] = "region_changed"
			delete(report, "error")
			return finish()
		}
	}
}
