package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Catching up: people keep working in JobAdder, so a round reads the lists
// again. What they say is compared with what is saved, and only records that
// are new or changed are kept, with their own requests asked again. Files
// already saved are never downloaded again. An answer that says nothing new
// is not saved, so Send to HyPlug has only the difference to send.

// revisited are lists under each record that can grow without the record
// itself changing, and that JobAdder has no list of for everyone.
var revisited = []string{
	"/companies/{companyId}/attachments", "/contacts/{contactId}/attachments",
	"/jobs/{jobId}/attachments", "/jobs/{jobId}/invoices",
	"/placements/{placementId}/attachments", "/placements/{placementId}/timesheets",
}

const candidateFiles = "candidate_files"

// listEntity is what a list of whole records lists ("" for other routes).
func listEntity(r ExtractRoute) string {
	switch {
	case r.Path == "/candidates/attachments":
		return candidateFiles
	case r.Path == "/"+r.Root && r.Offset != "":
		for _, entity := range sourceEntities {
			if entity == r.Root {
				return entity
			}
		}
	}
	return ""
}

func itemID(entity string, record map[string]any) string {
	if entity == candidateFiles {
		return scalarID(record["attachmentId"])
	}
	for key, e := range sourceEntities {
		if id := scalarID(record[key]); e == entity && id != "" {
			return id
		}
	}
	return ""
}

// itemDigest is the fingerprint of what a record says itself: not its links
// or counts, and only the number of the other records it names, which have
// their own lists.
func itemDigest(record map[string]any) string {
	// An interview tells its rating inside the application it is about.
	whole := record["interviewId"] != nil || record["eventId"] != nil
	var own func(v any, top bool) any
	own = func(v any, top bool) any {
		switch x := v.(type) {
		case []any:
			out := make([]any, len(x))
			for i := range x {
				out[i] = own(x[i], false)
			}
			return out
		case map[string]any:
			if key, id := refID(x); !top && !whole && key != "" {
				return key + " " + id
			}
			out := map[string]any{}
			for key, value := range x {
				if key != "links" && !(top && key == "statistics") {
					out[key] = own(value, false)
				}
			}
			return out
		}
		return v
	}
	raw, _ := json.Marshal(own(record, true))
	return taskKey(string(raw))[:32]
}

// key tells a request from the same one made in another round.
func (t ExtractTask) key() string {
	if t.Round == 0 {
		return taskKey(t.Path)
	}
	return taskKey(fmt.Sprintf("round %d %s", t.Round, t.Path))
}

var errListsUnread = errors.New("Not everything has been read once yet. Press Resume first, then catch up.")

// startRound queues the lists read before to be read again. It comes before
// a resume, which would mark what failed as waiting. kinds are those ticked
// now (nil: as before).
func (s *Store) startRound(source string, kinds []string, routes []ExtractRoute) error {
	var id int64
	var previous string
	err := s.db.QueryRow(`SELECT id,source FROM extractions ORDER BY id DESC LIMIT 1`).Scan(&id, &previous)
	if errors.Is(err, sql.ErrNoRows) {
		return errListsUnread
	}
	if err != nil {
		return err
	}
	if previous != source {
		return errors.New("extraction workspace belongs to another source")
	}
	if kinds == nil {
		if kinds, err = s.chosen(id); err != nil {
			return err
		}
	}
	var unread bool
	if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM extract_tasks WHERE extraction_id=? AND rank=? AND status IN ('pending','running','waiting')) OR NOT EXISTS(SELECT 1 FROM extract_tasks WHERE extraction_id=? AND rank=? AND status='collected')`, id, rankLists, id, rankLists).Scan(&unread); err != nil {
		return err
	}
	if unread {
		return errListsUnread
	}
	var round int
	if err := s.db.QueryRow(`SELECT COALESCE(MAX(round),0)+1 FROM extract_rounds WHERE extraction_id=?`, id).Scan(&round); err != nil {
		return err
	}
	var again []ExtractTask
	add := func(t ExtractTask) {
		t.Round = round
		t.Chain = t.key()
		again = append(again, t)
	}
	read, err := s.collectedPaths(id, `rank=0 AND round=0`)
	if err != nil {
		return err
	}
	parked := parkedRoutes(routes, kinds)
	for _, t := range seedTasks(id, routes) {
		if read[t.Path] != nil && !parked[t.Route] {
			add(t)
		}
	}
	for _, r := range routes {
		if !slices.Contains(revisited, r.Path) || parked[r.Path] {
			continue
		}
		asked, err := s.collectedPaths(id, `route=?2`, r.Path)
		if err != nil {
			return err
		}
		for path, bindings := range asked {
			u, err := url.Parse(path)
			if err != nil || r.Offset != "" && u.Query().Get(r.Offset) != "0" {
				continue
			}
			t, err := makeTask(id, r, bindings)
			if err != nil {
				return err
			}
			add(t)
		}
	}
	slices.SortFunc(again, func(a, b ExtractTask) int { return a.Rank - b.Rank })
	if _, err = s.db.Exec(`INSERT INTO extract_rounds(extraction_id,round,started) VALUES(?,?,?)`, id, round, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	return s.EnqueueTasks(again)
}

// collectedPaths are the bindings of answered requests, by path.
func (s *Store) collectedPaths(id int64, where string, args ...any) (map[string]map[string]string, error) {
	rows, err := s.db.Query(`SELECT path,bindings FROM extract_tasks WHERE extraction_id=?1 AND status='collected' AND `+where, append([]any{id}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]string{}
	for rows.Next() {
		var path string
		var raw []byte
		if err := rows.Scan(&path, &raw); err != nil {
			return nil, err
		}
		bindings := map[string]string{}
		if err := json.Unmarshal(raw, &bindings); err != nil {
			return nil, err
		}
		if bindings == nil {
			bindings = map[string]string{}
		}
		out[path] = bindings
	}
	return out, rows.Err()
}

func fetchAgain(res *http.Response, save func([]byte) error) error {
	raw, err := readLimited(res.Body, 32<<20)
	if err != nil {
		return err
	}
	if n := declaredLength(res); n >= 0 && n != int64(len(raw)) {
		return errors.New("source response length did not match the declared length")
	}
	return save(raw)
}

// saveNew keeps what an answer of a catch-up says that is not saved yet.
func (x *extraction) saveNew(ctx context.Context, t ExtractTask, r ExtractRoute, raw []byte, contentType string) error {
	var body any
	var err error
	if len(bytes.TrimSpace(raw)) > 0 {
		if body, err = decodePage(raw); err != nil {
			return err
		}
	}
	pages, rows, offset, err := nextPage(t, r, body)
	if err != nil {
		return err
	}
	t.PageDigest = pageDigest(r, body)
	var index PageIndex
	news := len(raw) > 0
	if entity := listEntity(r); entity != "" {
		index.Listed = []ListedItem{} // looked through, whatever it holds
		if raw, index.Added, index.Changed, err = x.s.newItems(t, entity, raw, body); err != nil {
			return err
		}
		if news = raw != nil; news {
			if body, err = decodePage(raw); err != nil {
				return err
			}
		}
	} else if news {
		var last string
		err := x.s.db.QueryRow(`SELECT b.sha FROM extract_tasks t JOIN blobs b ON b.id=t.blob_id WHERE t.extraction_id=? AND t.route=? AND t.status='collected' AND t.path=? ORDER BY t.id DESC LIMIT 1`, t.Export, t.Route, t.Path).Scan(&last)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		news = last != taskKey(string(raw)) // a blob's sha is the same sum
	}
	if !news {
		return x.s.commitPage(t, Blob{}, index, pages, rows, offset)
	}
	b, err := x.s.putBlob(ctx, bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return err
	}
	if err := x.s.saveFetch(t, b, false, map[string]string{"contentType": contentType}); err != nil {
		return err
	}
	added, changed := index.Added, index.Changed
	index = indexPage(t, r, body, x.routes)
	index.Listed, index.Added, index.Changed = listedItems(r, body), added, changed
	for i := range index.Tasks {
		child := x.byPath[index.Tasks[i].Route]
		// What hangs off the changed record is asked again; a file, or
		// another record it names, only if it never was.
		if child.Root == r.Root && !strings.Contains(child.Path, "/attachments/{") {
			index.Tasks[i].Round = t.Round
			index.Tasks[i].Chain = index.Tasks[i].key()
		}
	}
	park(index.Tasks, x.parked)
	return x.s.commitPage(t, b, index, pages, rows, offset)
}

// newItems is a list page with only the records that are new or changed,
// each exactly as JobAdder sent it (nil: none).
func (s *Store) newItems(t ExtractTask, entity string, raw []byte, body any) (page []byte, added, changed int, err error) {
	items := collectionItems(body)
	if len(items) == 0 {
		return nil, 0, 0, nil
	}
	var sent struct {
		Items []json.RawMessage `json:"items"`
		Total json.RawMessage   `json:"totalCount,omitempty"`
	}
	if _, list := body.([]any); list {
		err = json.Unmarshal(raw, &sent.Items)
	} else {
		err = json.Unmarshal(raw, &sent)
	}
	if err != nil || len(sent.Items) != len(items) {
		return nil, 0, 0, errors.New("collection items are not a list")
	}
	keep := []json.RawMessage{}
	for i, row := range items {
		record, _ := row.(map[string]any)
		var saved string
		err := s.db.QueryRow(`SELECT digest FROM extract_items WHERE extraction_id=? AND entity=? AND source_id=?`, t.Export, entity, itemID(entity, record)).Scan(&saved)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			added++
		case err != nil:
			return nil, 0, 0, err
		case saved == itemDigest(record):
			continue
		default:
			changed++
		}
		keep = append(keep, sent.Items[i])
	}
	if len(keep) == 0 {
		return nil, 0, 0, nil
	}
	sent.Items = keep
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false) // as sent
	err = encoder.Encode(sent)
	return out.Bytes(), added, changed, err
}
