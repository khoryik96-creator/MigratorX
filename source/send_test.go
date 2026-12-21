package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeHyPlug answers Send to HyPlug's calls as HyPlug does: pieces from
// where its copy ends, a file checked once whole (a part by its objects
// list's digest, a manifest by its SHA-256), and an import asked for.
type fakeHyPlug struct {
	t      *testing.T
	mu     sync.Mutex
	chunk  int64
	files  map[string]*fakeFile // kind/digest
	pieces map[string]int       // pieces received per kind/digest
	runs   []string             // manifests asked to import
	lose   int                  // answers to lose (the piece is kept, the answer is a 502)
}
type fakeFile struct {
	hpFile
	data []byte
}

func newFakeHyPlug(t *testing.T) (*fakeHyPlug, *httptest.Server) {
	f := &fakeHyPlug{t: t, chunk: 64 << 10, files: map[string]*fakeFile{}, pieces: map[string]int{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeHyPlug) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+testCode {
		w.WriteHeader(401)
		return
	}
	refuse := func(status int, code string, details map[string]any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": code, "message": code, "details": details}})
	}
	switch r.URL.Path {
	case "/v1/jobadder/transfer/session":
		s := hpSession{ChunkBytes: f.chunk, FreeBytes: -1}
		for _, file := range f.files {
			s.Files = append(s.Files, file.hpFile)
		}
		if len(f.runs) > 0 {
			s.Run = &hpRun{ID: "jxr_1", Action: "import", Status: "done"}
		}
		_ = json.NewEncoder(w).Encode(s)
	case "/v1/jobadder/transfer/imports":
		var in struct{ Manifest string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		if file := f.files["manifest/"+in.Manifest]; file == nil || !file.Complete {
			refuse(422, "JOBADDER_TRANSFER_INCOMPLETE", nil)
			return
		}
		f.runs = append(f.runs, in.Manifest)
		w.WriteHeader(202)
		_ = json.NewEncoder(w).Encode(hpRun{ID: "jxr_1", Action: "import", Status: "queued"})
	case "/v1/jobadder/transfer/uploads":
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			f.t.Error(err)
			return
		}
		kind, digest := r.FormValue("kind"), r.FormValue("digest")
		size, _ := strconv.ParseInt(r.FormValue("size"), 10, 64)
		offset, _ := strconv.ParseInt(r.FormValue("offset"), 10, 64)
		part, _, err := r.FormFile("chunk")
		if err != nil {
			f.t.Error(err)
			return
		}
		chunk, _ := io.ReadAll(part)
		if int64(len(chunk)) > f.chunk {
			refuse(400, "VALIDATION_FAILED", nil)
			return
		}
		key := kind + "/" + digest
		file := f.files[key]
		if file == nil {
			file = &fakeFile{hpFile: hpFile{Kind: kind, Digest: digest, Size: size}}
			f.files[key] = file
		}
		if file.Complete {
			_ = json.NewEncoder(w).Encode(file.hpFile)
			return
		}
		if offset != file.Received {
			refuse(409, "JOBADDER_TRANSFER_OFFSET", map[string]any{"received": file.Received})
			return
		}
		f.pieces[key]++
		file.data = append(file.data, chunk...)
		file.Received += int64(len(chunk))
		if file.Received == file.Size {
			if why := checkFake(kind, digest, file.data); why != "" {
				delete(f.files, key)
				refuse(422, "JOBADDER_TRANSFER_BAD_FILE", nil)
				f.t.Error(why)
				return
			}
			file.Complete = true
		}
		if f.lose > 0 {
			f.lose--
			w.WriteHeader(502)
			return
		}
		_ = json.NewEncoder(w).Encode(file.hpFile)
	default:
		w.WriteHeader(404)
	}
}

// checkFake checks a whole file as HyPlug does ("" when it is as said).
func checkFake(kind, digest string, data []byte) string {
	if kind == "manifest" {
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != digest {
			return "manifest SHA-256 differs"
		}
		return ""
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err.Error()
	}
	r, err := z.Open("objects.json")
	if err != nil {
		return err.Error()
	}
	var objects []struct {
		Ordinal int64  `json:"ordinal"`
		ID      string `json:"id"`
		SHA     string `json:"sha256"`
		Bytes   int64  `json:"bytes"`
	}
	if err := json.NewDecoder(r).Decode(&objects); err != nil {
		return err.Error()
	}
	h := sha256.New()
	for _, o := range objects {
		fmt.Fprintf(h, "%d %s %s %d\n", o.Ordinal, o.ID, o.SHA, o.Bytes)
	}
	if hex.EncodeToString(h.Sum(nil)) != digest {
		return "part digest differs from its objects list (HyPlug's ObjectsDigest)"
	}
	return ""
}

func (f *fakeHyPlug) count(kind string) (files, pieces int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for key, n := range f.pieces {
		if strings.HasPrefix(key, kind+"/") {
			files++
			pieces += n
		}
	}
	return files, pieces
}

const testCode = "hpjx_0123456789abcdef0123456789abcdef0123456789abcdef"

func addBlobs(t *testing.T, s *Store, from, n int) {
	t.Helper()
	for i := from; i < from+n; i++ {
		if _, err := s.PutBlob(context.Background(), strings.NewReader(fmt.Sprintf(`{"candidateId":%d,"firstName":"Synthetic %d","notes":"%s"}`, i, i, strings.Repeat("x", 120)))); err != nil {
			t.Fatal(err)
		}
	}
}

func send(t *testing.T, a *App, srv *httptest.Server) SendState {
	t.Helper()
	settings, err := a.store.SendSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.Address, settings.Code = srv.URL, testCode
	if !a.beginTransfer() {
		t.Fatal("transfer not begun")
	}
	a.send = SendState{Sending: true}
	if err := a.sendExport(context.Background(), &HyPlug{Base: srv.URL, Code: testCode, HTTP: hyplugHTTP()}, settings); err != nil {
		t.Fatal(err)
	}
	if a.transferring {
		t.Fatal("transfer left held")
	}
	return a.send
}

func TestSendToHyPlugSendsOnlyWhatHyPlugLacks(t *testing.T) {
	a := testApp(t)
	fake, srv := newFakeHyPlug(t)
	addBlobs(t, a.store, 0, 2005) // parts of 1,000, 1,000 and 5 objects
	parts, err := a.store.exportParts()
	if err != nil || len(parts) != 3 {
		t.Fatal(parts, err)
	}

	state := send(t, a, srv)
	files, pieces := fake.count("part")
	if files != 3 || pieces <= 3 {
		t.Fatalf("every part sent, in pieces: %d files, %d pieces", files, pieces)
	}
	if n, _ := fake.count("manifest"); n != 1 || len(fake.runs) != 1 {
		t.Fatal("manifest sent and its import asked for", n, fake.runs)
	}
	if state.FilesDone != 4 || state.Skipped != 0 || state.Run == nil || state.Run.Status != "done" {
		t.Fatalf("%+v", state)
	}

	// Nothing new in the workspace: nothing goes.
	state = send(t, a, srv)
	if files, _ := fake.count("part"); files != 3 || len(fake.runs) != 1 || !strings.Contains(state.Message, "Nothing was sent") {
		t.Fatalf("sent again: %d part files, %d runs, %q", files, len(fake.runs), state.Message)
	}

	// People went on using JobAdder: three more objects. Only the grown
	// last part and a new manifest go; the first two parts stay.
	addBlobs(t, a.store, 3000, 3)
	before := map[string]int{}
	for k, v := range fake.pieces {
		before[k] = v
	}
	state = send(t, a, srv)
	if state.Skipped != 2 || state.FilesDone != 2 || len(fake.runs) != 2 {
		t.Fatalf("%+v runs %v", state, fake.runs)
	}
	for _, p := range parts[:2] {
		if fake.pieces["part/"+p.Digest] != before["part/"+p.Digest] {
			t.Fatal("an unchanged part was sent again")
		}
	}
}

// A piece arrives but its answer is lost on the way back: the piece is
// sent again, HyPlug says how much it holds, and the send goes on from
// there (nothing twice in the file).
func TestALostAnswerGoesOnFromWhatHyPlugHolds(t *testing.T) {
	a := testApp(t)
	fake, srv := newFakeHyPlug(t)
	addBlobs(t, a.store, 0, 900)
	fake.lose = 1
	state := send(t, a, srv)
	if state.FilesDone != 2 || len(fake.runs) != 1 {
		t.Fatalf("%+v", state)
	}
	for key, file := range fake.files {
		if !file.Complete {
			t.Fatal(key, "not whole")
		}
	}
}

func TestSendToHyPlugTakesOnlyAnHTTPSAddressAndAWholeCode(t *testing.T) {
	for raw, want := range map[string]string{
		"https://hyplug.agency.example/":    "https://hyplug.agency.example",
		" https://hyplug.agency.example ":   "https://hyplug.agency.example",
		"http://localhost:5173":             "http://localhost:5173",
		"http://hyplug.agency.example":      "",
		"https://hyplug.agency.example/x":   "",
		"https://u:p@hyplug.agency.example": "",
		"hyplug.agency.example":             "",
	} {
		got, err := hyplugAddress(raw)
		if (err == nil) != (want != "") || got != want {
			t.Errorf("%q: got %q, %v", raw, got, err)
		}
	}
	a := testApp(t)
	if w := call(a, "POST", "/api/send/settings", `{"address":"https://hyplug.agency.example","code":"hpjx_short"}`, true); w.Code != 400 {
		t.Fatal("a cut-off code was kept")
	}
	if w := call(a, "POST", "/api/send/settings", `{"address":"https://hyplug.agency.example","code":"`+testCode+`"}`, true); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	w := call(a, "GET", "/api/send", "", true)
	if !strings.Contains(w.Body.String(), `"code":"hpjx_0123…"`) || strings.Contains(w.Body.String(), testCode) {
		t.Fatal("the code must never be shown again", w.Body.String())
	}
}
