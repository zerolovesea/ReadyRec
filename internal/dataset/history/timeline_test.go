package history

import (
	"testing"
	"time"
)

func TestAssignmentReplay(t *testing.T) {
	bindings := []Version{
		{Start: 10, Known: 20, Revision: 1, Value: "A"},
		{Start: 10, Known: 50, Revision: 2, Stop: 29, Value: "A"},
		{Start: 29, Known: 60, Revision: 1, Value: "B"},
		{Start: 29, Known: 65, Revision: 2, Value: "B"},
	}
	e := Event{Subject: "number", At: 30, Known: 35, Item: "100", Action: "study"}
	assigned, err := Assign(e, bindings, 80)
	if err != nil || len(assigned) != 2 {
		t.Fatal(assigned, err)
	}
	var p Prepare
	p.Samples.Positive = []string{"study"}
	p.Source.Days = 1
	for _, check := range []struct {
		when int64
		want string
	}{{34, ""}, {35, "A"}, {49, "A"}, {50, ""}, {59, ""}, {60, "B"}, {70, "B"}} {
		var got string
		for _, a := range assigned {
			if len(p.Positive([]Event{a}, check.when, check.when, 30)) > 0 {
				got += a.Subject
			}
		}
		if got != check.want {
			t.Fatal(check, got)
		}
	}
	bindings = append(bindings, Version{Start: 25, Known: 48, Revision: 1, Value: "conflict"})
	if _, err = Assign(e, bindings, 80); err == nil {
		t.Fatal("overlap accepted")
	}
}

func TestSessionsAcrossMidnight(t *testing.T) {
	var p Prepare
	p.Source.Days = 1
	p.Samples.Positive = []string{"study"}
	minute := time.Minute.Microseconds()
	start := time.Date(2026, 12, 14, 23, 59, 0, 0, time.UTC).UnixMicro()
	events := []Event{
		{At: start, Item: "A", Action: "study"},
		{At: start + 2*minute, Item: "A", Action: "study"},
		{At: start + 32*minute, Item: "A", Action: "study"},
	}
	positive := p.Positive(events, start+40*minute, start+40*minute, 30)
	if len(positive) != 2 || positive[0].Session == positive[1].Session {
		t.Fatal(positive)
	}
}

func TestLastObservation(t *testing.T) {
	values := []Version{{Start: 540, Known: 545, Revision: 1, Value: "8"}, {Start: 570, Known: 575, Revision: 1, Value: "12"}, {Start: 570, Known: 630, Revision: 2, Value: "15"}, {Start: 570, Known: 660, Revision: 3, Value: ""}}
	for _, tc := range []struct {
		at   int64
		want string
	}{{600, "12"}, {630, "15"}, {660, ""}} {
		v, found, err := Select(values, tc.at, tc.at, "latest", 0)
		if !found || err != nil || v.Value != tc.want {
			t.Fatal(tc, v, found, err)
		}
	}
	if _, found, _ := Select(values, 570+120*1e6, 800, "latest", 120); found {
		t.Fatal("ttl inclusive")
	}
}
