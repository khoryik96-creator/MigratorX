package main

// The HyPlug side of Send to HyPlug: the few calls MigratorX makes with a
// code made in HyPlug's Settings › JobAdder import. The code can only send
// the export and ask for its import; it is kept sealed in the workspace.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var transferCode = regexp.MustCompile(`^hpjx_[0-9a-f]{48}$`)

// hyplugAddress checks and tidies the address HyPlug's page shows: HTTPS
// (plain HTTP only on this computer), no path, user or query.
func hyplugAddress(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("paste the address shown on HyPlug's Settings › JobAdder import page, like https://hyplug.youragency.com")
	}
	host := strings.ToLower(u.Hostname())
	local := host == "localhost" || host == "127.0.0.1"
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return "", errors.New("the HyPlug address must start with https:// (the code must not travel unencrypted)")
	}
	if p := strings.TrimSuffix(u.Path, "/"); p != "" {
		return "", errors.New("paste only HyPlug's address, without a page after it")
	}
	return u.Scheme + "://" + u.Host, nil
}

func hyplugHTTP() *http.Client {
	return &http.Client{Timeout: 3 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirect refused") }}
}

// HyPlug is a HyPlug server, as a Send to HyPlug code reaches it.
type HyPlug struct {
	Base, Code string
	HTTP       *http.Client
}

type hpFile struct {
	Kind     string `json:"kind"`
	Digest   string `json:"digest"`
	Size     int64  `json:"size"`
	Received int64  `json:"received"`
	Complete bool   `json:"complete"`
}

type hpRun struct {
	ID       string         `json:"id"`
	Action   string         `json:"action"`
	Status   string         `json:"status"`
	Progress string         `json:"progress"`
	Error    *string        `json:"error"`
	Summary  map[string]any `json:"summary"`
}

type hpSession struct {
	ChunkBytes int64    `json:"chunkBytes"`
	FreeBytes  int64    `json:"freeBytes"`
	Files      []hpFile `json:"files"`
	Run        *hpRun   `json:"run"`
}

// held is what HyPlug holds of a file (zero: none of it).
func (s hpSession) held(kind, digest string) hpFile {
	for _, f := range s.Files {
		if f.Kind == kind && f.Digest == digest {
			return f
		}
	}
	return hpFile{}
}

// hpError is HyPlug's answer to a request it refused.
type hpError struct {
	Status  int
	Code    string
	Message string
	Details map[string]any
}

func (e *hpError) Error() string {
	if e.Message != "" {
		return "HyPlug: " + e.Message
	}
	return fmt.Sprintf("HyPlug answered %d", e.Status)
}

// retryable: worth sending again after a wait (HyPlug restarting, busy, or a gateway's error).
func (e *hpError) retryable() bool { return e.Status == 429 || e.Status >= 500 && e.Status != 507 }

func (h *HyPlug) do(ctx context.Context, method, path, contentType string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, h.Base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+h.Code)
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := h.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return err
	}
	if res.StatusCode >= 300 {
		e := &hpError{Status: res.StatusCode}
		var body struct {
			Error struct {
				Code    string         `json:"code"`
				Message string         `json:"message"`
				Details map[string]any `json:"details"`
			} `json:"error"`
		}
		if json.Unmarshal(raw, &body) == nil {
			e.Code, e.Message, e.Details = body.Error.Code, body.Error.Message, body.Error.Details
		}
		if res.StatusCode == 401 && e.Message == "" {
			e.Message = "the Send to HyPlug code was not accepted (revoked, expired or mistyped). Make a new one in HyPlug's Settings › JobAdder import."
		}
		return e
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// Session is what HyPlug holds of what was sent, the size of a piece, and its newest run.
func (h *HyPlug) Session(ctx context.Context) (hpSession, error) {
	var s hpSession
	err := h.do(ctx, http.MethodGet, "/v1/jobadder/transfer/session", "", nil, &s)
	if err == nil && s.ChunkBytes < 1 {
		err = errors.New("HyPlug did not say how big a piece may be")
	}
	return s, err
}

// sendFile is a file of the export as HyPlug knows it.
type sendFile struct {
	Kind, Digest string
	Part         ObjectPart // a part's range ("manifest": none)
}

// Upload sends bytes [offset, offset+len(chunk)) of a file of size bytes.
func (h *HyPlug) Upload(ctx context.Context, f sendFile, size, offset int64, chunk []byte) (hpFile, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fields := [][2]string{{"kind", f.Kind}, {"digest", f.Digest}, {"size", strconv.FormatInt(size, 10)}, {"offset", strconv.FormatInt(offset, 10)}}
	if f.Kind == "part" {
		fields = append(fields, [2]string{"first", strconv.FormatInt(f.Part.First, 10)}, [2]string{"last", strconv.FormatInt(f.Part.Last, 10)},
			[2]string{"files", strconv.FormatInt(f.Part.Files, 10)})
	}
	for _, kv := range fields {
		if err := w.WriteField(kv[0], kv[1]); err != nil {
			return hpFile{}, err
		}
	}
	part, err := w.CreateFormFile("chunk", f.Kind+".zip")
	if err != nil {
		return hpFile{}, err
	}
	if _, err := part.Write(chunk); err != nil {
		return hpFile{}, err
	}
	if err := w.Close(); err != nil {
		return hpFile{}, err
	}
	var got hpFile
	err = h.do(ctx, http.MethodPost, "/v1/jobadder/transfer/uploads", w.FormDataContentType(), &buf, &got)
	return got, err
}

// Import asks HyPlug to import the export whose manifest it holds.
func (h *HyPlug) Import(ctx context.Context, manifest string) (hpRun, error) {
	body, err := json.Marshal(map[string]string{"manifest": manifest})
	if err != nil {
		return hpRun{}, err
	}
	var run hpRun
	err = h.do(ctx, http.MethodPost, "/v1/jobadder/transfer/imports", "application/json", bytes.NewReader(body), &run)
	return run, err
}
