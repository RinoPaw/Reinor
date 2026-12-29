package ui

import "testing"

func TestForegroundGuards(t *testing.T) {
	zero := 0
	for _, bad := range []Command{
		{Op: "tap", Request: Request{Device: "a", Package: "app", Text: "next"}},
		{Op: "tap", Request: Request{Device: "a", Package: "app", Window: &zero, Text: "next", X: &zero, Y: &zero}},
		{Op: "swipe", Request: Request{Device: "a", Package: "app", Window: &zero, X: &zero, Y: &zero}},
		{Op: "input", Request: Request{Device: "a", Package: "app", Window: &zero, Resource: "field"}},
		{Op: "wait", Request: Request{Device: "a", Package: "app", WaitMS: 1}},
		{Op: "key", Request: Request{Device: "a", Package: "app", Window: &zero, Key: "POWER"}},
		{Op: "capture", Request: Request{Device: "a", MaxWidth: -1}},
		{Op: "probe", Request: Request{Device: "a"}},
	} {
		if bad.Validate() == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	good := Command{Op: "tap", Request: Request{Device: "a", Package: "app", Window: &zero, X: &zero, Y: &zero, WaitText: "next"}}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
}
