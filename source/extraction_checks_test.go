package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// bigAccount answers as a JobAdder account of n candidates, each with one
// CV, one application and one note, and counts what it is asked.
type bigAccount struct {
	n      int
	odd    func(route string, id int) any // an answer other than expected (nil: none)
	mu     sync.Mutex
	asked  map[string]int // by route-like path, numbers as #
	busy   int
	most   int
	before func(path string) *http.Response
	// what people did since
	renamed map[int]string
	counted int
}

func (b *bigAccount) candidate(id int) map[string]any {
	c := map[string]any{"candidateId": id, "firstName": "Person", "updatedAt": "2026-01-01T00:00:00Z",
		"links": map[string]any{"self": "x", "videos": "x"}, "statistics": map[string]any{"applications": id + b.counted}}
	if name := b.renamed[id]; name != "" {
		c["firstName"], c["updatedAt"] = name, "2026-02-02T00:00:00Z"
	}
	if id%3 == 0 {
		c["skills"] = []any{map[string]any{"name": "Go"}}
	}
	if id%50 == 0 {
		c["links"].(map[string]any)["photo"] = "x"
	}
	return c
}

func (b *bigAccount) RoundTrip(r *http.Request) (*http.Response, error) {
	path := strings.TrimPrefix(r.URL.Path, "/v2")
	parts := strings.Split(path, "/")
	id := 0
	shape := make([]string, len(parts))
	for i, p := range parts {
		shape[i] = p
		if n, err := strconv.Atoi(p); err == nil {
			shape[i] = "#"
			if id == 0 {
				id = n
			}
		}
	}
	route := strings.Join(shape, "/")
	b.mu.Lock()
	b.asked[route]++
	b.busy++
	b.most = max(b.most, b.busy)
	b.mu.Unlock()
	defer func() { b.mu.Lock(); b.busy--; b.mu.Unlock() }()
	if b.before != nil {
		if res := b.before(path); res != nil {
			return res, nil
		}
	}
	answer := func(code int, v any) (*http.Response, error) {
		raw, _ := json.Marshal(v)
		return response(code, string(raw)), nil
	}
	if b.odd != nil {
		if v := b.odd(route, id); v != nil {
			return answer(200, v)
		}
	}
	page := func(item func(int) any) (*http.Response, error) {
		q := r.URL.Query()
		offset, _ := strconv.Atoi(q.Get("Offset"))
		limit, _ := strconv.Atoi(q.Get("Limit"))
		items := []any{}
		for i := offset + 1; i <= min(b.n, offset+limit); i++ {
			items = append(items, item(i))
		}
		return answer(200, map[string]any{"items": items, "totalCount": b.n, "links": map[string]any{"next": "x"}})
	}
	switch route {
	case "/candidates":
		return page(func(i int) any { return b.candidate(i) })
	case "/candidates/#":
		return answer(200, b.candidate(id))
	case "/candidates/#/skills":
		return answer(200, map[string]any{"candidateId": id, "items": b.candidate(id)["skills"]})
	case "/candidates/attachments":
		return page(func(i int) any { return map[string]any{"candidateId": i, "attachmentId": 1000 + i} })
	case "/candidates/#/attachments/#", "/applications/#/attachments/#":
		return response(200, "cv"), nil
	case "/candidates/#/photo":
		if id%50 == 0 {
			return response(200, "png"), nil
		}
		return response(404, ""), nil
	case "/candidates/#/videos":
		return answer(200, map[string]any{"items": []any{}, "totalCount": 0, "links": map[string]any{"next": "x"}})
	case "/candidates/#/payrollbilling":
		return response(403, ""), nil
	case "/applications":
		if r.URL.Query().Get("Active") == "false" {
			return answer(200, map[string]any{"items": []any{}, "totalCount": 0})
		}
		return page(func(i int) any {
			return map[string]any{"applicationId": i, "candidate": map[string]any{"candidateId": i}}
		})
	case "/applications/#":
		return answer(200, map[string]any{"applicationId": id, "candidate": map[string]any{"candidateId": id, "email": "more here"}})
	case "/applications/#/attachments":
		return answer(200, map[string]any{"items": []any{map[string]any{"attachmentId": 1000 + id}}, "totalCount": 1})
	}
	return answer(404, nil)
}

func smallChecks(t *testing.T) {
	old := checkSizes
	checkSizes.worth, checkSizes.random, checkSizes.largest = 30, 12, 4
	t.Cleanup(func() { checkSizes = old })
}

func bigRoutes() []ExtractRoute {
	return routesFor("/candidates", "/candidates/{candidateId}", "/candidates/{candidateId}/skills", "/candidates/{candidateId}/photo",
		"/candidates/{candidateId}/videos", "/candidates/{candidateId}/videos/{videoType}", "/candidates/{candidateId}/payrollbilling",
		"/candidates/attachments", "/candidates/{candidateId}/attachments/{attach}",
		"/applications", "/applications/{applicationId}", "/applications/{applicationId}/attachments", "/applications/{applicationId}/attachments/{attach}")
}

func runBig(t *testing.T, s *Store, b *bigAccount, resume bool) (ExtractionReport, error) {
	t.Helper()
	b.asked = map[string]int{}
	id, err := s.BeginExtraction("source", resume)
	if err != nil {
		t.Fatal(err)
	}
	c := clientFor(&http.Client{Transport: b})
	c.Pacer = newPacer(0, 0, time.Time{})
	c.LoadRetry, c.SaveRetry = s.RetryUntil, s.SetRetryUntil
	runErr := extract(context.Background(), s, c, id, bigRoutes(), func(string) {})
	report, err := s.extractionReport()
	if err != nil {
		t.Fatal(err)
	}
	return report, runErr
}

func outcomes(r ExtractionReport) map[string]Check {
	out := map[string]Check{}
	for _, c := range r.Checks {
		out[c.Route] = c
	}
	return out
}

func TestWhatTheListsHoldIsNotAskedForAgain(t *testing.T) {
	smallChecks(t)
	s := testStore(t)
	b := &bigAccount{n: 230}
	report, err := runBig(t, s, b, false)
	if err != nil {
		t.Fatal(err)
	}
	for route, want := range map[string]int{
		"/candidates":                 3, // pages
		"/candidates/#":               16,
		"/candidates/#/skills":        16,
		"/candidates/#/photo":         16 + 4, // and the four that link one
		"/candidates/#/videos":        16,
		"/candidates/#/videos/Other":  0,
		"/candidates/#/attachments/#": 230, // files are never skipped
		"/applications/#":             16,
		"/applications/#/attachments": 16,
	} {
		if got := b.asked[route]; got != want {
			t.Errorf("%s: asked %d times, want %d", route, got, want)
		}
	}
	if b.asked["/candidates/#/payrollbilling"] != 16 {
		t.Error("refused for all, yet asked", b.asked["/candidates/#/payrollbilling"])
	}
	checks := outcomes(report)
	if checks["/candidates/{candidateId}"].Outcome != "covered" || checks["/candidates/{candidateId}/payrollbilling"].Outcome != "denied" {
		t.Errorf("%+v", checks)
	}
	sum := report.Summary
	// 214 of each: the record, skills, videos, application and its files, and 210 photos.
	if sum.Pending != 0 || sum.Covered != 5*214+210 || sum.Files != 230+4+16 {
		t.Errorf("%+v", sum)
	}
	// Coming back asks for nothing that was settled.
	if report, err = runBig(t, s, b, true); err != nil {
		t.Fatal(err)
	}
	if b.asked["/candidates/#"] != 0 || b.asked["/candidates"] != 0 || b.asked["/candidates/#/payrollbilling"] != 16 || report.Summary.Covered != sum.Covered {
		t.Errorf("%v %+v", b.asked, report.Summary)
	}
}

// One surprise in the sample and every record of that route is fetched.
func TestAnythingNewInTheSampleFetchesAll(t *testing.T) {
	smallChecks(t)
	b := &bigAccount{n: 120}
	b.odd = func(route string, id int) any {
		switch {
		case route == "/candidates/#" && id%4 == 0:
			c := b.candidate(id)
			c["additionalInformation"] = "only here"
			return c
		case route == "/candidates/#/videos" && id%4 == 0:
			return map[string]any{"items": []any{map[string]any{"title": "Hello"}}, "totalCount": 1}
		case route == "/applications/#/attachments" && id%4 == 0:
			return map[string]any{"items": []any{map[string]any{"attachmentId": 5000 + id}}, "totalCount": 1}
		}
		return nil
	}
	s := testStore(t)
	report, err := runBig(t, s, b, false)
	if err != nil {
		t.Fatal(err)
	}
	for route, want := range map[string]int{
		"/candidates/#": 120, "/candidates/#/videos": 120, "/applications/#/attachments": 120,
		"/candidates/#/videos/Profile": 30, // where the list shows one
		"/candidates/#/skills":         16,
	} {
		if got := b.asked[route]; got != want {
			t.Errorf("%s: asked %d times, want %d", route, got, want)
		}
	}
	if c := outcomes(report)["/candidates/{candidateId}"]; c.Outcome != "fetch" || !slices.Equal(c.Fields, []string{"additionalInformation"}) {
		t.Errorf("%+v", c)
	}
}

// Skills the list never shows prove nothing about skills.
func TestAFieldTheListNeverCarriesIsFetched(t *testing.T) {
	smallChecks(t)
	b := &bigAccount{n: 60}
	b.odd = func(route string, id int) any {
		if route == "/candidates/#/skills" {
			return map[string]any{"items": []any{}}
		}
		return nil
	}
	if _, err := runBig(t, testStore(t), b, false); err != nil {
		t.Fatal(err)
	}
	if b.asked["/candidates/#/skills"] != 60 {
		t.Fatal(b.asked["/candidates/#/skills"])
	}
}

// Pages saved by an older version are looked through, not asked for again.
func TestListsSavedBeforeAreUsed(t *testing.T) {
	smallChecks(t)
	s := testStore(t)
	b := &bigAccount{n: 120, before: func(path string) *http.Response {
		if strings.Contains(path, "/candidates/") && !strings.HasSuffix(path, "attachments") {
			r := response(429, "")
			r.Header.Set("Retry-After", "86400")
			return r
		}
		return nil
	}}
	var cooldown *CooldownError
	if _, err := runBig(t, s, b, false); !errors.As(err, &cooldown) {
		t.Fatal("a day's wait did not stop the run", err)
	}
	if _, err := s.db.Exec(`DELETE FROM extract_items; DELETE FROM extract_item_pages; UPDATE extract_tasks SET rank=2 WHERE rank=1; DELETE FROM metadata WHERE key='retry_until'`); err != nil {
		t.Fatal(err)
	}
	b.before = nil
	report, err := runBig(t, s, b, true)
	if err != nil {
		t.Fatal(err)
	}
	if b.asked["/candidates"] != 0 || b.asked["/candidates/#"] != 16 || report.Summary.Gaps != 120+16 {
		t.Fatal(b.asked, report.Summary)
	}
}

func TestSeveralWorkersKeepGoingThroughThrottlingAndBadRecords(t *testing.T) {
	smallChecks(t)
	s := testStore(t)
	var mu sync.Mutex
	seen := map[string]int{}
	b := &bigAccount{n: 60}
	b.before = func(path string) *http.Response {
		b.mu.Lock()
		alone := b.most < 2
		b.mu.Unlock()
		if alone { // long enough for the other workers to come along
			time.Sleep(50 * time.Millisecond)
		}
		mu.Lock()
		defer mu.Unlock()
		seen[path]++
		if path == "/candidates/7/attachments/1007" { // broken for good
			return response(500, "")
		}
		if len(seen)%20 == 0 && seen[path] == 1 {
			r := response(429, "")
			r.Header.Set("Retry-After", "0")
			return r
		}
		return nil
	}
	report, err := runBig(t, s, b, false)
	if err != nil {
		t.Fatal(err)
	}
	var failed string
	if err := s.db.QueryRow(`SELECT group_concat(path) FROM extract_tasks WHERE status='failed'`).Scan(&failed); err != nil || failed != "/candidates/7/attachments/1007" {
		t.Fatal(failed, err)
	}
	if b.most < 2 || report.Summary.Pending != 0 || b.asked["/candidates/#/attachments/#"] < 60 {
		t.Fatal(b.most, report.Summary)
	}
}

func TestPacerSlowsDownAndRecovers(t *testing.T) {
	p := newPacer(200*time.Millisecond, 80*time.Millisecond, time.Time{})
	for range 2000 {
		p.served()
	}
	if p.interval != 80*time.Millisecond {
		t.Fatal("never sped up", p.interval)
	}
	p.throttled(time.Now())
	p.throttled(time.Now()) // the same burst
	if p.interval != 160*time.Millisecond {
		t.Fatal(p.interval)
	}
	for range 900 {
		p.served()
	}
	if p.interval != 100*time.Millisecond {
		t.Fatal("back at the speed that was refused", p.interval)
	}
	for range 2*extractWorkers - 1 {
		if again, stop := p.unserved(); again || stop != nil {
			t.Fatal("a few bad records taken for an outage")
		}
	}
	if again, stop := p.unserved(); !again || stop != nil || time.Until(p.paused) < 50*time.Second {
		t.Fatal("outage not waited out")
	}
	p.outage = time.Now().Add(-time.Hour)
	if _, stop := p.unserved(); stop == nil {
		t.Fatal("waits for ever")
	}
}

func TestEveryPageIsQueuedOnceTheTotalIsKnown(t *testing.T) {
	r := routesFor("/notes")[0]
	first, err := makeTask(1, r, nil)
	if err != nil {
		t.Fatal(err)
	}
	items := make([]any, 100)
	page := func(count int, total string) ([]ExtractTask, error) {
		v, _ := decodePage([]byte(`{"items":[],"totalCount":` + total + `,"links":{"next":"always"}}`))
		v.(map[string]any)["items"] = items[:count]
		pages, _, _, err := nextPage(first, r, v)
		return pages, err
	}
	pages, err := page(100, "254903")
	if err != nil || len(pages) != 2549 || !strings.Contains(pages[2548].Path, "Offset=254900") {
		t.Fatal(len(pages), err)
	}
	for _, end := range []struct {
		count int
		total string
	}{{0, "0"}, {40, "40"}, {100, "100"}} {
		if pages, err := page(end.count, end.total); err != nil || len(pages) != 0 {
			t.Fatal(fmt.Sprint(end), pages, err)
		}
	}
}

func TestBeyondNamesOnlyWhatIsNew(t *testing.T) {
	list := `{"id":1,"name":"A","updatedBy":{"userId":4,"email":"x"},"custom":[{"fieldId":1,"value":"y"}],"links":{"self":"1"},"statistics":{"n":1}}`
	for detail, want := range map[string]string{
		list: "",
		`{"id":1,"name":"A","updatedBy":{"userId":4,"email":"x","phone":"1"},"summary":"","tags":[],"statistics":{"n":2}}`: "",
		`{"id":1,"updatedBy":{"userId":5}}`:                 "updatedBy",
		`{"id":1,"summary":"S"}`:                            "summary",
		`{"id":1,"custom":[{"fieldId":1,"value":"other"}]}`: "custom[].value",
		`{"id":1,"custom":[{"fieldId":1},{"fieldId":2}]}`:   "custom",
		`{"id":1,"links":{"self":"2","photo":"p"}}`:         "links.photo",
		`{"id":1,"name":{"first":"A"}}`:                     "name",
	} {
		a, _ := decodePage([]byte(detail))
		b, _ := decodePage([]byte(list))
		out := map[string]bool{}
		beyond(a, b, "", out)
		var names []string
		for n := range out {
			names = append(names, n)
		}
		if got := strings.Join(names, ","); got != want {
			t.Errorf("%s: got %q, want %q", detail, got, want)
		}
	}
}

// A workspace made before the order of work gets it when opened.
func TestAnOlderWorkspaceGetsTheOrderOfWork(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`DROP INDEX extract_task_order`, `DROP INDEX extract_task_route`, `ALTER TABLE extract_tasks DROP COLUMN rank`,
		`CREATE INDEX extract_task_pending ON extract_tasks(extraction_id,status,id)`,
		`INSERT INTO extract_tasks(extraction_id,task_key,route,path,bindings,chain) VALUES
			(1,'a','/candidates/{candidateId}/attachments/{attach}','/candidates/7/attachments/9','{}','a'),
			(1,'b','/candidates/{candidateId}','/candidates/7','{}','b'),
			(1,'c','/candidates','/candidates?Offset=100','{}','c')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 { // and opening it again changes nothing
		if s, err = OpenStore(dir); err != nil {
			t.Fatal(err)
		}
		var order string
		if err := s.db.QueryRow(`SELECT group_concat(task_key||rank,' ') FROM (SELECT * FROM extract_tasks ORDER BY rank,id)`).Scan(&order); err != nil || order != "c0 b2 a3" {
			t.Fatal(order, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
