package meta

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestPanelsFromAnnotationsUsesGrafanaPanelsOnly(t *testing.T) {
	panels := PanelsFromAnnotations(map[string]string{
		AnnotationGrafanaPanels: "CPU=https://grafana.local/d-solo/cpu?panelId=1,invalid,Memory=not-a-url",
	})

	if len(panels) != 1 {
		t.Fatalf("expected one valid panel, got %#v", panels)
	}
	if panels[0].Title != "CPU" || panels[0].URL != "https://grafana.local/d-solo/cpu?panelId=1" {
		t.Fatalf("unexpected panel: %#v", panels[0])
	}
}

func TestLinksFromAnnotations(t *testing.T) {
	links := LinksFromAnnotations(map[string]string{
		AnnotationLinks: "lucide:heart-pulse|Health=https://grafana.local/api/health,Runbook=/pages/on-call/grafana,Bad=ftp://bad.local,invalid",
	})

	if len(links) != 2 {
		t.Fatalf("expected two valid links, got %#v", links)
	}
	if links[0].Icon != "lucide:heart-pulse" || links[0].Label != "Health" ||
		links[0].URL != "https://grafana.local/api/health" {
		t.Fatalf("unexpected first link: %#v", links[0])
	}
	if links[1].Label != "Runbook" || links[1].URL != "/pages/on-call/grafana" {
		t.Fatalf("unexpected second link: %#v", links[1])
	}
}

func TestRedactURLError(t *testing.T) {
	inner := errors.New("connection refused")
	err := RedactURLError(&url.Error{
		Op:  "Get",
		URL: "https://user:hunter2@sonarr.local/api/v3/series?apikey=SECRET#frag",
		Err: inner,
	})
	msg := err.Error()
	for _, secret := range []string{"hunter2", "SECRET", "user", "frag"} {
		if strings.Contains(msg, secret) {
			t.Fatalf("expected %q redacted, got %q", secret, msg)
		}
	}
	if !strings.Contains(msg, "sonarr.local/api/v3/series") || !errors.Is(err, inner) {
		t.Fatalf("expected host, path and wrapped error kept, got %q", msg)
	}
	plain := errors.New("plain")
	if !errors.Is(RedactURLError(plain), plain) {
		t.Fatalf("expected non-url errors to pass through")
	}
}

func TestSameOriginRedirect(t *testing.T) {
	var leaked string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("X-Api-Key")
	}))
	defer other.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/same":
			http.Redirect(w, r, "/final", http.StatusFound)
		case "/cross":
			http.Redirect(w, r, other.URL+"/steal", http.StatusFound)
		}
	}))
	defer origin.Close()
	client := &http.Client{CheckRedirect: SameOriginRedirect}

	get := func(path string) error {
		req, _ := http.NewRequest(http.MethodGet, origin.URL+path, nil)
		req.Header.Set("X-Api-Key", "SECRET")
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		return err
	}
	if err := get("/same"); err != nil {
		t.Fatalf("expected same-host redirect to be followed, got %v", err)
	}
	if err := get("/cross"); err == nil {
		t.Fatalf("expected cross-host redirect to be refused")
	}
	if leaked != "" {
		t.Fatalf("custom header leaked to redirect target: %q", leaked)
	}

	secure, _ := url.Parse("https://a.local/x")
	plain, _ := url.Parse("http://a.local/y")
	if err := SameOriginRedirect(
		&http.Request{URL: plain},
		[]*http.Request{{URL: secure}},
	); err == nil {
		t.Fatalf("expected https to http downgrade to be refused")
	}
}
