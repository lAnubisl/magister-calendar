package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"time"
)

type Named struct {
	Name string `json:"Naam"`
	Code string `json:"Code"`
}
type Appointment struct {
	ID       int64     `json:"Id"`
	Start    time.Time `json:"Start"`
	End      time.Time `json:"Einde"`
	AllDay   bool      `json:"DuurtHeleDag"`
	Title    string    `json:"Omschrijving"`
	Location string    `json:"Lokatie"`
	Status   int       `json:"Status"`
	Content  string    `json:"Inhoud"`
	Comment  string    `json:"Opmerking"`
	Subjects []Named   `json:"Vakken"`
	Teachers []Named   `json:"Docenten"`
}
type Magister struct {
	BaseURL   string
	PersonID  int64
	Client    *http.Client
	Tokens    *TokenStore
	ChunkDays int
}

func (m *Magister) Fetch(ctx context.Context, from, to time.Time) ([]Appointment, error) {
	if !from.Before(to) {
		return nil, errors.New("date range must have a positive length")
	}
	byID := map[int64]Appointment{}
	for start := from; start.Before(to); {
		chunk := m.ChunkDays
		if chunk <= 0 {
			chunk = 7
		}
		end := start.AddDate(0, 0, chunk)
		if end.After(to) {
			end = to
		}
		query := url.Values{"van": {start.Format("2006-01-02")}, "tot": {end.AddDate(0, 0, -1).Format("2006-01-02")}}
		endpoint := fmt.Sprintf("%s/api/personen/%d/afspraken?%s", m.BaseURL, m.PersonID, query.Encode())
		var response struct {
			Items      json.RawMessage `json:"Items"`
			TotalCount *int            `json:"TotalCount"`
		}
		if err := authenticatedJSON(ctx, m.Client, m.Tokens, http.MethodGet, endpoint, nil, &response); err != nil {
			return nil, fmt.Errorf("fetch Magister %sâ€“%s: %w", start.Format("2006-01-02"), end.AddDate(0, 0, -1).Format("2006-01-02"), err)
		}
		if len(response.Items) == 0 || string(response.Items) == "null" {
			return nil, errors.New("Magister returned no Items collection; synchronization aborted")
		}
		var batch []appointmentRecord
		if json.Unmarshal(response.Items, &batch) != nil {
			return nil, errors.New("invalid Magister appointments response")
		}
		if response.TotalCount == nil || *response.TotalCount != len(batch) {
			return nil, errors.New("incomplete Magister response; synchronization aborted")
		}
		seen := map[int64]bool{}
		for _, record := range batch {
			a := record.Appointment
			if a.ID <= 0 {
				continue
			}
			if seen[a.ID] {
				return nil, errors.New("duplicate appointment ID in Magister response; synchronization aborted")
			}
			seen[a.ID] = true
			a.Start = appointmentTime(record.Start)
			a.End = appointmentTime(record.End)
			byID[a.ID] = a
		}
		start = end
	}
	result := make([]Appointment, 0, len(byID))
	for _, a := range byID {
		result = append(result, a)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Start.Before(result[j].Start) })
	return result, nil
}

// Decode dates separately so a malformed timestamp only affects its appointment.
type appointmentRecord struct {
	Appointment
	Start json.RawMessage `json:"Start"`
	End   json.RawMessage `json:"Einde"`
}

func appointmentTime(raw json.RawMessage) time.Time {
	var t time.Time
	if json.Unmarshal(raw, &t) != nil {
		return time.Time{}
	}
	return t
}
