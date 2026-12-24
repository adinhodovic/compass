package registry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adinhodovic/compass/internal/compass"
	"github.com/adinhodovic/compass/internal/config"
	"github.com/adinhodovic/compass/internal/health"
	"github.com/adinhodovic/compass/internal/source"
)

// healthServer serves body until fail is set, then returns 500.
type healthServer struct {
	body string
	fail atomic.Bool
}

func newHealthProvider(t *testing.T, name string, srv *healthServer) *health.Provider {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if srv.fail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(srv.body))
	}))
	t.Cleanup(ts.Close)
	return health.New(config.MonitoringConfig{
		Type:     config.MonitoringTypeJSON,
		Name:     name,
		Interval: "1h",
		Health: &config.MonitoringHealthConfig{
			Endpoint: ts.URL,
			Service:  "key",
			Up:       "up",
		},
	}, ts.Client())
}

func healthRegistry(t *testing.T, services []compass.Service, opts ...Option) *Registry {
	t.Helper()
	entries := []source.Entry{{Source: quickSource{name: "manual", services: services}}}
	reg := NewFromEntries(entries, nil, nil, append(opts, WithLoadTimeout(time.Second))...)
	if _, err := reg.Load(context.Background()); err != nil {
		t.Fatalf("load: %v", err)
	}
	return reg
}

func healthByName(services []compass.Service) map[string]*compass.Health {
	out := make(map[string]*compass.Health, len(services))
	for _, s := range services {
		out[s.Name] = s.Health
	}
	return out
}

func TestServicesMatchHealthByShape(t *testing.T) {
	services := []compass.Service{
		{Name: "Grafana", URL: "https://grafana.home/dashboards"},
		{Name: "Plex", URL: "https://plex.home"},
		{Name: "Docs", URL: "https://docs.home"},
		{Name: "App A", URL: "http://192.168.1.10:3000"},
		{Name: "App B", URL: "http://192.168.1.10:8080/"},
		{Name: "Wiki", URL: "https://home.lan/wiki"},
		{Name: "Notes", URL: "https://home.lan/notes"},
	}
	tests := []struct {
		name string
		body string
		want map[string]*bool
	}{
		{
			name: "host ignores scheme, path, case, and default ports",
			body: `[{"key":"https://GRAFANA.home","up":true},
				{"key":"plex.home:443","up":false}]`,
			want: map[string]*bool{"Grafana": new(true), "Plex": new(false), "Docs": nil},
		},
		{
			name: "host keeps non-default ports apart",
			body: `[{"key":"192.168.1.10:3000","up":true},
				{"key":"http://192.168.1.10:8080","up":false}]`,
			want: map[string]*bool{"App A": new(true), "App B": new(false), "Grafana": nil},
		},
		{
			name: "a path matches the full URL, keeping same-host services apart",
			body: `[{"key":"https://home.lan/wiki/","up":true},
				{"key":"home.lan/notes","up":false}]`,
			want: map[string]*bool{"Wiki": new(true), "Notes": new(false)},
		},
		{
			name: "a check with a path also covers its host",
			body: `[{"key":"https://grafana.home/api/health","up":false},
				{"key":"https://plex.home/health/","up":true}]`,
			want: map[string]*bool{"Grafana": new(false), "Plex": new(true), "Docs": nil},
		},
		{
			name: "a URL beats the host for the same service",
			body: `[{"key":"home.lan","up":false},{"key":"https://home.lan/wiki","up":true}]`,
			want: map[string]*bool{"Wiki": new(true), "Notes": new(false)},
		},
		{
			name: "a plain word matches the name, ignoring case",
			body: `[{"key":"plex","up":true},{"key":"DOCS","up":false}]`,
			want: map[string]*bool{"Plex": new(true), "Docs": new(false), "Grafana": nil},
		},
		{
			name: "duplicate keys resolve to down",
			body: `[{"key":"grafana.home","up":true},{"key":"https://grafana.home","up":false}]`,
			want: map[string]*bool{"Grafana": new(false), "Plex": nil},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newHealthProvider(t, "mon", &healthServer{body: tt.body})
			got := healthByName(healthRegistry(t, services, WithHealthProviders(p)).Services())
			for name, want := range tt.want {
				st := got[name]
				switch {
				case want == nil && st != nil:
					t.Errorf("%s: expected no health, got %+v", name, st)
				case want != nil && st == nil:
					t.Errorf("%s: expected status up=%v, got none", name, *want)
				case want != nil && (st.Up != *want || st.Provider != "mon" || st.CheckedAt.IsZero()):
					t.Errorf("%s: expected up=%v from mon, got %+v", name, *want, st)
				}
			}
		})
	}
}

func TestFirstMatchingHealthProviderWins(t *testing.T) {
	first := newHealthProvider(t, "first",
		&healthServer{body: `[{"key":"a.home","up":false}]`})
	second := newHealthProvider(t, "second",
		&healthServer{body: `[{"key":"a.home","up":true},{"key":"b.home","up":true}]`})
	reg := healthRegistry(t, []compass.Service{
		{Name: "A", URL: "https://a.home"},
		{Name: "B", URL: "https://b.home"},
	}, WithHealthProviders(first, second))

	got := healthByName(reg.Services())
	if got["A"].Provider != "first" || got["A"].Up {
		t.Fatalf("expected A down from first, got %+v", got["A"])
	}
	if got["B"].Provider != "second" || !got["B"].Up {
		t.Fatalf("expected B up from second, got %+v", got["B"])
	}
}

func TestFailedHealthRefreshKeepsLastSnapshot(t *testing.T) {
	srv := &healthServer{body: `[{"key":"a.home","up":true}]`}
	p := newHealthProvider(t, "mon", srv)
	reg := healthRegistry(t, []compass.Service{{Name: "A", URL: "https://a.home"}},
		WithHealthProviders(p))

	srv.fail.Store(true)
	if err := reg.Refresh(context.Background()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if st := healthByName(reg.Services())["A"]; st == nil || !st.Up {
		t.Fatalf("expected last good health to survive a failed fetch, got %+v", st)
	}
	providers := reg.HealthProviders()
	if len(providers) != 1 || providers[0].Error == "" || providers[0].Matched != 1 ||
		providers[0].Checks != 1 || providers[0].LastChecked.IsZero() {
		t.Fatalf("unexpected provider state: %+v", providers)
	}

	srv.fail.Store(false)
	if err := reg.Refresh(context.Background()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if providers := reg.HealthProviders(); providers[0].Error != "" {
		t.Fatalf("expected error cleared after success, got %+v", providers[0])
	}
}

func TestServicesHealthIsNotShared(t *testing.T) {
	p := newHealthProvider(t, "mon",
		&healthServer{body: `[{"key":"a.home","up":true}]`})
	reg := healthRegistry(t, []compass.Service{{Name: "A", URL: "https://a.home"}},
		WithHealthProviders(p))

	first := reg.Services()
	first[0].Health.Up = false
	if second := reg.Services(); !second[0].Health.Up {
		t.Fatal("mutating a returned Health leaked into the registry")
	}
}

func TestDiscoveryExplanationsDescribeHealthMatch(t *testing.T) {
	p := newHealthProvider(t, "mon",
		&healthServer{body: `[{"key":"a.home:8080","up":false}]`})
	reg := healthRegistry(t, []compass.Service{
		{ID: "a", Name: "A", URL: "http://a.home:8080"},
		{ID: "b", Name: "B", URL: "https://b.home"},
	}, WithHealthProviders(p))

	steps := map[string][]string{}
	for _, explanation := range reg.DiscoveryExplanations() {
		steps[explanation.ID] = explanation.Steps
	}
	want := map[string]string{
		"a": `Health: down, reported by mon (matched host "a.home:8080")`,
		"b": `No health: no check matched host "b.home", name "b"`,
	}
	for id, step := range want {
		got := steps[id]
		if len(got) == 0 || got[len(got)-1] != step {
			t.Errorf("%s: expected last step %q, got %q", id, step, got)
		}
	}
}

func TestRegistryWithoutHealthProviders(t *testing.T) {
	reg := healthRegistry(t, []compass.Service{{ID: "a", Name: "A", URL: "https://a.home"}})
	if st := reg.Services()[0].Health; st != nil {
		t.Fatalf("expected nil health without providers, got %+v", st)
	}
	if providers := reg.HealthProviders(); len(providers) != 0 {
		t.Fatalf("expected no providers, got %+v", providers)
	}
	for _, explanation := range reg.DiscoveryExplanations() {
		for _, step := range explanation.Steps {
			if strings.Contains(step, "tatus") {
				t.Fatalf("unexpected status step without providers: %q", step)
			}
		}
	}
}
