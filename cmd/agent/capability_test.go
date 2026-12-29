package main

import (
	"context"
	"github.com/RinoPaw/Reinor/internal/ui"
	"testing"

	"github.com/RinoPaw/Reinor/internal/capability"
	"github.com/RinoPaw/Reinor/internal/desktop"
	"github.com/RinoPaw/Reinor/internal/wire"
)

func TestCapabilityResponse(t *testing.T) {
	got := capabilitySnapshot(context.Background(), &ui.Bridge{}, "probe-1", true)
	if got.Type != "capabilities_result" || got.TaskID != "probe-1" || got.Error != "" {
		t.Fatalf("unexpected result: %+v", got)
	}
	statuses, err := capability.Decode(got.Capabilities)
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) < 4 || statuses[3].ID != capability.Receipt || statuses[0].ID != capability.DesktopCapture || statuses[1].ID != capability.FileV2 || statuses[2].ID != capability.AsyncTask || !statuses[2].Available {
		t.Fatalf("missing desktop capability %+v", statuses)
	}
	if statuses[0] != desktop.Capability() {
		t.Logf("desktop changed between checks; snapshot=%+v current=%+v", statuses[0], desktop.Capability())
	}
}

func TestCaptureUnavailableReturnsStructuredError(t *testing.T) {
	status := desktop.Capability()
	if status.Available {
		t.Skip("requires a device without an accessible desktop")
	}
	result := captureScreen(wire.Envelope{TaskID: "capture-1"})
	if result.Type != "capture_result" || result.ErrorCode != status.Reason || result.Error == "" {
		t.Fatalf("expected error code %s, got %+v", status.Reason, result)
	}
}

func TestTemporarySessionDoesNotExposeUI(t *testing.T) {
	got, err := agentFeatures(context.Background(), nil, false)
	if err != nil {
		t.Fatal(err)
	}
	statuses, err := capability.Decode(got)
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 3 {
		t.Fatalf("unexpected temporary features: %+v", statuses)
	}
}
