package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// JobAdder's lists hold whole records, so asking for each record again mostly
// brings back what is saved already: over a million requests in a big
// account. Nothing is skipped on trust. For each such route a sample taken at
// random is asked for and compared with the lists; only when the sample brings
// nothing new are the rest marked "covered". One surprise and all are fetched.

// ListedItem is a whole record on a saved list page.
type ListedItem struct {
	Entity, ID string
	Item       int // its place on the page
	Size       int
	Picture    bool   // it links a photo or logo
	Digest     string // of what it says itself (see itemDigest)
}

// What a list is thought to say already about a route's answers.
const (
	sameRecord = iota // the record itself
	sameField         // one field of the record
	noPicture         // no photo: the record links none
	nothing           // hardly any record has one
	sameFiles         // files listed under the candidate too
)

type listClaim struct {
	Route  string
	Claim  int
	Entity string // whose list
	Field  string
}

var listClaims = []listClaim{
	{"/candidates/{candidateId}", sameRecord, "candidates", ""},
	{"/contacts/{contactId}", sameRecord, "contacts", ""},
	{"/companies/{companyId}", sameRecord, "companies", ""},
	{"/applications/{applicationId}", sameRecord, "applications", ""},
	{"/notes/{noteId}", sameRecord, "notes", ""},
	{"/candidates/{candidateId}/availability", sameField, "candidates", "availability"},
	{"/candidates/{candidateId}/skills", sameField, "candidates", "skills"},
	{"/candidates/{candidateId}/photo", noPicture, "candidates", ""},
	{"/contacts/{contactId}/photo", noPicture, "contacts", ""},
	{"/companies/{companyId}/logo", noPicture, "companies", ""},
	{"/candidates/{candidateId}/videos", nothing, "candidates", ""},
	{"/candidates/{candidateId}/videos/{videoType}", nothing, "candidates", ""},
	{"/candidates/{candidateId}/payrollbilling", nothing, "candidates", ""},
	{"/applications/{applicationId}/videos", nothing, "applications", ""},
	{"/applications/{applicationId}/videos/{videoType}", nothing, "applications", ""},
	{"/companies/{companyId}/workflows/{workflowType}", nothing, "companies", ""},
	{"/applications/{applicationId}/attachments", sameFiles, "applications", ""},
}

// checkSizes: a route is sampled when more than worth records are waiting;
// random of them and the largest are asked for.
var checkSizes = struct{ worth, random, largest int }{1000, 250, 50}

// Check is what a route's sample said.
type Check struct {
	Route   string   `json:"route"`
	Outcome string   `json:"outcome"` // covered, fetch or denied
	Held    int      `json:"held"`    // answers with nothing the lists lack
	Matched int      `json:"matched"` // of those, answers that say anything
	New     int      `json:"new"`     // answers with something the lists lack
	Unsure  int      `json:"unsure"`  // failed, or changed since listed
	Denied  int      `json:"denied"`
	Fields  []string `json:"fields,omitempty"` // names (never values) of what was new
}

const (
	statusCovered  = "covered"
	outcomeCovered = "covered"
	outcomeFetch   = "fetch"
	outcomeDenied  = "denied"
)

// idParam names the record's number in the route.
func (c listClaim) idParam() string {
	_, rest, _ := strings.Cut(c.Route, "{")
	name, _, _ := strings.Cut(rest, "}")
	return name
}

// waiting selects the ids of the requests a claim speaks for that wait to be
// made. Its arguments are the extraction, the route and the entity.
func (c listClaim) waiting() string {
	picture := ""
	if c.Claim == noPicture {
		picture = " AND l.picture=0"
	}
	// One asked for before (in a sample) is asked again when a catch-up finds
	// it changed: HyPlug takes that answer over the list's.
	return `SELECT t.id FROM extract_tasks t JOIN extract_items l ON l.extraction_id=t.extraction_id AND l.entity=?3
		AND l.source_id=json_extract(CAST(t.bindings AS TEXT),'$.` + c.idParam() + `')` + picture + `
		WHERE t.extraction_id=?1 AND t.route=?2 AND t.status='pending'
		AND (t.round=0 OR t.path NOT IN (SELECT path FROM extract_tasks WHERE extraction_id=?1 AND route=?2 AND status='collected'))`
}

// listedItems are the whole records of a list page.
func listedItems(r ExtractRoute, body any) []ListedItem {
	entity := listEntity(r)
	if entity == "" {
		return nil
	}
	out := []ListedItem{}
	for i, row := range collectionItems(body) {
		record, _ := row.(map[string]any)
		id := itemID(entity, record)
		if id == "" {
			continue
		}
		raw, _ := json.Marshal(record)
		links, _ := record["links"].(map[string]any)
		out = append(out, ListedItem{entity, id, i, len(raw), !blank(links["photo"]) || !blank(links["logo"]), itemDigest(record)})
	}
	return out
}

func saveListed(tx *sql.Tx, t ExtractTask, b Blob, index PageIndex) error {
	if index.Listed == nil {
		return nil
	}
	for _, v := range index.Listed {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO extract_items(extraction_id,entity,source_id,blob_id,item,size,picture,digest) VALUES(?,?,?,?,?,?,?,?)`,
			t.Export, v.Entity, v.ID, b.ID, v.Item, v.Size, v.Picture, v.Digest); err != nil {
			return err
		}
	}
	if index.Added+index.Changed > 0 {
		if _, err := tx.Exec(`UPDATE extract_rounds SET added=added+?,changed=changed+? WHERE extraction_id=? AND round=?`, index.Added, index.Changed, t.Export, t.Round); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`INSERT OR IGNORE INTO extract_item_pages(task_id) VALUES(?)`, t.ID)
	return err
}

// catchUpListed reads the list pages saved before this was kept.
func (x *extraction) catchUpListed(ctx context.Context) error {
	for _, r := range x.routes {
		if listEntity(r) == "" {
			continue
		}
		rows, err := x.s.db.Query(`SELECT id,blob_id FROM extract_tasks WHERE extraction_id=? AND route=? AND status='collected' AND blob_id IS NOT NULL AND id NOT IN (SELECT task_id FROM extract_item_pages) ORDER BY id`, x.id, r.Path)
		if err != nil {
			return err
		}
		type page struct {
			id   int64
			blob string
		}
		var pages []page
		for rows.Next() {
			var p page
			if err := rows.Scan(&p.id, &p.blob); err != nil {
				rows.Close()
				return err
			}
			pages = append(pages, p)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, p := range pages {
			if err := ctx.Err(); err != nil {
				return err
			}
			x.progress("Looking through the lists saved so far")
			body, err := x.s.savedJSON(p.blob)
			if err != nil {
				return err
			}
			tx, err := x.s.db.Begin()
			if err != nil {
				return err
			}
			err = saveListed(tx, ExtractTask{ID: p.id, Export: x.id}, Blob{ID: p.blob}, PageIndex{Listed: listedItems(r, body)})
			if err == nil {
				err = tx.Commit()
			}
			_ = tx.Rollback()
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) savedJSON(blob string) (any, error) {
	f, err := s.OpenBlob(blob)
	if err != nil {
		return nil, err
	}
	raw, err := readLimited(f, 32<<20)
	_ = f.Close()
	if err != nil {
		return nil, err
	}
	return decodePage(raw)
}

// sample moves up a sample of each route worth checking.
func (x *extraction) sample() error {
	for _, c := range listClaims {
		if _, ok := x.byPath[c.Route]; !ok || x.parked[c.Route] {
			continue
		}
		var settled bool // checked before, or its sample is taken
		if err := x.s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM extract_checks WHERE extraction_id=?1 AND route=?2) OR EXISTS(SELECT 1 FROM extract_tasks WHERE extraction_id=?1 AND route=?2 AND rank=?3)`, x.id, c.Route, rankSample).Scan(&settled); err != nil {
			return err
		}
		if settled {
			continue
		}
		var waiting int
		if err := x.s.db.QueryRow(`SELECT COUNT(*) FROM (`+c.waiting()+`)`, x.id, c.Route, c.Entity).Scan(&waiting); err != nil {
			return err
		}
		if waiting <= checkSizes.worth {
			continue
		}
		// task_key is a hash: its order is a random one.
		for _, pick := range []struct {
			order string
			n     int
		}{{"t.task_key", checkSizes.random}, {"l.size DESC", checkSizes.largest}} {
			if _, err := x.s.db.Exec(`UPDATE extract_tasks SET rank=?4 WHERE id IN (`+c.waiting()+` AND t.rank<>?4 ORDER BY `+pick.order+` LIMIT ?5)`, x.id, c.Route, c.Entity, rankSample, pick.n); err != nil {
				return err
			}
		}
	}
	return nil
}

// settle compares the samples with the lists and marks what is covered.
func (x *extraction) settle() error {
	for _, c := range listClaims {
		if _, ok := x.byPath[c.Route]; !ok || x.parked[c.Route] {
			continue
		}
		check, err := x.s.check(x.id, c.Route)
		if err != nil {
			return err
		}
		if check == nil {
			if check, err = x.compare(c); err != nil {
				return err
			}
			if check == nil {
				continue // too few to be worth it: all are fetched
			}
			raw, _ := json.Marshal(check)
			if _, err := x.s.db.Exec(`INSERT INTO extract_checks(extraction_id,route,result) VALUES(?,?,?)`, x.id, c.Route, raw); err != nil {
				return err
			}
		}
		status, code, message := statusCovered, 0, fmt.Sprintf("nothing new in %d checked at random", check.Held)
		switch check.Outcome {
		case outcomeFetch:
			continue
		case outcomeDenied:
			status, code, message = "denied", 403, fmt.Sprintf("refused for all %d tried", check.Denied)
		}
		if _, err := x.s.db.Exec(`UPDATE extract_tasks SET status=?4,http=?5,message=?6 WHERE id IN (`+c.waiting()+`)`, x.id, c.Route, c.Entity, status, code, message); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) check(id int64, route string) (*Check, error) {
	var raw []byte
	err := s.db.QueryRow(`SELECT result FROM extract_checks WHERE extraction_id=? AND route=?`, id, route).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c Check
	return &c, json.Unmarshal(raw, &c)
}

func (s *Store) checks(id int64) ([]Check, error) {
	rows, err := s.db.Query(`SELECT result FROM extract_checks WHERE extraction_id=? ORDER BY route`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Check{}
	for rows.Next() {
		var raw []byte
		var c Check
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

type sampled struct {
	id, status, blob, listed string
	http, item               int
}

// compare holds a route's sample against the lists (nil: it has none).
func (x *extraction) compare(c listClaim) (*Check, error) {
	rows, err := x.s.db.Query(`SELECT l.source_id,t.status,t.http,COALESCE(t.blob_id,''),l.blob_id,l.item FROM extract_tasks t JOIN extract_items l
		ON l.extraction_id=t.extraction_id AND l.entity=?3 AND l.source_id=json_extract(CAST(t.bindings AS TEXT),'$.`+c.idParam()+`')
		WHERE t.extraction_id=?1 AND t.route=?2 AND t.rank=?4`, x.id, c.Route, c.Entity, rankSample)
	if err != nil {
		return nil, err
	}
	var samples []sampled
	for rows.Next() {
		var v sampled
		if err := rows.Scan(&v.id, &v.status, &v.http, &v.blob, &v.listed, &v.item); err != nil {
			rows.Close()
			return nil, err
		}
		samples = append(samples, v)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(samples) == 0 {
		return nil, err
	}
	result := Check{Route: c.Route, Outcome: outcomeFetch}
	fresh := map[string]bool{}
	for _, v := range samples {
		if v.status == "denied" {
			result.Denied++
			continue
		}
		if v.status != "collected" && v.status != "unavailable" {
			result.Unsure++
			continue
		}
		var answer, record any
		if v.status == "collected" {
			if c.Claim == noPicture {
				result.New++
				fresh["a picture the record does not link"] = true
				continue
			}
			if answer, err = x.s.savedJSON(v.blob); err != nil {
				return nil, err
			}
		}
		page, err := x.s.savedJSON(v.listed)
		if err != nil {
			return nil, err
		}
		if items := collectionItems(page); v.item < len(items) {
			record = items[v.item]
		}
		found := map[string]bool{}
		if err := x.fresh(c, answer, record, found); err != nil {
			return nil, err
		}
		switch {
		case len(found) == 0:
			result.Held++
			if !saysNothing(answer) {
				result.Matched++
			}
		case c.Claim == sameRecord && changed(answer, record):
			result.Unsure++
		default:
			result.New++
			for name := range found {
				fresh[name] = true
			}
		}
	}
	for name := range fresh {
		result.Fields = append(result.Fields, name)
	}
	slices.Sort(result.Fields)
	enough := result.Held*3 >= len(samples)*2
	// Where the list should carry a value, seeing none carried proves nothing.
	proven := result.Matched > 0 || c.Claim == nothing || c.Claim == noPicture
	switch {
	case result.New == 0 && enough && proven:
		result.Outcome = outcomeCovered
	case result.New == 0 && result.Denied*3 >= len(samples)*2:
		result.Outcome = outcomeDenied
	}
	return &result, nil
}

// fresh names what an answer has that the list does not.
func (x *extraction) fresh(c listClaim, answer, record any, out map[string]bool) error {
	switch c.Claim {
	case sameRecord:
		if answer == nil {
			out["(not found)"] = true
			return nil
		}
		beyond(answer, record, "", out)
	case sameField:
		if saysNothing(answer) {
			return nil
		}
		if page, ok := answer.(map[string]any); ok {
			if items, ok := page["items"]; ok {
				answer = items
			}
		}
		listed, _ := record.(map[string]any)
		beyond(answer, listed[c.Field], c.Field, out)
	case nothing, noPicture:
		if !saysNothing(answer) {
			out["(any)"] = true
		}
	case sameFiles:
		listed, _ := record.(map[string]any)
		person, _ := listed["candidate"].(map[string]any)
		file := x.byPath["/candidates/{candidateId}/attachments/{attach}"]
		for _, row := range collectionItems(answer) {
			attachment, _ := row.(map[string]any)
			known, err := makeTask(x.id, file, map[string]string{"candidateId": scalarID(person["candidateId"]), "attach": scalarID(attachment["attachmentId"])})
			found := false
			if err == nil {
				if err := x.s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM extract_tasks WHERE extraction_id=? AND task_key=?)`, x.id, taskKey(known.Path)).Scan(&found); err != nil {
					return err
				}
			}
			if !found {
				out["(a file not under the candidate)"] = true
			}
		}
	}
	return nil
}

func changed(a, b any) bool {
	x, _ := a.(map[string]any)
	y, _ := b.(map[string]any)
	return scalarID(x["updatedAt"]) != scalarID(y["updatedAt"])
}

func blank(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(x) == ""
	case []any:
		return !slices.ContainsFunc(x, func(v any) bool { return !blank(v) })
	case map[string]any:
		for _, v := range x {
			if !blank(v) {
				return false
			}
		}
		return true
	}
	return false
}

// saysNothing reports an answer that holds no data: not found, an empty
// list, or only the record's own number and links.
func saysNothing(v any) bool {
	record, ok := v.(map[string]any)
	if !ok {
		return blank(v)
	}
	for key, value := range record {
		_, id := sourceEntities[key]
		if key == "links" || id || key == "totalCount" && scalarID(value) == "0" {
			continue
		}
		if !blank(value) {
			return false
		}
	}
	return true
}

// refID is the number of the record an object stands for ("" for none).
func refID(v map[string]any) (string, string) {
	keys := make([]string, 0, len(v))
	for key := range v {
		if _, ok := sourceEntities[key]; ok && scalarID(v[key]) != "" {
			keys = append(keys, key)
		}
	}
	if len(keys) != 1 {
		return "", ""
	}
	return keys[0], scalarID(v[keys[0]])
}

// beyond names the fields of a that b lacks or has otherwise. A record named
// inside another (its owner, its company) only has to be the same record: it
// is saved whole from its own list. Links and counts are not data.
func beyond(a, b any, path string, out map[string]bool) {
	if blank(a) {
		return
	}
	at := func(key string) string { return strings.TrimPrefix(path+"."+key, ".") }
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok {
			out[path] = true
			return
		}
		if key, id := refID(x); path != "" && key != "" {
			if scalarID(y[key]) != id {
				out[path] = true
			}
			return
		}
		for key, value := range x {
			switch {
			case key == "links":
				links, _ := value.(map[string]any)
				listed, _ := y["links"].(map[string]any)
				for name := range links {
					if _, ok := listed[name]; !ok {
						out[at("links."+name)] = true
					}
				}
			case path == "" && key == "statistics":
			default:
				beyond(value, y[key], at(key), out)
			}
		}
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			out[path] = true
			return
		}
		for i := range x {
			beyond(x[i], y[i], path+"[]", out)
		}
	default:
		if a != b {
			out[path] = true
		}
	}
}
