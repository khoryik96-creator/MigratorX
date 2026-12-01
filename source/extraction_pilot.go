package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	pilotCandidate      = "/candidates/{candidateId}"
	pilotAttachments    = pilotCandidate + "/attachments"
	pilotAttachmentFile = pilotAttachments + "/{attach}"
	pilotNotes          = pilotCandidate + "/notes"
	pilotNote           = "/notes/{noteId}"
	pilotNoteFile       = pilotNote + "/attachments/{attachmentId}"
)

// candidateLink is a candidate's page in JobAdder, copied from the browser,
// e.g. https://au3.jobadder.com/candidates/41249217?tab=4. Only its number is
// used, so the pilot can be given links as well as IDs.
var candidateLink = regexp.MustCompile(`(?i)^(?:https?://)?(?:[a-z0-9-]+\.)*jobadder\.com/candidates/([0-9]+)/?(?:[?#].*)?$`)

func pilotIDs(ids []string) ([]string, error) {
	if len(ids) < 1 || len(ids) > 20 {
		return nil, errors.New("Enter 1–20 JobAdder candidate IDs")
	}
	seen := map[string]bool{}
	var result []string
	for _, id := range ids {
		if m := candidateLink.FindStringSubmatch(id); m != nil {
			id = m[1]
		}
		if !validBinding(RouteParam{Type: "integer", Format: "int32"}, id) {
			return nil, errors.New("Candidate IDs must be positive JobAdder record numbers")
		}
		n, _ := strconv.ParseUint(id, 10, 32)
		id = strconv.FormatUint(n, 10)
		if !seen[id] {
			seen[id] = true
			result = append(result, id)
		}
	}
	sort.Strings(result)
	return result, nil
}

func (s *Store) pilotSelection(id int64) ([]string, error) {
	var raw []byte
	err := s.db.QueryRow(`SELECT candidate_ids FROM extract_pilot WHERE extraction_id=?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	if err := json.Unmarshal(raw, &ids); err != nil {
		return nil, err
	}
	return ids, nil
}

func (s *Store) beginPilot(source string, ids []string) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var used bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM extractions UNION ALL SELECT 1 FROM source_imports)`).Scan(&used); err != nil {
		return 0, err
	}
	if used {
		return 0, errors.New("Use a new workspace for the pilot, or resume the existing pilot")
	}
	row, err := tx.Exec(`INSERT INTO extractions(source,status,started) VALUES(?,'running',?)`, source, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return 0, err
	}
	id, err := row.LastInsertId()
	if err != nil {
		return 0, err
	}
	encoded, _ := json.Marshal(ids)
	if _, err := tx.Exec(`INSERT INTO extract_pilot(extraction_id,candidate_ids) VALUES(?,?)`, id, encoded); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// Only explicit candidates and their own notes/files are read. Candidate and
// note representations can mention unrelated candidates, users and companies.
func restrictPilot(id int64, ids []string, catalog []ExtractRoute) ([]ExtractRoute, []ExtractTask) {
	var routes []ExtractRoute
	var tasks []ExtractTask
	for _, route := range catalog {
		switch route.Path {
		case pilotCandidate, pilotAttachments, pilotNotes, pilotAttachmentFile, pilotNote, pilotNoteFile:
			routes = append(routes, route)
			if route.Path == pilotCandidate || route.Path == pilotAttachments || route.Path == pilotNotes {
				for _, candidate := range ids {
					task, err := makeTask(id, route, map[string]string{"candidateId": candidate})
					if err == nil {
						tasks = append(tasks, task)
					}
				}
			}
		}
	}
	return routes, tasks
}

func collectionItems(body any) []any {
	record, _ := body.(map[string]any)
	items, _ := record["items"].([]any)
	if items == nil {
		items, _ = body.([]any)
	}
	return items
}

func scopePilotPage(t ExtractTask, r ExtractRoute, body any, routes []ExtractRoute, indexed *PageIndex) error {
	previous := indexed.Tasks
	indexed.Tasks = nil
	add := func(path string, bindings map[string]string) error {
		for _, route := range routes {
			if path != route.Path {
				continue
			}
			child, err := makeTask(t.Export, route, bindings)
			if err != nil {
				return err
			}
			indexed.Tasks = append(indexed.Tasks, child)
			return nil
		}
		return errors.New("pilot related route unavailable")
	}
	switch r.Path {
	case pilotAttachments:
		for _, child := range previous {
			if child.Route == pilotAttachmentFile && child.Bindings["candidateId"] == t.Bindings["candidateId"] {
				indexed.Tasks = append(indexed.Tasks, child)
			}
		}
	case pilotNotes:
		for i, row := range collectionItems(body) {
			note, _ := row.(map[string]any)
			id := scalarID(note["noteId"])
			if err := add(pilotNote, map[string]string{"noteId": id}); err != nil {
				return errors.New("candidate note list contains an invalid note ID")
			}
			ptr := fmt.Sprintf("/items/%d", i)
			indexed.Edges = append(indexed.Edges, EdgeRef{
				RecordRef{Entity: "candidates", ID: t.Bindings["candidateId"]},
				RecordRef{Entity: "notes", ID: id, Pointer: ptr}, "notes", ptr,
			})
		}
	case pilotNote:
		note, _ := body.(map[string]any)
		if !strings.EqualFold(scalarID(note["noteId"]), t.Bindings["noteId"]) {
			return errors.New("note response did not match the requested candidate note")
		}
		attachments, _ := note["attachments"].([]any)
		for _, value := range attachments {
			file, _ := value.(map[string]any)
			if err := add(pilotNoteFile, map[string]string{"noteId": t.Bindings["noteId"], "attachmentId": scalarID(file["attachmentId"])}); err != nil {
				return errors.New("candidate note contains an invalid attachment ID")
			}
		}
	}
	return nil
}
