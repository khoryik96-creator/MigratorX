package main

// Send to HyPlug: the export goes straight to HyPlug, which imports it by
// itself. Only what HyPlug does not hold yet is sent: the parts before the
// last never change, so a later send (people still using JobAdder) carries
// the grown last part, any new parts and a new manifest. Each file goes in
// pieces from where HyPlug's copy ends, so a send cut short goes on.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// SendSettings are where and how to send (sealed in the workspace), and
// what was last sent.
type SendSettings struct {
	Address      string `json:"address"`
	Code         string `json:"code"`
	LastSnapshot string `json:"lastSnapshot"` // the workspace's snapshot when last sent whole
	LastManifest string `json:"lastManifest"` // that send's manifest digest
}

func (s *Store) SendSettings() (SendSettings, error) {
	var out SendSettings
	var body []byte
	err := s.db.QueryRow(`SELECT value FROM metadata WHERE key='hyplug_send'`).Scan(&body)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return out, nil
		}
		return out, err
	}
	raw, err := unseal(s.key, body)
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(raw, &out)
}

func (s *Store) SaveSendSettings(v SendSettings) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	body, err := seal(s.key, raw)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO metadata VALUES('hyplug_send',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, body)
	return err
}

// SendState is a send as the page shows it.
type SendState struct {
	Sending    bool   `json:"sending"`
	Phase      string `json:"phase"`
	SentBytes  int64  `json:"sentBytes"`
	TotalBytes int64  `json:"totalBytes"`
	Files      int    `json:"files"`
	FilesDone  int    `json:"filesDone"`
	Skipped    int    `json:"skipped"` // files HyPlug held already
	Message    string `json:"message"`
	Error      string `json:"error"`
	Run        *hpRun `json:"run"`
}

func (a *App) sendUpdate(f func(*SendState)) { a.mu.Lock(); f(&a.send); a.mu.Unlock() }
func (a *App) say(phase string)              { a.sendUpdate(func(s *SendState) { s.Phase = phase }) }

// pieceTries is how often a piece is tried before the send stops (it goes
// on from there when started again).
const pieceTries = 6

// sendExport sends what HyPlug lacks and asks for its import. The caller
// holds the transfer (beginTransfer): it is let go once the manifest and
// the parts' list are made, so extraction may go on while files travel.
func (a *App) sendExport(ctx context.Context, h *HyPlug, settings SendSettings) error {
	released := false
	release := func() {
		if !released {
			released = true
			a.endTransfer()
		}
	}
	defer release()
	a.say("Checking what HyPlug already has…")
	session, err := h.Session(ctx)
	if err != nil {
		return err
	}
	snapshot, err := a.store.exportSnapshot()
	if err != nil {
		return err
	}
	if snapshot == settings.LastSnapshot && session.held("manifest", settings.LastManifest).Complete {
		a.sendUpdate(func(s *SendState) { s.Message = "HyPlug already has everything in this workspace. Nothing was sent." })
		return a.watchRun(ctx, h)
	}
	parts, err := a.store.exportParts()
	if err != nil {
		return err
	}
	a.say("Packing the export's indexes…")
	manifest, err := a.store.prepareExtractionManifest(ctx, a.demo)
	if err != nil {
		return fmt.Errorf("the export could not be packed: %w", err)
	}
	defer manifest.Close()
	release() // the manifest and the parts it lists are fixed now
	digest, size, err := fileDigest(manifest)
	if err != nil {
		return err
	}
	var todo []ObjectPart
	var total int64
	for _, p := range parts {
		if held := session.held("part", p.Digest); !held.Complete {
			todo = append(todo, p)
			total += p.Bytes - held.Received
		}
	}
	sendManifest := !session.held("manifest", digest).Complete
	if sendManifest {
		total += size
	}
	a.sendUpdate(func(s *SendState) {
		s.Files, s.Skipped, s.TotalBytes = len(todo), len(parts)-len(todo), total
		if sendManifest {
			s.Files++
		}
	})
	if session.FreeBytes >= 0 && session.FreeBytes < total+(256<<20) {
		return fmt.Errorf("HyPlug's server has %s free; this send needs about %s. Free space there first", humanBytes(session.FreeBytes), humanBytes(total))
	}
	for i, p := range todo {
		a.say(fmt.Sprintf("Packing part %d of %d…", i+1, len(todo)))
		f, err := a.store.prepareObjectPart(ctx, p)
		if err != nil {
			return fmt.Errorf("part %d could not be packed: %w", i+1, err)
		}
		info, err := f.Stat()
		if err == nil {
			a.say(fmt.Sprintf("Sending part %d of %d…", i+1, len(todo)))
			err = a.sendOne(ctx, h, sendFile{Kind: "part", Digest: p.Digest, Part: p}, f, info.Size(), session)
		}
		f.Close()
		if err != nil {
			return err
		}
	}
	if sendManifest {
		a.say("Sending the manifest…")
		if err := a.sendOne(ctx, h, sendFile{Kind: "manifest", Digest: digest}, manifest, size, session); err != nil {
			return err
		}
	}
	a.say("Asking HyPlug to import it…")
	for {
		_, err = h.Import(ctx, digest)
		var refused *hpError
		if !errors.As(err, &refused) || refused.Code != "JOBADDER_TRANSFER_BUSY" {
			break
		}
		a.say("HyPlug is busy with another run; waiting for it to finish…")
		if err := wait(ctx, 30*time.Second); err != nil {
			return err
		}
	}
	if err != nil {
		return err
	}
	settings.LastSnapshot, settings.LastManifest = snapshot, digest
	if err := a.store.SaveSendSettings(settings); err != nil {
		return err
	}
	a.sendUpdate(func(s *SendState) {
		s.Message = fmt.Sprintf("Sent %d files (%d HyPlug had already). HyPlug is importing them.", s.Files, s.Skipped)
	})
	return a.watchRun(ctx, h)
}

// sendOne sends a file in pieces from where HyPlug's copy ends, each tried
// again after a wait when the line or HyPlug fails.
func (a *App) sendOne(ctx context.Context, h *HyPlug, f sendFile, r io.ReaderAt, size int64, session hpSession) error {
	offset := session.held(f.Kind, f.Digest).Received
	if offset > size {
		offset = 0
	}
	buf := make([]byte, session.ChunkBytes)
	for offset < size {
		n := min(session.ChunkBytes, size-offset)
		if _, err := r.ReadAt(buf[:n], offset); err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		var got hpFile
		var err error
		for try := 1; ; try++ {
			got, err = h.Upload(ctx, f, size, offset, buf[:n])
			var refused *hpError
			retry := err != nil && ctx.Err() == nil && (!errors.As(err, &refused) || refused.retryable())
			if !retry || try == pieceTries {
				break
			}
			if werr := wait(ctx, time.Duration(1<<try)*time.Second); werr != nil {
				return werr
			}
		}
		var refused *hpError
		if errors.As(err, &refused) && refused.Code == "JOBADDER_TRANSFER_OFFSET" {
			held, ok := refused.Details["received"].(float64)
			if !ok || int64(held) > size {
				return err
			}
			offset = int64(held) // HyPlug holds more or less than thought: go on from there
			continue
		}
		if err != nil {
			return err
		}
		a.sendUpdate(func(s *SendState) { s.SentBytes += got.Received - offset })
		offset = got.Received
		if got.Complete {
			break
		}
	}
	a.sendUpdate(func(s *SendState) { s.FilesDone++ })
	return nil
}

// watchRun shows HyPlug's newest run until it ends (or the page stops watching).
func (a *App) watchRun(ctx context.Context, h *HyPlug) error {
	for {
		session, err := h.Session(ctx)
		if err != nil {
			return err
		}
		a.sendUpdate(func(s *SendState) { s.Run = session.Run })
		if session.Run == nil || session.Run.Status == "done" || session.Run.Status == "failed" {
			return nil
		}
		a.say("HyPlug is importing…")
		if err := wait(ctx, 5*time.Second); err != nil {
			return err
		}
	}
}

func fileDigest(f *os.File) (string, int64, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", 0, err
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	default:
		return fmt.Sprintf("%d KB", n>>10)
	}
}
