package main

import (
	"context"
	"github.com/RinoPaw/Reinor/internal/upgrade"
	"reflect"
	"testing"
	"time"
)

func TestFleetOrder(t *testing.T) {
	states := map[string]upgrade.State{}
	var events []string
	c := coordinator{path: t.TempDir(), dispatch: func(_ context.Context, j upgrade.Job) (any, error) {
		if j.Action != "status" {
			events = append(events, j.Action+"/"+j.Device)
			states[j.Device] = upgrade.State{ID: j.ID, Phase: map[string]string{"plan": "planned", "stage": "staged", "apply": "committed"}[j.Action]}
		}
		return states[j.Device], nil
	}}
	c.run(campaign{Release: "r1", Devices: []string{"a", "b"}, Started: time.Now()})
	want := []string{"plan/a", "plan/b", "plan/", "stage/a", "stage/b", "stage/", "apply/a", "apply/b", "apply/"}
	if !reflect.DeepEqual(events, want) {
		t.Fatal(events)
	}
	if v, e := c.load(); e != nil || v.Phase != "committed" {
		t.Fatal(v, e)
	}
}
