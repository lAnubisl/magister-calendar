package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

type changeCalendar struct {
	failAt string
	calls  []string
}

func (c *changeCalendar) List(context.Context, time.Time, time.Time) ([]Event, error) {
	return nil, nil
}

func (c *changeCalendar) change(action string) error {
	c.calls = append(c.calls, action)
	if action == c.failAt {
		return errors.New("calendar write failed")
	}
	return nil
}

func (c *changeCalendar) Create(context.Context, Event) error  { return c.change("Created") }
func (c *changeCalendar) Update(context.Context, Event) error  { return c.change("Updated") }
func (c *changeCalendar) Delete(context.Context, string) error { return c.change("Deleted") }

func TestApplyPlanLogsSuccessfulChanges(t *testing.T) {
	location, err := time.LoadLocation("Europe/Amsterdam")
	if err != nil {
		t.Fatal(err)
	}
	plan := Plan{
		Create: []Event{{ID: "new", Summary: "Mathematics", Start: EventTime{DateTime: "2026-11-02T23:30:00Z"}}},
		Update: []Event{{ID: "changed", Summary: "English", Start: EventTime{DateTime: "2026-11-03T08:00:00+01:00"}}},
		Delete: []Event{{ID: "old", Summary: "Study day", Start: EventTime{Date: "2026-11-04"}}},
	}
	for _, test := range []struct {
		failAt string
		logged int
		calls  int
	}{
		{"", 3, 3}, {"Created", 0, 1}, {"Updated", 1, 2}, {"Deleted", 2, 3},
	} {
		name := test.failAt
		if name == "" {
			name = "success"
		}
		t.Run(name, func(t *testing.T) {
			var output bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&output, nil))
			calendar := &changeCalendar{failAt: test.failAt}
			err := applyPlan(context.Background(), calendar, plan, logger, location)
			if (err != nil) != (test.failAt != "") {
				t.Fatalf("unexpected apply error: %v", err)
			}
			if len(calendar.calls) != test.calls {
				t.Fatalf("calls = %v, want %d", calendar.calls, test.calls)
			}
			decoder := json.NewDecoder(&output)
			for i, want := range []struct {
				action, date, subject, id string
			}{
				{"Created", "2026-11-03", "Mathematics", "new"},
				{"Updated", "2026-11-03", "English", "changed"},
				{"Deleted", "2026-11-04", "Study day", "old"},
			} {
				if i >= test.logged {
					break
				}
				var record map[string]any
				if err := decoder.Decode(&record); err != nil {
					t.Fatal(err)
				}
				if record["msg"] != want.action+": "+want.date+" "+want.subject || record["date"] != want.date || record["subject"] != want.subject || record["event_id"] != want.id || record["action"] != strings.ToLower(want.action) {
					t.Fatalf("unexpected change log: %v", record)
				}
			}
			if decoder.More() {
				t.Fatal("logged an unsuccessful or unattempted change")
			}
		})
	}
}
