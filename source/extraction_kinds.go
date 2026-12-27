package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
)

// What to extract, as ticked on the page. Every request a page leads to is
// still queued; those of kinds not ticked are parked, not dropped. Ticking a
// kind later lets its parked requests run, without fetching again the pages
// that led to them.
const (
	kindCompanies  = "companies"
	kindContacts   = "contacts"
	kindCandidates = "candidates"
	kindJobs       = "jobs"
	kindPlacements = "placements"
	kindNotes      = "notes"
	kindFiles      = "files"
	kindOther      = "other"

	statusPending = "pending"
	statusParked  = "parked"
)

var allKinds = []string{kindCompanies, kindContacts, kindCandidates, kindJobs, kindPlacements, kindNotes, kindFiles, kindOther}

// kindNeeds is what HyPlug needs to make a kind live: a contact or job goes
// on its company, a placement on its job. The page ticks these too.
var kindNeeds = map[string][]string{
	kindContacts:   {kindCompanies},
	kindJobs:       {kindCompanies},
	kindPlacements: {kindJobs, kindCompanies},
}

// chosenKinds checks the kinds ticked and adds those they need, in order.
func chosenKinds(ticked []string) ([]string, error) {
	chosen := map[string]bool{}
	for _, k := range ticked {
		if !slices.Contains(allKinds, k) {
			return nil, errors.New("Unknown record type. Reload the page and tick again.")
		}
		chosen[k] = true
		for _, need := range kindNeeds[k] {
			chosen[need] = true
		}
	}
	var out []string
	records := false
	for _, k := range allKinds {
		if chosen[k] {
			out = append(out, k)
			records = records || k != kindFiles
		}
	}
	if !records {
		return nil, errors.New("Tick at least one kind of record. Files come with the records they belong to.")
	}
	return out, nil
}

// isSmallList reports a route of definitions, not records: dropdown values,
// custom field names and question forms. They always come along.
func isSmallList(r ExtractRoute) bool {
	switch r.Family {
	case "Taxonomy, workflow and lookup definitions", "Custom-field definitions", "Activity forms and question definitions":
		return true
	}
	return false
}

// routeKinds are the kinds that must all be ticked for a route to be read:
// none for the small lists every record points at (dropdown values, custom
// field definitions, users), and both the record's and "files" for a file.
func routeKinds(r ExtractRoute) []string {
	var kinds []string
	switch r.Family {
	case "Files and attachments", "Photos, logos and videos":
		kinds = append(kinds, kindFiles)
	}
	if isSmallList(r) {
		return nil
	}
	switch r.Path {
	case "/jobs/{jobId}/invoices", "/jobs/{jobId}/invoices/{invoiceId}", "/jobs/{jobOrderId}/ratecard":
		return append(kinds, kindPlacements)
	}
	switch r.Root {
	case "users", "usergroups", "useroffices":
		return kinds
	case "companies":
		return append(kinds, kindCompanies)
	case "contacts":
		return append(kinds, kindContacts)
	case "candidates", "floats":
		return append(kinds, kindCandidates)
	case "jobs", "jobads", "jobboards", "applications", "submissions", "interviews", "requisitions":
		return append(kinds, kindJobs)
	case "placements":
		return append(kinds, kindPlacements)
	case "notes":
		return append(kinds, kindNotes)
	}
	return append(kinds, kindOther)
}

// routeChosen reports whether a route is read with these kinds ticked (nil:
// everything, as extractions made before the choice are).
func routeChosen(r ExtractRoute, kinds []string) bool {
	if kinds == nil {
		return true
	}
	for _, k := range routeKinds(r) {
		if !slices.Contains(kinds, k) {
			return false
		}
	}
	return true
}

// parkedRoutes are the paths of the routes not read with these kinds ticked.
func parkedRoutes(routes []ExtractRoute, kinds []string) map[string]bool {
	parked := map[string]bool{}
	for _, r := range routes {
		if !routeChosen(r, kinds) {
			parked[r.Path] = true
		}
	}
	return parked
}

// park marks the tasks whose routes are not read now, before they are queued.
func park(tasks []ExtractTask, parked map[string]bool) {
	for i := range tasks {
		if parked[tasks[i].Route] {
			tasks[i].Status = statusParked
		}
	}
}

func queuedStatus(t ExtractTask) string {
	if t.Status == statusParked {
		return statusParked
	}
	return statusPending
}

// chosen are the kinds an extraction was last started with (nil: everything).
func (s *Store) chosen(id int64) ([]string, error) {
	var raw []byte
	err := s.db.QueryRow(`SELECT kinds FROM extract_kinds WHERE extraction_id=?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var kinds []string
	return kinds, json.Unmarshal(raw, &kinds)
}

// choose keeps the kinds ticked for an extraction, parks its waiting
// requests of other kinds and lets those of the ticked kinds run.
func (s *Store) choose(id int64, kinds []string, routes []ExtractRoute) error {
	encoded, err := json.Marshal(kinds)
	if err != nil {
		return err
	}
	off := []string{}
	for path := range parkedRoutes(routes, kinds) {
		off = append(off, path)
	}
	list, err := json.Marshal(off)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO extract_kinds(extraction_id,kinds) VALUES(?,?) ON CONFLICT(extraction_id) DO UPDATE SET kinds=excluded.kinds`, id, encoded); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE extract_tasks SET status='pending' WHERE extraction_id=? AND status='parked' AND route NOT IN (SELECT value FROM json_each(?))`, id, string(list)); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE extract_tasks SET status='parked' WHERE extraction_id=? AND status='pending' AND route IN (SELECT value FROM json_each(?))`, id, string(list)); err != nil {
		return err
	}
	return tx.Commit()
}
