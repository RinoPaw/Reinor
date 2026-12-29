package ui

import (
	"context"
	"encoding/json"
	"github.com/RinoPaw/Reinor/internal/desktop"
	"testing"
	"time"
)

func TestWindowPolicyAndEmbeddedBridge(t *testing.T) {
	t.Setenv("REINOR_WINDOWS_UI", "")
	if _, _, e := Window(context.Background(), WindowRequest{Op: "list"}); e == nil {
		t.Fatal("not enabled")
	}
	t.Setenv("REINOR_WINDOWS_UI", "1")
	if _, _, e := Window(context.Background(), WindowRequest{Op: "capture", Window: 123}); e == nil {
		t.Fatal("missing PID")
	}
	if !desktop.Capability().Available {
		t.Skip("interactive desktop unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	b, _, err := Window(ctx, WindowRequest{Op: "list", Package: "ReinorSyntheticTestNoSuchApp"})
	var view struct {
		Units string `json:"units"`
	}
	if err != nil || json.Unmarshal(b, &view) != nil || view.Units != "physical_px" {
		t.Fatalf("embedded bridge failed: %s %v", b, err)
	}
}
