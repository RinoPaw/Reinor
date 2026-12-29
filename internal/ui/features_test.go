package ui

import (
	"testing"

	"github.com/RinoPaw/Reinor/internal/capability"
)

const granted = `
 android.permission.READ_FRAME_BUFFER: granted=true
 android.permission.RETRIEVE_WINDOW_CONTENT: granted=true, flags=[ SYSTEM_FIXED ]
 android.permission.INJECT_EVENTS: granted=true`

func TestAndroidFeatures(t *testing.T) {
	for _, tc := range []struct {
		uid            int
		launcher       bool
		dump, id, want string
	}{
		{2000, true, granted, captureID, ""},
		{2000, true, granted, observeID, ""},
		{2000, true, granted, inputID, ""},
		{2000, true, granted, injectID, ""},
		{0, true, granted, capability.UI, "SHELL_UID_REQUIRED"},
		{10143, true, granted, captureID, "SHELL_UID_REQUIRED"},
		{2000, false, granted, capability.UI, "APP_PROCESS_UNAVAILABLE"},
		{2000, true, "", injectID, "PERMISSION_UNKNOWN"},
		{2000, true, "android.permission.INJECT_EVENTS: granted=false", injectID, "INJECT_EVENTS_DENIED"},
		{2000, true, "android.permission.INJECT_EVENTS: granted=false", capability.UI, ""},
	} {
		var o observations
		statuses := o.statuses(tc.uid, tc.launcher, tc.dump)
		if _, err := capability.Encode(statuses); err != nil {
			t.Fatal(err)
		}
		st, found := capability.Find(statuses, tc.id)
		if !found || st.Reason != tc.want || st.Available != (tc.want == "") {
			t.Errorf("%+v => %+v", tc, st)
		}
	}
}
func TestIndependentUIPermissions(t *testing.T) {
	var o observations
	x := 1
	tap := Command{Op: "tap", Request: Request{X: &x}}
	o.record(tap, []byte(`{"error":"INJECTION_DENIED"}`))
	o.record(Command{Op: "tap"}, []byte(`{"action_accepted":true}`))
	o.record(Command{Op: "observe"}, []byte(`{"error":"NO_ACTIVE_WINDOW"}`))
	for _, st := range o.statuses(2000, true, granted) {
		if st.Available == (st.ID == injectID) {
			t.Fatal(st)
		}
	}
	o.record(tap, []byte(`{"action_accepted":true}`))
	o.record(Command{Op: "observe", Request: Request{Screenshot: true}}, []byte(`{"error":"CAPTURE_DENIED"}`))
	for _, st := range o.statuses(2000, true, granted) {
		if st.Available == (st.ID == captureID) {
			t.Fatal(st)
		}
	}
}

func TestBackendEvidenceAndRecovery(t *testing.T) {
	var obs observations
	base := obs.statuses(2000, true, granted)
	initial, _ := capability.Find(base, injectID)
	if initial.Evidence != "estimate" || initial.VerifiedAt != "" || initial.Backend != "UiAutomation.injectInputEvent" || obs.measurements() != nil {
		t.Fatal(initial)
	}
	x := 1
	c := Command{Op: "tap", Request: Request{X: &x}}
	obs.record(c, []byte(`{"error":"INJECTION_DENIED"}`))
	rejected, err := capability.Decode(obs.measurements())
	if err != nil || len(rejected) != 1 || rejected[0].VerifiedAt == "" || rejected[0].Available {
		t.Fatal(rejected, err)
	}
	obs.record(c, []byte(`{"action_accepted":true,"error":"WAIT_TIMEOUT"}`))
	latest := obs.statuses(2000, true, granted)
	st, _ := capability.Find(MergeMeasurements(latest, rejected), injectID)
	if !st.Available || st.Evidence != "observed" || st.Reason != "" {
		t.Fatal(st)
	}
	foreign := rejected[0]
	foreign.Backend = "shell.input"
	foreign.VerifiedAt = "2099-01-01T00:00:00Z"
	st, _ = capability.Find(MergeMeasurements(latest, []capability.Status{foreign}), injectID)
	if !st.Available {
		t.Fatal("mixed up shell and UiAutomation evidence")
	}
}
