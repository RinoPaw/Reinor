package main

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// Same synthetic job, three clients' policies on the candidate gateway.
// Stopwatches count from the first submit to confirmed completion. Includes
// the fixed 200 ms polling intervals, but no artificial network round trips.
func TestOwnerWaitBoundary(t *testing.T) {
	if os.Getenv("REINOR_LAB_BOUNDARY") != "1" {
		t.Skip("opt-in timing experiment")
	}
	for i, ms := range []int{80, 320, 470, 530, 670, 920, 1220} {
		t.Run(fmt.Sprint(ms), func(t *testing.T) {
			l := newHandoffLab(t, t.TempDir())
			a, b := l.client("submitter"), l.client("observer")
			c := l.connect()

			for j := 0; j < 3; j++ {
				policy := []string{"poll", "submit", "follow"}[(i+j)%3]
				done := l.completeAfter(c, time.Duration(ms)*time.Millisecond, "ready")
				args := labRequest(fmt.Sprintf("test-boundary-%s-%03d", policy, ms))
				if policy != "poll" {
					args["wait_ms"] = 500
				}
				start := time.Now()
				res := a.op("task.submit", args)
				first := time.Since(start).Milliseconds()
				id := res["task_id"]
				calls := 1
				for res["status"] != "succeeded" && calls < 15 {
					q := handoffObj{"task_id": id}
					if policy == "follow" {
						q["wait_ms"] = 500
					} else {
						time.Sleep(200 * time.Millisecond)
					}
					res = b.op("task.inspect", q)
					calls++
				}
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				if res["task_id"] != id || res["stdout"] != "ready" || res["status"] != "succeeded" {
					t.Fatal(res)
				}
				t.Logf("sample %d,%s,%d,%d,%d", ms, policy, calls, first, time.Since(start).Milliseconds())
			}
		})
	}
}
