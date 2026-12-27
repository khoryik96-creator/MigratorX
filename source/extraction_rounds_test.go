package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func blobCount(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM blobs`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestCatchingUpKeepsOnlyWhatIsNewOrChanged(t *testing.T) {
	smallChecks(t)
	s := testStore(t)
	b := &bigAccount{n: 230}
	if _, err := runBig(t, s, b, false); err != nil {
		t.Fatal(err)
	}
	// Someone whose own record was asked for (in the sample), and someone not.
	pick := func(where string) (id int) {
		if err := s.db.QueryRow(`SELECT json_extract(CAST(bindings AS TEXT),'$.candidateId') FROM extract_tasks WHERE route='/candidates/{candidateId}' AND ` + where + ` LIMIT 1`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	sampled, covered := pick(`status='collected'`), pick(`status='covered'`)
	b.renamed = map[int]string{sampled: "Renamed <A&B>", covered: "Renamed too"}
	b.counted = 9 // only counts moved for everyone else: no change
	b.n = 231     // one more person, with a CV and an application
	before := blobCount(t, s)

	if err := s.startRound("source", nil, bigRoutes()); err != nil {
		t.Fatal(err)
	}
	report, err := runBig(t, s, b, true)
	if err != nil {
		t.Fatal(err)
	}
	sum := report.Summary
	if sum.Round != 1 || sum.Added != 3 || sum.Changed != 2 || sum.Pending != 0 {
		t.Fatalf("%+v", sum)
	}
	for route, want := range map[string]int{
		"/candidates": 3, "/candidates/attachments": 3,
		"/candidates/#":               1, // the one HyPlug would else take the old answer of
		"/candidates/#/attachments/#": 1, // the new CV
	} {
		if got := b.asked[route]; got != want {
			t.Errorf("%s: asked %d times, want %d", route, got, want)
		}
	}
	// The page saved holds the changed records only, as sent.
	var blob string
	if err := s.db.QueryRow(`SELECT blob_id FROM extract_tasks WHERE route='/candidates' AND round=1 AND path LIKE ? AND blob_id IS NOT NULL`, "%Offset=200%").Scan(&blob); err != nil {
		t.Fatal(err)
	}
	page, err := s.savedJSON(blob)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range collectionItems(page) {
		id := scalarID(row.(map[string]any)["candidateId"])
		if id != "231" && id != strconv.Itoa(sampled) && id != strconv.Itoa(covered) {
			t.Error("unchanged record saved again", id)
		}
	}
	f, err := s.OpenBlob(blobOf(t, s, sampled))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(f)
	f.Close()
	if !strings.Contains(string(raw), `Renamed \u003cA\u0026B\u003e`) {
		t.Error("changed record not saved as sent")
	}
	// HyPlug takes a candidate's own answer over a list's, then the newest.
	for id, name := range b.renamed {
		var blob, pointer string
		if err := s.db.QueryRow(`SELECT r.blob_id,r.pointer FROM extract_records r JOIN extract_fetches f ON f.blob_id=r.blob_id JOIN extract_tasks t ON t.id=f.task_id
			WHERE r.entity='candidates' AND r.source_id=? AND ((t.route='/candidates/{candidateId}' AND r.pointer='') OR (t.route='/candidates' AND r.pointer LIKE '/items/%'))
			ORDER BY t.route='/candidates/{candidateId}' DESC, f.id DESC LIMIT 1`, strconv.Itoa(id)).Scan(&blob, &pointer); err != nil {
			t.Fatal(err)
		}
		body, err := s.savedJSON(blob)
		if err != nil {
			t.Fatal(err)
		}
		if at, ok := strings.CutPrefix(pointer, "/items/"); ok {
			i, _ := strconv.Atoi(at)
			body = collectionItems(body)[i]
		}
		if got := body.(map[string]any)["firstName"]; got != name {
			t.Errorf("HyPlug would take %v, not %q", got, name)
		}
	}
	if saved := blobCount(t, s) - before; saved > 15 {
		t.Error("saved far more than the difference", saved)
	}

	// Nothing happened since: nothing is saved, so nothing is sent again.
	before = blobCount(t, s)
	if err := s.startRound("source", nil, bigRoutes()); err != nil {
		t.Fatal(err)
	}
	if report, err = runBig(t, s, b, true); err != nil {
		t.Fatal(err)
	}
	if now := blobCount(t, s); report.Summary.Round != 2 || report.Summary.Added+report.Summary.Changed != 0 || now > before+4 {
		t.Fatalf("%d -> %d %+v", before, now, report.Summary)
	}
}

func blobOf(t *testing.T, s *Store, candidate int) string {
	t.Helper()
	var blob string
	if err := s.db.QueryRow(`SELECT blob_id FROM extract_items WHERE entity='candidates' AND source_id=?`, strconv.Itoa(candidate)).Scan(&blob); err != nil {
		t.Fatal(err)
	}
	return blob
}

// A file added to a company does not have to change the company.
func TestCatchingUpFindsNewFilesOfUnchangedRecords(t *testing.T) {
	s := testStore(t)
	files := `{"items":[{"attachmentId":1}],"totalCount":1}`
	var asked []string
	c := clientFor(&http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		path := strings.TrimPrefix(r.URL.Path, "/v2")
		asked = append(asked, path)
		switch path {
		case "/companies":
			return response(200, `{"items":[{"companyId":9,"name":"Same"}],"totalCount":1}`), nil
		case "/companies/9/attachments":
			return response(200, files), nil
		}
		return response(200, "terms"), nil
	})})
	routes := routesFor("/companies", "/companies/{companyId}/attachments", "/companies/{companyId}/attachments/{attach}")
	run := func(resume bool) {
		t.Helper()
		asked = nil
		id, err := s.BeginExtraction("source", resume)
		if err == nil {
			err = extract(context.Background(), s, c, id, routes, func(string) {})
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := s.startRound("source", nil, routes); !errors.Is(err, errListsUnread) {
		t.Fatal("caught up with nothing", err)
	}
	run(false)
	files = `{"items":[{"attachmentId":1},{"attachmentId":2}],"totalCount":2}`
	if err := s.startRound("source", nil, routes); err != nil {
		t.Fatal(err)
	}
	if err := s.startRound("source", nil, routes); !errors.Is(err, errListsUnread) {
		t.Fatal("two rounds at once", err)
	}
	run(true)
	if want := []string{"/companies", "/companies/9/attachments", "/companies/9/attachments/2"}; !slices.Equal(asked, want) {
		t.Fatal(asked)
	}
	if err := s.startRound("another account", nil, routes); err == nil || errors.Is(err, errListsUnread) {
		t.Fatal("account mixing accepted", err)
	}
}

func TestItemDigestSeesOwnChangesOnly(t *testing.T) {
	digest := func(raw string) string {
		v, err := decodePage([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		return itemDigest(v.(map[string]any))
	}
	base := digest(`{"candidateId":1,"name":"A","owner":{"userId":2,"phone":"1"},"links":{"a":1},"statistics":{"n":1},"status":{"statusId":3,"name":"New"}}`)
	for raw, same := range map[string]bool{
		`{"candidateId":1,"owner":{"userId":2,"phone":"2"},"name":"A","links":{},"statistics":{"n":2},"status":{"statusId":3,"name":"New"}}`: true,
		`{"candidateId":1,"name":"B","owner":{"userId":2},"status":{"statusId":3,"name":"New"}}`:                                             false,
		`{"candidateId":1,"name":"A","owner":{"userId":4},"status":{"statusId":3,"name":"New"}}`:                                             false,
		`{"candidateId":1,"name":"A","owner":{"userId":2},"status":{"statusId":3,"name":"Old"}}`:                                             false,
	} {
		if (digest(raw) == base) != same {
			t.Error(raw)
		}
	}
	if digest(`{"interviewId":1,"interviewee":{"applicationId":2,"rating":1}}`) == digest(`{"interviewId":1,"interviewee":{"applicationId":2,"rating":5}}`) {
		t.Error("a new rating is not seen")
	}
}
