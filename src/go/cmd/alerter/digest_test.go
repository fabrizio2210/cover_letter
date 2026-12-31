package main

import (
	"strings"
	"testing"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/internal/jobfilter"
	common "github.com/fabrizio2210/cover_letter/src/go/internal/proto/common"
)

func TestRenderDigestIncludesEscapedSectionsAndFilteredLink(t *testing.T) {
	alert := &common.JobAlert{
		Id:   "alert-1",
		Name: "Remote <Go>",
		Filter: &common.JobAlertFilter{
			IdentityId:        "507f1f77bcf86cd799439011",
			CompanyId:         "507f1f77bcf86cd799439012",
			Search:            "go & rust",
			ScoreThreshold:    3.5,
			MinPreferencesMet: 2,
			RemoteOnly:        true,
			HideClosed:        true,
		},
	}
	evaluation := Evaluation{
		NewJobs: []*common.JobAlertTrackedJob{
			{JobId: "a", Title: `<script>alert("x")</script>`, CompanyName: "Acme & Co", SourceUrl: "https://example.com/a", WeightedScore: 4.2, IsOpen: true},
		},
		RetiredJobs: []*common.JobAlertTrackedJob{
			{JobId: "b", Title: "Old Job", CompanyName: "Old Co", SourceUrl: "javascript:alert(1)", IsOpen: true},
		},
	}
	now := time.Date(2026, 1, 5, 8, 0, 0, 0, time.UTC)
	subject, html, text, err := RenderDigest("https://jobs.example.com/", alert, evaluation, now, 25)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(subject, "1 new, 1 retired") {
		t.Fatalf("unexpected subject: %q", subject)
	}
	if strings.Contains(html, "<script>") {
		t.Fatalf("title was not escaped: %s", html)
	}
	if !strings.Contains(html, "&lt;script&gt;") || !strings.Contains(html, "Acme &amp; Co") {
		t.Fatalf("expected escaped content in HTML: %s", html)
	}
	if strings.Contains(html, `href="javascript:alert(1)"`) || !strings.Contains(html, `href="#"`) {
		t.Fatalf("unsafe URL was not neutralized: %s", html)
	}
	for _, expected := range []string{
		"identityId=507f1f77bcf86cd799439011",
		"companyId=507f1f77bcf86cd799439012",
		"search=go&#43;%26&#43;rust",
		"score_threshold=3.5",
		"min_preferences_met=2",
		"remote_only=true",
		"hide_closed=true",
		"New Jobs (1)",
		"Retired Jobs (1)",
	} {
		if !strings.Contains(html, expected) {
			t.Fatalf("expected %q in HTML: %s", expected, html)
		}
	}
	if !strings.Contains(text, "New Jobs (1)") || !strings.Contains(text, "Retired Jobs (1)") {
		t.Fatalf("missing sections in text digest: %s", text)
	}
	if strings.Contains(text, "javascript:") {
		t.Fatalf("unsafe URL leaked into text digest: %s", text)
	}
}

func TestRenderDigestCapsTotalDisplayedItems(t *testing.T) {
	alert := &common.JobAlert{Id: "alert-1", Name: "Many", Filter: &common.JobAlertFilter{}}
	evaluation := Evaluation{
		NewJobs: []*common.JobAlertTrackedJob{
			{JobId: "1", Title: "One", IsOpen: true},
			{JobId: "2", Title: "Two", IsOpen: true},
			{JobId: "3", Title: "Three", IsOpen: true},
		},
		RetiredJobs: []*common.JobAlertTrackedJob{
			{JobId: "4", Title: "Four", IsOpen: false},
			{JobId: "5", Title: "Five", IsOpen: false},
		},
	}
	_, html, text, err := RenderDigest("https://jobs.example.com", alert, evaluation, time.Now(), 3)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html, "… and 2 more retired jobs.") {
		t.Fatalf("expected cap overflow notice in HTML: %s", html)
	}
	if !strings.Contains(text, "... and 2 more retired jobs.") {
		t.Fatalf("expected cap overflow notice in text: %s", text)
	}
	if strings.Contains(html, "Four") {
		t.Fatalf("capped item should not be rendered: %s", html)
	}
}

func TestBuildDiscoveryURLWithoutFilterParams(t *testing.T) {
	got := buildDiscoveryURL("https://jobs.example.com/", jobfilter.Filter{})
	if got != "https://jobs.example.com/dashboard/job-discovery" {
		t.Fatalf("unexpected URL: %q", got)
	}
}
