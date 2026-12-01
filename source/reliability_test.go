package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestInterruptedDownloadLeavesNoSavedObject(t *testing.T) {
	s := testStore(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "200")
		_, _ = io.WriteString(w, "partial")
	}))
	defer server.Close()
	response, err := server.Client().Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if _, err = s.putBlob(context.Background(), response.Body, declaredLength(response)); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("broken body should stay retryable, got %v", err)
	}
	parts, err := s.exportParts()
	if err != nil || len(parts) != 0 {
		t.Fatal("broken file became an export object", err)
	}
	if _, err = s.putBlob(context.Background(), strings.NewReader("complete"), 8); err != nil {
		t.Fatal(err)
	}
}

func TestStaleManifestTicketCannotBeRedeemed(t *testing.T) {
	a := testApp(t)
	resp := call(a, "POST", "/api/download-ticket", `{"manifest":true,"part":0}`, true)
	var ticket struct{ URL string }
	if err := json.Unmarshal(resp.Body.Bytes(), &ticket); err != nil || resp.Code != 200 {
		t.Fatal("create ticket", err)
	}
	if _, err := a.store.PutBlob(context.Background(), strings.NewReader("later file")); err != nil {
		t.Fatal(err)
	}
	if resp := call(a, "GET", ticket.URL, "", false); resp.Code != 400 {
		t.Fatal("stale ticket served a changed manifest")
	}
}

func TestAgencyKeyDoesNotDependOnOperator(t *testing.T) {
	first := Connection{AccountID: "42", Instance: "eu", UserID: "1"}
	next := first
	next.UserID = "2"
	if sourceAccountKey(first) == "" || sourceAccountKey(first) != sourceAccountKey(next) {
		t.Fatal("operator changed agency key")
	}
	next.AccountID = "43"
	if sourceAccountKey(first) == sourceAccountKey(next) || sourceAccountKey(Connection{UserID: "1"}) != "" {
		t.Fatal("wrong agency accepted")
	}
}
func TestProviderMissingIDAndMalformedMember(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	for _, member := range []struct{ name, body string }{
		{"bad.csv", "ID,ID\n1,1\n"},
		{"good.csv", "ID,Name\n17,Example\n18,Second\n"},
	} {
		w, err := z.Create(member.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(w, member.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := s.PutBlob(ctx, &data)
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.addImport(b, "vendor.zip", "jobadder_backup")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ingestSource(ctx, id, b, "vendor.zip", "candidates", ""); err == nil {
		t.Fatal("malformed member went unreported")
	}
	all, err := s.sourceImports()
	if err != nil || len(all) != 1 || all[0].Records != 2 || all[0].MissingIDs != 2 || !strings.Contains(all[0].Message, "original ID column") {
		t.Fatalf("following rows were lost or missing IDs were unreported: %+v (%v)", all, err)
	}
}

func TestOpportunityNotesKeepScopeAndExactID(t *testing.T) {
	var route ExtractRoute
	for _, r := range extractionRoutes() {
		if r.Path == opportunityNotes {
			route = r
		}
	}
	if route.Path == "" || equivalentSource(route) != "" {
		t.Fatal("dedicated opportunity note route got skipped")
	}
	value, err := decodePage([]byte(`{"items":[{"id":9007199254740993,"textPartial":"note"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	index := indexPage(ExtractTask{Bindings: map[string]string{"opportunityId": "opp"}}, route, value, nil)
	if len(index.Edges) != 1 || index.Edges[0].From.ID != "opp" || index.Edges[0].To.ID != "9007199254740993" {
		t.Fatal("opportunity note ID or link lost", index.Edges)
	}
}

func TestExportRefusesMissingNativeReference(t *testing.T) {
	s := testStore(t)
	_, err := s.db.Exec(`INSERT INTO extract_fetches(task_id,blob_id,native,metadata,observed) VALUES(999,'missing',1,'','')`)
	if err != nil {
		t.Fatal(err)
	}
	if archive, err := s.prepareExtractionManifest(context.Background(), true); err == nil {
		archive.Close()
		t.Fatal("broken archive link exported")
	}
}

func TestOldExtractionMustStayInSeparateWorkspace(t *testing.T) {
	a := testApp(t)
	a.connection = Connection{Fingerprint: "same-workspace"}
	if _, err := a.store.BeginExtraction(a.connection.Fingerprint, false); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"resume":true}`, `{"resume":false}`} {
		result := call(a, "POST", "/api/extract", body, true)
		if result.Code != 400 || !strings.Contains(result.Body.String(), "new workspace") {
			t.Fatal("legacy evidence could be mixed into a verified export")
		}
	}
}
