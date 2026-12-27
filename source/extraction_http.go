package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

func (a *App) startExtraction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Resume     bool     `json:"resume"`
		CatchUp    bool     `json:"catchUp"` // with resume: read the lists again for what is new or changed
		Candidates []string `json:"pilotCandidateIds"`
		Kinds      []string `json:"kinds"` // what to extract (none: as before, or everything)
	}
	if !input(w, r, &in) {
		return
	}
	var kinds []string
	if in.Kinds != nil && in.Candidates == nil {
		var err error
		if kinds, err = chosenKinds(in.Kinds); err != nil {
			failure(w, err.Error())
			return
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.unlocked || a.running || a.transferring || a.connecting || a.closing || a.connection.Fingerprint == "" {
		failure(w, "Connect JobAdder and pause other work first")
		return
	}
	until, err := a.store.RetryUntil()
	if err != nil {
		workspaceFailure(w)
		return
	}
	if time.Now().Before(until) {
		reply(w, 429, map[string]string{"error": (&CooldownError{Until: until}).Error()})
		return
	}
	account := sourceAccountKey(a.connection)
	if in.Candidates != nil && account == "" {
		failure(w, "Use Sign in to JobAdder with your developer app to verify the agency before a pilot")
		return
	}
	if in.Resume {
		var version int
		err := a.store.db.QueryRow(`SELECT COALESCE(i.version,0) FROM extractions e LEFT JOIN extract_integrity i ON e.id=i.extraction_id ORDER BY e.id DESC LIMIT 1`).Scan(&version)
		if err != nil || version != 2 {
			failure(w, "Older checkpoints may be missing files. Start a fresh extraction in a new workspace.")
			return
		}
	} else if a.pilotMode && in.Candidates == nil {
		failure(w, "Enter candidate IDs for the pilot. Open Start.bat for full extraction.")
		return
	}
	if !in.Resume {
		var legacy bool
		err := a.store.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM extractions e
			LEFT JOIN extract_integrity i ON e.id=i.extraction_id WHERE COALESCE(i.version,0)<>2)`).Scan(&legacy)
		if err != nil {
			workspaceFailure(w)
			return
		}
		if legacy {
			failure(w, "Use a new workspace to keep this extraction separate from older checkpoints.")
			return
		}
	}
	var id int64
	if in.Candidates != nil {
		ids, e := pilotIDs(in.Candidates)
		if e != nil || in.Resume {
			failure(w, "Enter 1–20 valid JobAdder candidate IDs to start the pilot")
			return
		}
		id, err = a.store.beginPilot(a.connection.Fingerprint, ids)
	} else {
		if in.CatchUp && in.Resume {
			current, err := a.store.ExtractionStatus()
			if err == nil && len(current.PilotIDs) > 0 {
				failure(w, "A pilot cannot catch up. Use Start.bat for the full extraction.")
				return
			}
			if err == nil {
				err = a.store.startRound(a.connection.Fingerprint, kinds, extractionRoutes())
			}
			if errors.Is(err, errListsUnread) {
				failure(w, err.Error())
				return
			}
			if err != nil {
				workspaceFailure(w)
				return
			}
		}
		id, err = a.store.BeginExtraction(a.connection.Fingerprint, in.Resume)
	}
	if err != nil {
		failure(w, "Extraction checkpoint could not be opened. Start a pilot in a new workspace and use Resume to continue that pilot.")
		return
	}
	if !in.Resume {
		if _, err := a.store.db.Exec(`INSERT INTO extract_integrity VALUES(?,2,?)`, id, account); err != nil {
			workspaceFailure(w)
			return
		}
	}
	if kinds != nil {
		pilot, err := a.store.pilotSelection(id)
		if err == nil && len(pilot) == 0 {
			err = a.store.choose(id, kinds, extractionRoutes())
		}
		if err != nil {
			workspaceFailure(w)
			return
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.running = true
	a.current = "Starting extraction"
	a.mode = "extraction"
	a.message = ""
	c := a.client(a.connection)
	c.HTTP = patientHTTP(c.HTTP)
	c.Pacer = newPacer(a.extractPace, a.extractPace*2/5, until)
	a.work.Add(1)
	go func() {
		defer a.work.Done()
		err := extract(ctx, a.store, c, id, extractionRoutes(), func(label string) { a.mu.Lock(); a.current = label; a.mu.Unlock() })
		status, message := "api_pass_finished", "API pass finished. Review coverage, inaccessible resources and provider-export requirements. This is not a verified full-account backup."
		if summary, e := a.store.ExtractionStatus(); err == nil && e == nil && summary.Round > 0 {
			message = fmt.Sprintf("Caught up: %d new and %d changed records found, and any new files saved. Press Send to HyPlug to pass on just the difference.", summary.Added, summary.Changed)
		} else if err == nil && e == nil && summary.Parked > 0 {
			message = "Finished what you ticked. To get more, tick it and press Resume: nothing already saved is downloaded again."
		}
		if err != nil {
			status = "paused"
			message = "Extraction paused. Completed checkpoints are saved; check the connection and resume."
			var cooldown *CooldownError
			if errors.As(err, &cooldown) {
				message = cooldown.Error()
			}
			if errors.Is(err, context.Canceled) {
				message = "Paused. Completed checkpoints are saved."
			}
		}
		if _, err := a.store.db.Exec(`UPDATE extractions SET status=?,finished=? WHERE id=?`, status, time.Now().UTC().Format(time.RFC3339Nano), id); err != nil {
			message = "Extraction stopped; final status could not be saved."
		}
		a.mu.Lock()
		a.running = false
		a.current = ""
		a.message = message
		a.mu.Unlock()
	}()
	reply(w, 202, map[string]bool{"ok": true})
}

func (a *App) sourceUpload(w http.ResponseWriter, r *http.Request) {
	if !a.beginTransfer() {
		failure(w, "Unlock the workspace and pause other work first")
		return
	}
	defer a.endTransfer()
	current, err := a.store.ExtractionStatus()
	if err != nil {
		workspaceFailure(w)
		return
	}
	if a.pilotMode || len(current.PilotIDs) > 0 {
		failure(w, "Use another workspace for provider files")
		return
	}
	name := r.URL.Query().Get("name")
	entity := r.URL.Query().Get("entity")
	idField := r.URL.Query().Get("idField")
	kind := r.URL.Query().Get("source")
	if name == "" || len(name) > 1024 || strings.ContainsRune(name, 0) || !sourceLabel.MatchString(entity) || len(idField) > 128 || (kind != "jobadder_backup" && kind != "mailbox" && kind != "other") {
		failure(w, "Choose a file and valid source type")
		return
	}
	// Large uploads stream directly to encrypted chunks. Stop stalled transfers,
	// but do not impose the normal short JSON request timeout on a backup.
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(2 * time.Minute))
	_ = controller.SetWriteDeadline(time.Time{})
	r.Body = http.MaxBytesReader(w, r.Body, maxSourceBytes)
	b, err := a.store.PutBlob(r.Context(), &uploadReader{r.Body, controller})
	if err != nil {
		failure(w, "Upload interrupted or could not be saved. Retry the file.")
		return
	}
	id, err := a.store.addImport(b, name, kind)
	if err != nil {
		workspaceFailure(w)
		return
	}
	_ = a.store.ingestSource(r.Context(), id, b, name, entity, idField)
	reply(w, 201, map[string]any{"id": id, "blob": b, "originalPreserved": true})
}

type uploadReader struct {
	reader     interface{ Read([]byte) (int, error) }
	controller *http.ResponseController
}

func (r *uploadReader) Read(p []byte) (int, error) {
	_ = r.controller.SetReadDeadline(time.Now().Add(2 * time.Minute))
	return r.reader.Read(p)
}

func (a *App) extractionReport(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	unlocked, running := a.unlocked, a.running
	a.mu.Unlock()
	if !unlocked {
		failure(w, "Unlock the workspace")
		return
	}
	a.reportMu.Lock()
	defer a.reportMu.Unlock()
	// A big account takes seconds to count: a run is not counted all the time.
	if running && time.Since(a.reportAt) < 10*a.reportCost {
		reply(w, 200, a.shownReport)
		return
	}
	began := time.Now()
	report, err := a.store.reader().extractionReport()
	if err != nil {
		workspaceFailure(w)
		return
	}
	a.shownReport, a.reportAt, a.reportCost = report, time.Now(), time.Since(began)
	reply(w, 200, report)
}

func (a *App) beginTransfer() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.unlocked || a.running || a.transferring || a.connecting || a.closing {
		return false
	}
	a.transferring = true
	return true
}
func (a *App) endTransfer() { a.mu.Lock(); a.transferring = false; a.mu.Unlock() }
