package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type EventTime struct {
	Date     string `json:"date,omitempty"`
	DateTime string `json:"dateTime,omitempty"`
	Timezone string `json:"timeZone,omitempty"`
}
type Event struct {
	ID          string    `json:"id,omitempty"`
	Status      string    `json:"status,omitempty"`
	Summary     string    `json:"summary"`
	Description string    `json:"description"`
	Location    string    `json:"location"`
	Start       EventTime `json:"start"`
	End         EventTime `json:"end"`
}

func ownerKey(school string, person int64) string {
	h := sha256.Sum256([]byte(strings.ToLower(strings.TrimRight(school, "/")) + ":" + strconv.FormatInt(person, 10)))
	return hex.EncodeToString(h[:])
}
func eventID(owner string, id int64) string {
	h := sha256.Sum256([]byte(owner + ":" + strconv.FormatInt(id, 10)))
	return "m" + hex.EncodeToString(h[:])
}

var htmlTags = regexp.MustCompile(`(?s)<[^>]*>`)
var htmlBreaks = regexp.MustCompile(`(?i)<(?:br\s*/?|/p|/div)>`)

func plainText(s string) string {
	return strings.TrimSpace(html.UnescapeString(htmlTags.ReplaceAllString(htmlBreaks.ReplaceAllString(s, "\n"), "")))
}

func toEvent(a Appointment, owner string, location *time.Location) Event {
	var names []string
	for _, s := range a.Subjects {
		if s.Name != "" {
			names = append(names, s.Name)
		}
	}
	title := strings.Join(names, ", ")
	if title == "" {
		title = a.Title
	}
	if title == "" {
		title = "Magister appointment"
	}
	description := "Synced from Magister.\n" + a.Title
	for _, value := range []string{a.Content, a.Comment} {
		if text := plainText(value); text != "" {
			description += "\n\n" + text
		}
	}
	var teachers []string
	for _, teacher := range a.Teachers {
		if teacher.Name != "" {
			teachers = append(teachers, teacher.Name)
		}
	}
	if len(teachers) > 0 {
		description += "\n\nTeachers: " + strings.Join(teachers, ", ")
	}
	e := Event{ID: eventID(owner, a.ID), Status: "confirmed", Summary: title, Description: description, Location: a.Location}
	if a.AllDay {
		e.Start = EventTime{Date: a.Start.In(location).Format("2006-01-02")}
		e.End = EventTime{Date: a.End.In(location).Format("2006-01-02")}
	} else {
		e.Start = EventTime{DateTime: a.Start.UTC().Format(time.RFC3339Nano), Timezone: location.String()}
		e.End = EventTime{DateTime: a.End.UTC().Format(time.RFC3339Nano), Timezone: location.String()}
	}
	return e
}

func sameTime(a, b EventTime) bool {
	if a.Date != "" || b.Date != "" {
		return a.Date == b.Date && a.DateTime == b.DateTime
	}
	x, e1 := time.Parse(time.RFC3339Nano, a.DateTime)
	y, e2 := time.Parse(time.RFC3339Nano, b.DateTime)
	return e1 == nil && e2 == nil && x.Equal(y)
}
func sameManagedFields(a, b Event) bool {
	return a.Summary == b.Summary && a.Description == b.Description && a.Location == b.Location && a.Status != "cancelled" && sameTime(a.Start, b.Start) && sameTime(a.End, b.End)
}

type Plan struct {
	Create    []Event `json:"create"`
	Update    []Event `json:"update"`
	Delete    []Event `json:"delete"`
	Unchanged int     `json:"unchanged"`
}

func inWindow(e Event, from, to time.Time, location *time.Location) (bool, error) {
	var start time.Time
	var err error
	if e.Start.Date != "" {
		start, err = time.ParseInLocation("2006-01-02", e.Start.Date, location)
	} else {
		start, err = time.Parse(time.RFC3339Nano, e.Start.DateTime)
	}
	if err != nil {
		return false, errors.New("managed Google event has an invalid start; synchronization aborted")
	}
	return !start.Before(from) && start.Before(to), nil
}

type planOptions struct {
	owner      string
	from       time.Time
	to         time.Time
	location   *time.Location
	allowEmpty bool
	logger     *slog.Logger
}

func buildPlan(appointments []Appointment, existing []Event, options planOptions) (Plan, error) {
	plan := Plan{Create: []Event{}, Update: []Event{}, Delete: []Event{}}
	desired := map[string]Event{}
	cancelled := map[string]bool{}
	skipped := map[string]bool{}
	for _, a := range appointments {
		if a.ID <= 0 {
			continue
		}
		e := toEvent(a, options.owner, options.location)
		var reason string
		switch {
		case a.Start.IsZero() || a.End.IsZero():
			reason = "missing or malformed start or end"
		case !a.End.After(a.Start):
			reason = "end must be after start"
		case a.AllDay && e.End.Date <= e.Start.Date:
			reason = "all-day end must be on a later local date"
		}
		if reason != "" {
			options.logger.Warn("skipping appointment with invalid dates", "appointment_id", a.ID,
				"reason", reason, "start", a.Start, "end", a.End, "all_day", a.AllDay, "status", a.Status)
			skipped[e.ID] = true
			continue
		}
		inside, err := inWindow(e, options.from, options.to, options.location)
		if err != nil {
			return plan, err
		}
		if !inside {
			continue
		}
		if a.Status == 4 || a.Status == 5 {
			cancelled[e.ID] = true
			continue
		}
		desired[e.ID] = e
	}
	managed := map[string]Event{}
	for _, e := range existing {
		if e.Status != "cancelled" {
			if e.ID == "" {
				return plan, errors.New("Google returned an event without an ID")
			}
			managed[e.ID] = e
		}
	}
	for id, e := range desired {
		old, found := managed[id]
		if !found {
			plan.Create = append(plan.Create, e)
			continue
		}
		if sameManagedFields(old, e) {
			plan.Unchanged++
			continue
		}
		plan.Update = append(plan.Update, e)
	}
	for id, e := range managed {
		if _, ok := desired[id]; ok || skipped[id] {
			continue
		}
		inside, err := inWindow(e, options.from, options.to, options.location)
		if err != nil {
			return plan, err
		}
		if inside || cancelled[id] {
			plan.Delete = append(plan.Delete, e)
		}
	}
	if len(appointments) == len(skipped) && len(plan.Delete) > 0 && !options.allowEmpty {
		return plan, errors.New("Magister returned an empty timetable; allow_empty=false prevents removals")
	}
	for _, list := range [][]Event{plan.Create, plan.Update, plan.Delete} {
		sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	}
	return plan, nil
}

type CalendarProvider interface {
	List(context.Context, time.Time, time.Time) ([]Event, error)
	Create(context.Context, Event) error
	Update(context.Context, Event) error
	Delete(context.Context, string) error
}

func logEventChange(ctx context.Context, logger *slog.Logger, action string, event Event, location *time.Location) {
	date := event.Start.Date
	if date == "" {
		start, err := time.Parse(time.RFC3339Nano, event.Start.DateTime)
		if err == nil {
			date = start.In(location).Format("2006-01-02")
		} else {
			date = event.Start.DateTime
		}
	}
	logger.InfoContext(ctx, fmt.Sprintf("%s: %s %s", action, date, event.Summary),
		"action", strings.ToLower(action), "date", date, "subject", event.Summary, "event_id", event.ID)
}

func applyPlan(ctx context.Context, provider CalendarProvider, plan Plan, logger *slog.Logger, location *time.Location) error {
	// Never delete stale events if any preceding write fails.
	for _, e := range plan.Create {
		if err := provider.Create(ctx, e); err != nil {
			return fmt.Errorf("create event: %w", err)
		}
		logEventChange(ctx, logger, "Created", e, location)
	}
	for _, e := range plan.Update {
		if err := provider.Update(ctx, e); err != nil {
			return fmt.Errorf("update event: %w", err)
		}
		logEventChange(ctx, logger, "Updated", e, location)
	}
	for _, e := range plan.Delete {
		if err := provider.Delete(ctx, e.ID); err != nil {
			return fmt.Errorf("remove stale event: %w", err)
		}
		logEventChange(ctx, logger, "Deleted", e, location)
	}
	return nil
}
