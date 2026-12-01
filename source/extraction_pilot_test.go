package main

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestPilotUsesOnlySelectedCandidateAndTheirAttachments(t *testing.T) {
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Unlock("synthetic pilot workspace only"); err != nil {
		t.Fatal(err)
	}
	ids, err := pilotIDs([]string{"007", "7"})
	if err != nil || strings.Join(ids, ",") != "7" {
		t.Fatal("pilot did not canonicalize its selection")
	}
	run, err := s.beginPilot("synthetic", ids)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	client := &Client{Config: Connection{API: "https://api.jobadder.com/v2", AccessToken: "synthetic"}, HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.URL.Path)
		return demoExtraction(r)
	})}}
	if err := extract(context.Background(), s, client, run, extractionRoutes(), func(string) {}); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "/attachments", "/notes", "/attachments/9007199254740993"} {
		expected := "/v2/candidates/7" + suffix
		if !slices.Contains(paths, expected) {
			t.Errorf("pilot missed %s", expected)
		}
	}
	if !slices.Contains(paths, "/v2/notes/11111111-1111-4111-8111-111111111111") ||
		!slices.Contains(paths, "/v2/notes/11111111-1111-4111-8111-111111111111/attachments/22222222-2222-4222-8222-222222222222") {
		t.Fatal("pilot lost candidate note detail or attachment")
	}
	if len(paths) != 6 {
		t.Fatalf("pilot read beyond its scope: %v", paths)
	}
	if _, err := s.BeginExtraction("synthetic", false); err == nil {
		t.Fatal("pilot workspace accepted full extraction")
	}
	replay, err := s.BeginExtraction("synthetic", true)
	if err != nil || run != replay {
		t.Fatal("pilot checkpoint was not resumed")
	}
	if err := extract(context.Background(), s, client, replay, extractionRoutes(), func(string) {}); err != nil || len(paths) != 6 {
		t.Fatal("successful pilot checkpoints were downloaded again", err)
	}
}

func TestPilotIDsRejectsPaths(t *testing.T) {
	if _, err := pilotIDs([]string{"7/notes"}); err == nil {
		t.Fatal("path accepted as candidate ID")
	}
}

func TestPilotIDsAcceptCandidateLinks(t *testing.T) {
	ids, err := pilotIDs([]string{
		"https://au3.jobadder.com/candidates/41249217?tab=4",
		"au3.jobadder.com/candidates/7",
		"HTTPS://APP.JOBADDER.COM/Candidates/12/",
		"41249217",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids, []string{"12", "41249217", "7"}) {
		t.Fatalf("ids = %v", ids)
	}
	for _, bad := range []string{
		"https://au3.jobadder.com/contacts/7",
		"https://evil.example/candidates/7",
		"https://au3.jobadder.com/candidates/7/notes",
		"https://au3.jobadder.com.evil.example/candidates/7",
		"https://au3.jobadder.com/candidates/",
	} {
		if _, err := pilotIDs([]string{bad}); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
