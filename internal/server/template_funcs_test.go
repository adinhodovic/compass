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
	if strings.Contains(bySource.Body.String(), `x-on:click="selectSource(`) {
		t.Error("expected source badges to be hidden when grouped by source")
	}
}
