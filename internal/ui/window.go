package ui

const WindowFeature = "window.scoped.v1"

type WindowRequest struct {
	Device  string  `json:"device_id"`
	Op      string  `json:"op" jsonschema:"list, wait, activate, capture, right_click, double_click or scroll. UIA controls use ui.observe / ui.click."`
	Window  int     `json:"window_id,omitempty"`
	PID     int     `json:"pid,omitempty"`
	State   string  `json:"state,omitempty"`
	Package string  `json:"package,omitempty"`
	WaitMS  int     `json:"wait_ms,omitempty"`
	X       *int    `json:"x,omitempty"`
	Y       *int    `json:"y,omitempty"`
	Delta   int     `json:"delta,omitempty"`
	Crop    *Region `json:"crop,omitempty" jsonschema:"Physical screen coordinates within the target window."`
}
