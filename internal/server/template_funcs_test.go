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

func TestSourceName(t *testing.T) {
	tests := []struct {
		sourceType, name, want string
	}{
		{sourceType: "static", name: "kubernetes-prod", want: "Kubernetes Prod"},
		{sourceType: "kubernetes", name: "kubernetes", want: "Kubernetes"},
		{sourceType: "docker", name: "  ", want: "Docker"},
		{sourceType: "api", name: "inventory", want: "Inventory"},
	}
	for _, tt := range tests {
		if got := sourceName(tt.sourceType, tt.name); got != tt.want {
			t.Errorf("sourceName(%q, %q) = %q, want %q", tt.sourceType, tt.name, got, tt.want)
		}
	}
}

func TestSourceTypeIcon(t *testing.T) {
	tests := []struct {
		sourceType string
		want       string
	}{
		{sourceType: "kubernetes", want: `kubernetes.svg`},
		{sourceType: "docker", want: `docker.svg`},
		{sourceType: "static", want: `icon="lucide:file-text"`},
		{sourceType: "api", want: `icon="lucide:plug"`},
		{sourceType: "something-new", want: `icon="lucide:server"`},
	}
	for _, tt := range tests {
		if got := string(sourceTypeIcon(tt.sourceType)); !strings.Contains(got, tt.want) {
			t.Errorf("sourceTypeIcon(%q) = %q, want it to contain %q", tt.sourceType, got, tt.want)
		}
	}
}

func TestHomeSourceBadge(t *testing.T) {
	provider := debugProvider{
		services: []compass.Service{
			{
				ID:         "inv-kuma",
				Name:       "Uptime Kuma",
				URL:        "https://kuma.local",
				Source:     "inventory",
				SourceType: "api",
				Tags:       []string{"monitoring"},
			},
			{
				ID:         "manual-grafana",
				Name:       "Grafana",
				URL:        "https://grafana.local",
				Source:     "manual",
				SourceType: "static",
				Tags:       []string{"monitoring"},
			},
		},
		statuses: []registry.SourceStatus{
			{
				Name:       "inventory",
				Type:       "api",
				LastLoaded: time.Now(),
				Error:      "request: secret-host.internal refused",
			},
			{Name: "manual", Type: "static", LastLoaded: time.Now()},
		},
	}
	handler := New(config.Config{}, provider, discardLogger())

	byTag := httptest.NewRecorder()
	handler.ServeHTTP(byTag, httptest.NewRequest(http.MethodGet, "/?group=tags", nil))
	body := byTag.Body.String()
	for _, want := range []string{
		`data-tip="API source · inventory · last refresh failed`,
		`data-tip="Static source · manual · synced`,
		`aria-label="Last refresh failed"`,
		`>Inventory</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected tag-grouped home to contain %q", want)
		}
	}
	if strings.Contains(body, "secret-host.internal") {
		t.Error("source error text must not be rendered on the home page")
	}

	bySource := httptest.NewRecorder()
	handler.ServeHTTP(bySource, httptest.NewRequest(http.MethodGet, "/?group=source", nil))
	if !strings.Contains(bySource.Body.String(), `x-on:click="selectSource(`) {
		t.Error("expected source badges on cards when grouped by source too")
	}
}

func TestSourceTypeIconSizedWithoutTailwind(t *testing.T) {
	for _, sourceType := range []string{"kubernetes", "static"} {
		got := string(sourceTypeIcon(sourceType))
		if !strings.Contains(got, "1em") {
			t.Errorf("sourceTypeIcon(%q) = %q, want an inline 1em size", sourceType, got)
		}
	}
}

func TestHomeSourceGroupHeaderUsesIconAndName(t *testing.T) {
	provider := staticProvider{{
		ID:         "cluster-grafana",
		Name:       "Grafana",
		URL:        "https://grafana.local",
		Source:     "cluster",
		SourceType: "kubernetes",
	}}
	handler := New(config.Config{}, provider, discardLogger())
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/?group=source", nil))
	body := resp.Body.String()
	if !strings.Contains(body, `<p class="text-base font-semibold truncate">Cluster</p>`) {
		t.Error("expected the source group header to show the short source name")
	}
	if strings.Contains(body, "Kubernetes · Cluster</p>") {
		t.Error("expected the source group header to drop the type prefix")
	}
	if !strings.Contains(body, "kubernetes.svg") {
		t.Error("expected the source group header to show the type icon")
	}
}

func TestManifestLinkSendsCredentials(t *testing.T) {
	handler := New(config.Config{}, staticProvider{}, discardLogger())
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/", nil))
	want := `<link rel="manifest" href="/manifest.webmanifest" crossorigin="use-credentials">`
	if !strings.Contains(resp.Body.String(), want) {
		t.Fatalf("expected layout to contain %q", want)
	}
}

func TestDetailSourceBadge(t *testing.T) {
	provider := debugProvider{
		services: []compass.Service{{
			ID:         "cluster-grafana",
			Name:       "Grafana",
			URL:        "https://grafana.local",
			Source:     "cluster",
			SourceType: "kubernetes",
		}},
		statuses: []registry.SourceStatus{{
			Name:       "cluster",
			Type:       "kubernetes",
			LastLoaded: time.Now(),
			Error:      "dial tcp secret-host.internal: refused",
		}},
	}
	handler := New(config.Config{}, provider, discardLogger())
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/services/cluster-grafana", nil))
	body := resp.Body.String()
	for _, want := range []string{
		`data-tip="Kubernetes source · cluster · last refresh failed`,
		`<span class="truncate">Cluster</span>`,
		"kubernetes.svg",
		`aria-label="Last refresh failed"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected detail page to contain %q", want)
		}
	}
	if strings.Contains(body, "secret-host.internal") {
		t.Error("source error text must not be rendered on the detail page")
	}
}
