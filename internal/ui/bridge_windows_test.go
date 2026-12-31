package ui

import (
	"context"
	"encoding/json"
	"github.com/RinoPaw/Reinor/internal/desktop"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestWindowPolicyAndEmbeddedBridge(t *testing.T) {
	// Build and paint the real embedded marker off-screen even on a CI runner
	// without an interactive desktop. No application window or input is needed.
	t.Run("marker", func(t *testing.T) {
		start, end := strings.Index(script, "Add-Type -ReferencedAssemblies"), strings.Index(script, "\n'@")
		if start < 0 || end <= start {
			t.Fatal("missing marker type definition")
		}
		probe := `$ErrorActionPreference='Stop'
Add-Type -AssemblyName System.Windows.Forms,System.Drawing
__MARK__
$m=New-Object ClickMarker
try{
$m.ClientSize=New-Object Drawing.Size(56,56)
$fl=[Reflection.BindingFlags]'NonPublic,Instance'
$style=$m.GetType().GetProperty('CreateParams',$fl).GetValue($m,$null).ExStyle
if(($style -band 0x080800a0) -ne 0x080800a0 -or !$m.GetType().GetProperty('ShowWithoutActivation',$fl).GetValue($m,$null) -or $m.ShowInTaskbar){throw 'styles'}
$bmp=New-Object Drawing.Bitmap(56,56)
try{
$m.DrawToBitmap($bmp,$m.ClientRectangle)
if($m.Visible -or $bmp.GetPixel(0,0).ToArgb() -ne [Drawing.Color]::Magenta.ToArgb() -or $bmp.GetPixel(37,37).ToArgb() -eq [Drawing.Color]::Magenta.ToArgb()){throw 'drawing'}
'PASS: off-screen paint and window styles'
}finally{$bmp.Dispose()}
}finally{$m.Dispose()}`
		cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", strings.Replace(probe, "__MARK__", script[start:end+3], 1))
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "PASS:") {
			t.Fatalf("marker check: %v %s", err, out)
		}
	})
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
