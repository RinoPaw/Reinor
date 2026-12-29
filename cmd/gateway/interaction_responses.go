package main

import (
	"strings"

	"github.com/RinoPaw/Reinor/internal/operation"
)

func windowFields() fields {
	p := fields{"window_id": shape[int](), "pid": shape[int](), "package": shape[string](), "title": shape[string](), "active": shape[bool](), "session": shape[int](), "minimized": shape[bool](), "display": shape[string](), "monitor": array(shape[int]()), "bounds": array(shape[int]()), "scale": shape[*float64](), "dpi": shape[*int]()}
	return p
}

func imageFields(p fields) {
	p["mime_type"] = shape[string]()
	for _, k := range strings.Fields("width height physical_width physical_height origin_x origin_y") {
		p[k] = shape[int]()
	}
}

func observation() *schema {
	p := windowFields()
	imageFields(p)
	node := fields{"bounds": array(shape[float64]()), "text_length": shape[int]()}
	for _, k := range strings.Fields("class ref text id resource_id role description") {
		node[k] = shape[string]()
	}
	for _, k := range strings.Fields("editable focused enabled disabled checked selected password clickable text_truncated") {
		node[k] = shape[bool]()
	}
	p["nodes"] = array(object("", node))
	p["state"] = shape[string]()
	p["truncated"] = shape[bool]()
	p["unchanged"] = shape[bool]()
	p["action_accepted"] = shape[bool]()
	p["matched"] = shape[bool]()
	p["wait_ms"] = shape[int]()
	// Windows returns the segment itself, Android also returns the text cursor.
	p["segment"] = either(shape[string](), object("ref offset text next_offset text_length done", fields{
		"ref": shape[string](), "offset": shape[int](), "text": shape[string](), "next_offset": shape[int](), "text_length": shape[int](), "done": shape[bool]()}))
	return object("window_id package state", p)
}

func uiResponse(kind string) operation.Response {
	out := operation.Response{Kind: kind, Errors: map[string]string{
		"FOREGROUND_CHANGED":   "Observe the foreground again.",
		"UI_PROTOCOL_MISMATCH": "Refresh device capabilities.",
		"UI_UNSUPPORTED":       "Check the device backend.",
	}}
	switch kind {
	case "jpeg":
		p := fields{"device_id": shape[string](), "package": shape[string](), "window_id": shape[int]()}
		imageFields(p)
		out.Schema = object("device_id width height mime_type", p)
		out.Schema.Description = "Metadata for an accompanying image/jpeg MCP content block."
	case "observation":
		out.Schema = observation()
		out.Schema.Properties["device_id"] = shape[string]()
		out.Errors["STALE_REF"] = "Read a new node reference with ui.observe."
	case "step_report":
		out.Schema = object("device_id status completed", fields{
			"device_id": shape[string](), "status": shape[string](), "completed": shape[int](), "error": shape[string](),
			"step_ms": shape[[]int](), "wait_ms": shape[[]int](), "elapsed_ms": shape[int](), "observation": observation(), "mime_type": shape[string](),
		})
		out.Errors["STALE_STATE"] = "Observe again before choosing a target."
		out.Errors["ACCEPTED_UNCONFIRMED"] = "Check the last observation before acting."
		out.Errors["PARTIAL_STEPS"] = "Check completed steps. Do not replay."
		out.Errors["INSPECT_IMAGE"] = "Inspect the final JPEG for the intended result."
		out.Errors["WAIT_TIMEOUT"] = "Observe before deciding whether to continue."
	}
	return out
}

func windowResponse(kind string) operation.Response {
	out := operation.Response{Kind: kind, Errors: map[string]string{"WINDOW_MISMATCH": "Refresh window.list and verify pid.", "WINDOW_GONE": "Refresh window.list."}}
	info := object("window_id pid package active", windowFields())
	switch kind {
	case "windows":
		out.Schema = object("windows units", fields{"windows": array(info), "units": shape[string]()})
		out.Errors["WINDOW_TIMEOUT"] = "Verify the window filter."
	case "foreground_window":
		out.Schema = info
		out.Errors["FOCUS_UNCONFIRMED"] = "Check the foreground before sending input."
	case "window_png":
		imageFields(info.Properties)
		info.Required = append(info.Required, "width", "height", "mime_type")
		info.Description = "Window metadata for an accompanying image/png MCP content block."
		out.Schema = info
		out.Errors["CAPTURE_UNAVAILABLE"] = "Check window visibility and size."
	case "observation":
		out.Schema = observation()
		out.Schema.Required = append(out.Schema.Required, "action_accepted", "matched")
		out.Errors["STALE_STATE"] = "Refresh ui.observe."
		out.Errors["ACCEPTED_UNCONFIRMED"] = "Check the window before acting."
	}
	return out
}

func browserResponse(kind, op string, write bool) operation.Response {
	out := operation.Response{Kind: kind, Errors: map[string]string{"ORIGIN_DENIED": "Check the permitted origin.", "TAB_UNAVAILABLE": "Refresh browser.tabs.", "SELECT_TAB_FIRST": "Select the target tab."}}
	element := object("text role selected disabled", fields{"text": shape[string](), "role": shape[string](), "selected": shape[bool](), "disabled": shape[bool]()})
	page := object("tab state elements", fields{"tab": shape[string](), "state": shape[string](), "elements": array(element), "login": shape[bool](), "modal": shape[bool](), "status": shape[string]()})
	switch kind {
	case "tabs":
		out.Schema = object("tabs", fields{"tabs": array(object("tab origin selected", fields{"tab": shape[string](), "origin": shape[string](), "selected": shape[bool]()}))})
	case "downloads":
		download := object("id tab filename state bytes_received verified", fields{"id": shape[string](), "tab": shape[string](), "filename": shape[string](), "state": shape[string](), "bytes_received": shape[int64](), "total_bytes": shape[*int64](), "verified": shape[bool]()})
		out.Schema = object("directory free downloads", fields{"directory": shape[string](), "free": shape[int64](), "downloads": array(download)})
	case "closed_tab":
		out.Schema = object("status", fields{"status": shape[string]()})
	case "page_or_handoff":
		out.Schema = either(page, object("status activated", fields{"status": shape[string](), "activated": shape[bool]()}))
	case "verified_value", "page":
		out.Schema = page
	}
	if write {
		duplicate := object("duplicate status tab", fields{"duplicate": shape[bool](), "status": shape[string](), "tab": shape[*string]()})
		out.Schema = either(out.Schema, duplicate)
		out.Errors["REQUEST_ID_REQUIRED"] = "Provide a stable browser request ID."
		out.Errors["REQUEST_CONFLICT"] = "Check the original browser request."
		if op != "open" && op != "select" {
			out.Errors["STALE_STATE"] = "Refresh browser.observe."
		}
		out.Errors["UNVERIFIED_ACTION"] = "Inspect the tab before continuing."
	}
	if op == "click" || op == "fill" || op == "wait" {
		out.Errors["MISSING_SELECTOR"] = "Supply a role, selector or text."
		out.Errors["TARGET_NOT_UNIQUE_OR_VISIBLE"] = "Choose one visible element."
		out.Errors["PRIVATE_FIELD"] = "Leave private input to the user."
		out.Errors["LOGIN_HANDOFF_REQUIRED"] = "Hand off login to the user."
		out.Errors["MODAL_BLOCKED"] = "Inspect the modal first."
	}
	return out
}
