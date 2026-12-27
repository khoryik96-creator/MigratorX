package main

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestEveryRouteBelongsToAKindOrAlwaysComes(t *testing.T) {
	for _, r := range extractionRoutes() {
		for _, k := range routeKinds(r) {
			if !slices.Contains(allKinds, k) {
				t.Errorf("%s has unknown kind %q", r.Path, k)
			}
		}
		if !routeChosen(r, allKinds) || !routeChosen(r, nil) {
			t.Errorf("%s is left out when everything is ticked", r.Path)
		}
	}
	for path, want := range map[string]string{
		"/companies": "companies", "/companies/{companyId}/addresses": "companies", "/contacts/{contactId}": "contacts",
		"/candidates/{candidateId}": "candidates", "/applications": "jobs", "/jobs/{jobId}/invoices": "placements",
		"/notes": "notes", "/candidates/attachments": "files candidates", "/candidates/{candidateId}/attachments/{attach}": "files candidates",
		"/notes/{noteId}/attachments/{attachmentId}": "files notes", "/folders": "other", "/opportunities/{opportunityId}/notes": "other",
		"/users": "", "/users/{userId}/photo": "files", "/countries": "", "/candidates/lists/source": "", "/contacts/fields/custom": "",
	} {
		got := routesFor(path)
		if len(got) != 1 || strings.Join(routeKinds(got[0]), " ") != want {
			t.Errorf("%s: want kinds %q, got %v", path, want, got)
		}
	}
}

func TestChosenKindsBringWhatTheyNeed(t *testing.T) {
	for in, want := range map[string]string{"companies": "companies", "contacts": "companies contacts", "placements files": "companies jobs placements files"} {
		got, err := chosenKinds(strings.Fields(in))
		if err != nil || strings.Join(got, " ") != want {
			t.Errorf("%s: %v %v", in, got, err)
		}
	}
	for _, bad := range [][]string{{}, {"files"}, {"companies", "salaries"}} {
		if _, err := chosenKinds(bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

// fetches runs an extraction and counts the requests made, by path.
func fetches(t *testing.T, s *Store, id int64) map[string]int {
	t.Helper()
	seen := map[string]int{}
	transport := roundTrip(func(r *http.Request) (*http.Response, error) {
		seen[strings.TrimPrefix(r.URL.Path, "/v2")]++
		return demoExtraction(r)
	})
	if err := extract(context.Background(), s, clientFor(&http.Client{Transport: transport}), id, extractionRoutes(), func(string) {}); err != nil {
		t.Fatal(err)
	}
	return seen
}

func TestTickingMoreLaterFetchesOnlyWhatIsNew(t *testing.T) {
	const cv = "/candidates/7/attachments/9007199254740993"
	s := testStore(t)
	run := func(resume bool, kinds ...string) map[string]int {
		t.Helper()
		id, err := s.BeginExtraction("source", resume)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.choose(id, kinds, extractionRoutes()); err != nil {
			t.Fatal(err)
		}
		return fetches(t, s, id)
	}
	first := run(false, kindCompanies)
	if first["/companies/9"] != 1 || first["/users"] == 0 || first["/candidates/lists/source"] == 0 {
		t.Fatal("companies or the small lists missing", first)
	}
	for path := range first {
		if path == "/candidates" || path == "/jobs" || path == "/notes" || path == "/contacts" || strings.Contains(path, "attachments") {
			t.Error("fetched though not ticked:", path)
		}
	}
	report, err := s.extractionReport()
	if err != nil {
		t.Fatal(err)
	}
	if sum := report.Summary; sum.Parked == 0 || sum.Pending != 0 || !slices.Equal(sum.Kinds, []string{kindCompanies}) {
		t.Fatalf("what waits is not told: %+v", sum)
	}
	if report.Scope[0].Status != "not_ticked" || report.Scope[7].Status == "not_ticked" {
		t.Fatal("coverage wrong", report.Scope[0].Status, report.Scope[7].Status)
	}

	second := run(true, kindCompanies, kindCandidates)
	if second["/companies/9"] != 0 || second["/companies"] != 0 {
		t.Fatal("saved companies fetched again")
	}
	if second["/candidates/7"] != 1 || second[cv] != 0 {
		t.Fatal("candidates without files expected", second)
	}

	// The candidate pages are saved already: their files still come.
	third := run(true, kindCompanies, kindCandidates, kindFiles)
	if third["/candidates/7"] != 0 || third[cv] != 1 {
		t.Fatal("files ticked later missing", third)
	}

	// In all, exactly what one run of everything makes.
	run(true, allKinds...)
	all := testStore(t)
	id, err := all.BeginExtraction("source", false)
	if err != nil {
		t.Fatal(err)
	}
	fetches(t, all, id)
	a, b := collectedPaths(t, s), collectedPaths(t, all)
	if !slices.Equal(a, b) {
		t.Fatalf("in steps %d saved requests, at once %d", len(a), len(b))
	}
}

func collectedPaths(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.db.Query(`SELECT path FROM extract_tasks WHERE status='collected' ORDER BY path`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

// An extraction of everything, made before the choice, can be narrowed: its
// waiting requests of other kinds are set aside, not lost or called gaps.
func TestNarrowingAnExtractionUnderWay(t *testing.T) {
	s := testStore(t)
	id, err := s.BeginExtraction("source", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EnqueueTasks(seedTasks(id, extractionRoutes())); err != nil {
		t.Fatal(err)
	}
	before, err := s.ExtractionStatus()
	if err != nil || before.Kinds != nil || before.Parked != 0 {
		t.Fatal(before, err)
	}
	if err := s.choose(id, []string{kindCompanies, kindContacts}, extractionRoutes()); err != nil {
		t.Fatal(err)
	}
	after, err := s.ExtractionStatus()
	if err != nil || after.Pending+after.Parked != before.Pending || after.Parked == 0 || after.Gaps != 0 {
		t.Fatalf("%+v %v", after, err)
	}
	if seen := fetches(t, s, id); seen["/candidates"] != 0 || seen["/contacts"] == 0 {
		t.Fatal(seen)
	}
}
