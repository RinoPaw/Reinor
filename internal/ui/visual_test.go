package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"testing"
)

func TestVisualTap(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		taps       int
	}{
		{"delayed", "region_changed", 1}, {"unchanged", "VISUAL_TIMEOUT", 1}, {"window", "WINDOW_CHANGED", 1}, {"stale", "STALE_STATE", 0}, {"denied", "INJECTION_DENIED", 1}, {"outside", "INVALID_REGION", 0},
		{"moved", "DISPLAY_CHANGED", 1}, {"scale", "DISPLAY_CHANGED", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := samplePlan()
			f.Steps = []Step{{Op: "tap", Text: "Next", WaitMS: 3000}}
			f.WaitRegion = &Region{0, 0, 64, 64}
			if tc.name == "outside" {
				f.WaitRegion.Right = 200
			}
			if tc.name == "unchanged" {
				f.Steps[0].WaitMS = 300
			}
			taps, reads := 0, 0
			raw, img, err := visualTap(context.Background(), f, func(_ context.Context, c Command, _ []byte) ([]byte, []byte, error) {
				if c.Op == "tap" {
					taps++
					if tc.name == "denied" {
						return []byte(`{"error":"INJECTION_DENIED"}`), nil, nil
					}
					return []byte(`{"action_accepted":true,"error":"WAIT_TIMEOUT"}`), nil, nil
				}
				reads++
				win := 12
				if tc.name == "window" && reads > 1 {
					win++
				}
				state := f.State
				if tc.name == "stale" {
					state = "b" + state[1:]
				}
				origin, dpi := 0, 96
				if reads > 1 {
					if tc.name == "moved" {
						origin = -16
					}
					if tc.name == "scale" {
						dpi = 168
					}
				}
				meta, _ := json.Marshal(map[string]any{"origin_x": origin, "dpi": dpi, "window_id": win, "package": "app", "state": state, "physical_width": 128, "physical_height": 64})
				m := image.NewGray(image.Rect(0, 0, 64, 32))
				if reads > 1 {
					draw.Draw(m, image.Rect(32, 0, 64, 32), image.White, image.Point{}, draw.Src)
				}
				if tc.name == "delayed" && reads >= 8 {
					draw.Draw(m, image.Rect(0, 0, 32, 32), image.NewUniform(color.Gray{180}), image.Point{}, draw.Src)
				}
				var b bytes.Buffer
				jpeg.Encode(&b, m, nil)
				return meta, b.Bytes(), nil
			})
			if taps != tc.taps {
				t.Fatal(taps)
			}
			if err != nil {
				if err.Error() != tc.want {
					t.Fatal(err)
				}
				return
			}
			var r struct{ Error, Status string }
			if json.Unmarshal(raw, &r) != nil || (r.Error != tc.want && r.Status != tc.want) {
				t.Fatal(string(raw))
			}
			if tc.name == "delayed" && reads != 9 {
				t.Fatal(reads)
			}
			if (tc.name == "delayed" || tc.name == "unchanged") != (len(img) > 0) {
				t.Fatal("image policy")
			}
		})
	}
}

func TestVisualPreflight(t *testing.T) {
	f := samplePlan()
	f.WaitRegion = &Region{0, 0, 64, 64}
	if f.Validate() == nil {
		t.Fatal("visual multi-step accepted")
	}
	f.Steps = f.Steps[:1]
	if f.Validate() == nil {
		t.Fatal("combined waits accepted")
	}
	f.Steps[0].WaitText = ""
	if err := f.Validate(); err != nil {
		t.Fatal(err)
	}
	f.WaitRegion.Left = 63
	if f.Validate() == nil {
		t.Fatal("undersized region accepted")
	}
}

// A scaled desktop can report 1463x914 logical units for 2560x1600 physical
// pixels. Sample the same physical patch at 100% and 175% on either monitor.
func TestPhysicalRegionOnScaledDisplays(t *testing.T) {
	m := image.NewGray(image.Rect(0, 0, 640, 400))
	draw.Draw(m, image.Rect(500, 300, 560, 360), image.White, image.Point{}, draw.Src)
	var b bytes.Buffer
	if err := jpeg.Encode(&b, m, nil); err != nil {
		t.Fatal(err)
	}
	for _, x := range []int{0, -2560} {
		for _, dpi := range []int{96, 168} {
			f := samplePlan()
			f.Steps = []Step{{Op: "tap", Text: "Next"}}
			f.WaitRegion = &Region{x + 2048, 1248, x + 2176, 1376}
			if err := f.Validate(); err != nil {
				t.Fatal(err)
			}
			meta, _ := json.Marshal(map[string]any{"window_id": f.Window, "package": f.Package, "state": f.State, "origin_x": x, "physical_width": 2560, "physical_height": 1600, "dpi": dpi})
			v, err := frame(context.Background(), f, func(context.Context, Command, []byte) ([]byte, []byte, error) {
				return meta, b.Bytes(), nil
			})
			if err != nil || len(v.samples) == 0 {
				t.Fatal(err)
			}
			for _, sample := range v.samples {
				if sample < 240 {
					t.Fatalf("wrong pixel at origin=%d dpi=%d", x, dpi)
				}
			}
		}
	}
}
