package hh_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"jobstack/internal/hh"
)

func TestClient_AuthSuccess(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/applicant/my_resumes" {
			_, _ = w.Write([]byte(`<html><body><div data-qa="resume" data-qa-id="123">Active Resume</div></body></html>`))
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	client := hh.NewWithBaseURL(ts.URL, "test_cookie=val")
	err := client.Auth(context.Background())
	if err != nil {
		t.Fatalf("expected auth success, got %v", err)
	}
}

func TestClient_AuthExpired(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><body><form action="/account/login"></form></body></html>`))
	}))
	defer ts.Close()

	client := hh.NewWithBaseURL(ts.URL, "test_cookie=expired")
	err := client.Auth(context.Background())
	if err == nil {
		t.Fatal("expected auth error for login redirect, got nil")
	}
}

func TestClient_SearchAndGet(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search/vacancy":
			_, _ = w.Write([]byte(`
				<html><body>
					<a href="/vacancy/1001">Job 1</a>
					<a href="/vacancy/1002">Job 2</a>
				</body></html>`))
		case "/vacancy/1001":
			_, _ = w.Write([]byte(`
				<html><head>
					<script type="application/ld+json">
					{
						"@type": "JobPosting",
						"title": "Senior Product Manager",
						"description": "<p>Lead product roadmap.</p>",
						"datePosted": "2026-10-10T12:00:00Z",
						"hiringOrganization": {"name": "Tech Corp"},
						"jobLocation": {"address": {"addressLocality": "Moscow"}},
						"baseSalary": {"currency": "RUR", "value": {"minValue": 250000, "maxValue": 350000}}
					}
					</script>
				</head></html>`))
		case "/vacancy/1002":
			_, _ = w.Write([]byte(`
				<html><head>
					<script type="application/ld+json">
					{
						"@type": "JobPosting",
						"title": "Product Marketing Lead",
						"description": "<p>GTM execution.</p>",
						"datePosted": "2026-10-10T12:00:00Z",
						"hiringOrganization": {"name": "Startup Inc"}
					}
					</script>
				</head></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	client := hh.NewWithBaseURL(ts.URL, "")
	client.FastSleep = true

	jobs, err := client.Search(context.Background(), "product", 2)
	if err != nil {
		t.Fatalf("unexpected error fetching jobs: %v", err)
	}

	if len(jobs) != 2 {
		t.Fatalf("expected 2 jobs, got %d", len(jobs))
	}
	if jobs[0].Title != "Senior Product Manager" || jobs[0].Employer != "Tech Corp" {
		t.Errorf("unexpected job 0 data: %+v", jobs[0])
	}
	if jobs[0].SalaryMin != 250000 || jobs[0].SalaryMax != 350000 {
		t.Errorf("unexpected salary range: min=%d max=%d", jobs[0].SalaryMin, jobs[0].SalaryMax)
	}
	if jobs[1].Title != "Product Marketing Lead" {
		t.Errorf("unexpected job 1 title: %s", jobs[1].Title)
	}
}

func TestClient_RaiseSuccess(t *testing.T) {
	raisedCount := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/applicant/my_resumes":
			_, _ = w.Write([]byte(`
				<html><body>
					<div data-qa="resume">
						<span data-qa-id="res-1">Resume 1</span>
						<button data-qa="resume-update-button">Поднять в поиске</button>
					</div>
					<div data-qa="resume">
						<span data-qa-id="res-2">Resume 2</span>
					</div>
				</body></html>`))
		case "/applicant/resumes/touch":
			raisedCount++
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	client := hh.NewWithBaseURL(ts.URL, "hhtoken=abc; _xsrf=token123")
	client.FastSleep = true

	res, err := client.RaiseCVs(context.Background())
	if err != nil {
		t.Fatalf("unexpected raise error: %v", err)
	}

	if res.Discovered != 2 {
		t.Errorf("expected 2 discovered resumes, got %d", res.Discovered)
	}
	if res.Actionable != 1 {
		t.Errorf("expected 1 actionable resume, got %d", res.Actionable)
	}
	if res.Raised != 1 || raisedCount != 1 {
		t.Errorf("expected 1 raised resume, got res.Raised=%d raisedCount=%d", res.Raised, raisedCount)
	}
}

func TestClient_Raise_EmbeddedState(t *testing.T) {
	raisedResumes := []string{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/applicant/my_resumes":
			// Simulates HeadHunter HTML page with embedded HTML-escaped JSON state
			htmlPayload := `<html><body>
				<div data-state="&#34;applicantResumes&#34;:[{&#34;_attributes&#34;:{&#34;hash&#34;:&#34;hash-1&#34;,&#34;canTouch&#34;:true,&#34;nextTouchAt&#34;:0}},{&#34;_attributes&#34;:{&#34;hash&#34;:&#34;hash-2&#34;,&#34;canTouch&#34;:false,&#34;nextTouchAt&#34;:9999999999999}}]}"></div>
			</body></html>`
			_, _ = w.Write([]byte(htmlPayload))
		case "/applicant/resumes/touch":
			resID := r.URL.Query().Get("resume")
			raisedResumes = append(raisedResumes, resID)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	client := hh.NewWithBaseURL(ts.URL, "token=1; _xsrf=csrf999")
	client.FastSleep = true

	res, err := client.RaiseCVs(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res.Discovered != 2 {
		t.Errorf("expected 2 discovered, got %d", res.Discovered)
	}
	if res.Actionable != 1 {
		t.Errorf("expected 1 actionable, got %d", res.Actionable)
	}
	if res.Raised != 1 {
		t.Errorf("expected 1 raised, got %d", res.Raised)
	}
	if len(raisedResumes) != 1 || raisedResumes[0] != "hash-1" {
		t.Errorf("unexpected raised resumes: %v", raisedResumes)
	}
}

func TestClient_Raise_AllActiveAdaptive(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/applicant/my_resumes" {
			// 1 hour in the future
			futureMs := time.Now().Add(1 * time.Hour).UnixMilli()
			htmlPayload := fmt.Sprintf(`<html><body>
				<div data-state="&#34;applicantResumes&#34;:[{&#34;_attributes&#34;:{&#34;hash&#34;:&#34;hash-1&#34;,&#34;canTouch&#34;:false,&#34;nextTouchAt&#34;:%d}}]}"></div>
			</body></html>`, futureMs)
			_, _ = w.Write([]byte(htmlPayload))
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	client := hh.NewWithBaseURL(ts.URL, "token=1; _xsrf=csrf999")
	client.FastSleep = true

	res, err := client.RaiseCVs(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res.Discovered != 1 || res.Actionable != 0 || res.Raised != 0 {
		t.Errorf("unexpected counts: %+v", res)
	}
	if res.NextTouchIn <= 0 {
		t.Errorf("expected NextTouchIn > 0, got %v", res.NextTouchIn)
	}
	if !strings.Contains(res.Message, "Ближайшее поднятие через") {
		t.Errorf("expected adaptive message, got: %s", res.Message)
	}
}

func TestClient_Raise_SessionExpired(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer ts.Close()

	client := hh.NewWithBaseURL(ts.URL, "token=expired")
	client.FastSleep = true

	_, err := client.RaiseCVs(context.Background())
	if !errors.Is(err, hh.ErrSessionExpired) {
		t.Fatalf("expected ErrSessionExpired, got %v", err)
	}
}
