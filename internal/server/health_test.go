package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/adinhodovic/compass/internal/compass"
	"github.com/adinhodovic/compass/internal/config"
	"github.com/adinhodovic/compass/internal/registry"
)

func renderPath(t *testing.T, handler http.Handler, path string) string {
	t.Helper()
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, path, nil))
	if resp.Code != http.StatusOK {
		t.Fatalf("expected %s to render 200, got %d", path, resp.Code)
	}
	return resp.Body.String()
}

func TestServerRendersServiceHealth(t *testing.T) {
	checked := time.Now().Add(-time.Minute)
	services := []compass.Service{
		{
			ID: "grafana", Name: "Grafana", URL: "https://grafana.home", Source: "manual",
			Health: &compass.Health{Up: true, Provider: "blackbox", CheckedAt: checked},
		},
		{
			ID: "plex", Name: "Plex", URL: "https://plex.home", Source: "manual",
			Health: &compass.Health{Up: false, Provider: "blackbox", CheckedAt: checked},
		},
		{ID: "docs", Name: "Docs", URL: "https://docs.home", Source: "manual"},
	}
	handler := New(config.Config{}, debugProvider{
		services: services,
		providers: []registry.HealthProviderState{
			{Name: "blackbox", Type: "prometheus", LastChecked: checked, Checks: 4, Matched: 2},
			{
				Name:        "gatus",
				Type:        "gatus",
				LastChecked: checked,
				Error:       "health gatus: request: status 502",
			},
		},
	}, discardLogger())

	home := renderPath(t, handler, "/services")
	for _, want := range []string{
		`<span class="status size-2 shrink-0 status-success" role="img" aria-label="Up · blackbox · checked 1m ago"></span>`,
		`<span class="status size-2 shrink-0 status-error ring-4 ring-error/25" role="img" aria-label="Down · blackbox · checked 1m ago"></span>`,
		`aria-hidden="true"></span>1 up</span>`,
		`font-medium text-error"><span class="status size-2 status-error" aria-hidden="true"></span>1 down</span>`,
		`x-on:click="healthFilter = 'down'"`,
		`"health":"up"`,
		`"health":"down"`,
	} {
		if !strings.Contains(home, want) {
			t.Fatalf("expected home to contain %q", want)
		}
	}
	if got := strings.Count(home, `class="status size-2 shrink`); got != 2 {
		t.Fatalf("expected exactly 2 card health dots (Docs has none), got %d", got)
	}

	plex := renderPath(t, handler, "/services/plex")
	if !strings.Contains(
		plex,
		`status-error ring-4 ring-error/25" role="img" aria-label="Down · blackbox · checked 1m ago"`,
	) ||
		!strings.Contains(plex, "font-medium text-error") {
		t.Fatal("expected detail page to show a down dot by the title and a health line")
	}
	if docs := renderPath(t, handler, "/services/docs"); strings.Contains(docs, "· checked") {
		t.Fatal("expected no status badge for a service without status")
	}

	debug := renderPath(t, handler, "/debug")
	for _, want := range []string{
		`>Monitoring</h2>`,
		`4 checks · 2 matched services`,
		`health gatus: request: status 502`,
	} {
		if !strings.Contains(debug, want) {
			t.Fatalf("expected debug page to contain %q", want)
		}
	}
}

func TestServerHidesHealthUIWithoutHealth(t *testing.T) {
	handler := New(config.Config{}, debugProvider{services: []compass.Service{
		{ID: "grafana", Name: "Grafana", URL: "https://grafana.home", Source: "manual"},
	}}, discardLogger())

	home := renderPath(t, handler, "/services")
	if strings.Contains(home, " down</span>") ||
		strings.Contains(home, `x-on:click="healthFilter = 'down'"`) {
		t.Fatal("expected no health summary or filter when no service has health")
	}
	if !strings.Contains(home, "<p>1 service across 1 tag</p>") {
		t.Fatal("expected the plain service count sentence")
	}
	if strings.Contains(renderPath(t, handler, "/debug"), ">Monitoring</h2>") {
		t.Fatal("expected no monitoring section without providers")
	}
}

func TestServiceMetricsCardLimit(t *testing.T) {
	svc := compass.Service{ID: "app", Name: "App", URL: "https://app.home", Source: "manual"}
	for _, title := range []string{"First", "Second", "Third", "FourthMetric", "FifthMetric"} {
		svc.Metrics = append(svc.Metrics, compass.MetricValue{Title: title, Value: "42"})
	}
	handler := New(
		config.Config{},
		debugProvider{services: []compass.Service{svc}},
		discardLogger(),
	)
	home := renderPath(t, handler, "/services")
	detail := renderPath(t, handler, "/services/app")
	if !strings.Contains(home, "FourthMetric") || strings.Contains(home, "FifthMetric") ||
		!strings.Contains(detail, "FifthMetric") {
		t.Fatal("expected four metrics on home and all five on detail")
	}
}

func TestDebugListsMetricErrorsInMonitoringCard(t *testing.T) {
	handler := New(config.Config{}, debugProvider{
		metricErrors: []string{`Metrics prom: "missing" matches no service`},
	}, discardLogger())
	debug := renderPath(t, handler, "/debug")
	monitoring := strings.Index(debug, `>Monitoring</h2>`)
	failure := strings.Index(debug, `matches no service`)
	if monitoring < 0 || failure < monitoring || !strings.Contains(debug, `1 failing`) {
		t.Fatal("expected metric errors inside the Monitoring card")
	}
}
