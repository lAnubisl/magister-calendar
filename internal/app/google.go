package app

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"
)

const googleSendUpdatesNone = "?sendUpdates=none"

type GoogleCalendar struct {
	BaseURL, CalendarID string
	Client              *http.Client
	Tokens              TokenSource
}

func (g *GoogleCalendar) endpoint() string {
	return g.BaseURL + "/calendars/" + url.PathEscape(g.CalendarID) + "/events"
}

func (g *GoogleCalendar) List(ctx context.Context, from, to time.Time) ([]Event, error) {
	var result []Event
	page := ""
	seen := map[string]bool{}
	for {
		query := url.Values{
			"maxResults": {"2500"}, "showDeleted": {"false"}, "singleEvents": {"true"},
			"timeMin": {from.Format(time.RFC3339)}, "timeMax": {to.Format(time.RFC3339)},
		}
		if page != "" {
			query.Set("pageToken", page)
		}
		var response struct {
			Items []Event `json:"items"`
			Next  string  `json:"nextPageToken"`
		}
		if err := authenticatedJSON(ctx, g.Client, g.Tokens, http.MethodGet, g.endpoint()+"?"+query.Encode(), nil, &response); err != nil {
			return nil, err
		}
		result = append(result, response.Items...)
		page = response.Next
		if page == "" {
			return result, nil
		}
		if seen[page] {
			return nil, errors.New("Google repeated a page token; synchronization aborted")
		}
		seen[page] = true
	}
}

func (g *GoogleCalendar) Create(ctx context.Context, event Event) error {
	err := authenticatedJSON(ctx, g.Client, g.Tokens, http.MethodPost, g.endpoint()+googleSendUpdatesNone, event, nil)
	var he *HTTPError
	if errors.As(err, &he) && he.Status == 409 {
		var old Event
		if getErr := authenticatedJSON(ctx, g.Client, g.Tokens, http.MethodGet, g.endpoint()+"/"+event.ID, nil, &old); getErr != nil {
			return getErr
		}
		// Google can retain a tombstone after an earlier deletion of our stable ID.
		if sameManagedFields(old, event) {
			return nil
		}
		return g.Update(ctx, event)
	}
	return err
}

func (g *GoogleCalendar) Update(ctx context.Context, event Event) error {
	id := event.ID
	event.ID = ""
	return authenticatedJSON(ctx, g.Client, g.Tokens, http.MethodPatch, g.endpoint()+"/"+url.PathEscape(id)+googleSendUpdatesNone, event, nil)
}
func (g *GoogleCalendar) Delete(ctx context.Context, id string) error {
	err := authenticatedJSON(ctx, g.Client, g.Tokens, http.MethodDelete, g.endpoint()+"/"+url.PathEscape(id)+googleSendUpdatesNone, nil, nil)
	var he *HTTPError
	if errors.As(err, &he) && (he.Status == 404 || he.Status == 410) {
		return nil
	}
	return err
}
