package registry

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adinhodovic/compass/internal/compass"
	"github.com/adinhodovic/compass/internal/config"
)

func TestCardOverrides(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" || r.URL.Path != "/api/v1/query" {
			t.Error("wrong monitoring request")
		}
		switch r.URL.Query().Get("query") {
		case "zero_query":
			_, _ = fmt.Fprint(
				w,
				`{"status":"success","data":{"resultType":"scalar","result":[1,"0"]}}`,
			)
		case "info_query":
			_, _ = fmt.Fprint(
				w,
				`{"status":"success","data":{"resultType":"vector","result":[{"metric":{"version":"v2"},"value":[1,"1"]}]}}`,
			)
		case "many":
			_, _ = fmt.Fprint(
				w,
				`{"status":"success","data":{"resultType":"vector","result":[{"value":[1,"1"]},{"value":[1,"2"]}]}}`,
			)
		default:
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()
	r := NewFromEntries(
		nil,
		nil,
		nil,
		WithPrometheusMetrics(
			config.MonitoringConfig{
				URL:      server.URL,
				Interval: "1m",
				Headers:  map[string]string{"Authorization": "Bearer test"},
				Metrics: map[string][]config.MetricField{
					"app": {
						{Title: "Count", Query: "zero_query"},
						{Title: "Hidden", Query: "many"},
						{Title: "Failed", Query: "bad"},
						{Title: "Version", Query: "info_query", Label: "version"},
					},
				},
			},
			server.Client(),
		),
	)
	r.services.Store(&[]compass.Service{{ID: "one", Name: "App"}, {ID: "two", Name: "Other"}})
	r.refreshCards(t.Context(), r.cards[0])
	if len(r.MetricErrors()) != 2 {
		t.Fatal(r.MetricErrors())
	}
	services := r.Services()
	want := []compass.MetricValue{{Title: "Count", Value: "0"}, {Title: "Version", Value: "v2"}}
	if !slices.Equal(services[0].Metrics, want) || len(services[1].Metrics) != 0 {
		t.Fatalf("unexpected metrics: %+v", services)
	}
	data, err := json.Marshal(services)
	if err != nil || strings.Contains(string(data), "_query") ||
		strings.Contains(string(data), server.URL) {
		t.Fatalf("unexpected response %s: %v", data, err)
	}
	services[0].Metrics[0].Value = "changed"
	if !slices.Equal(r.Services()[0].Metrics, want) {
		t.Fatal("read mutated snapshot")
	}
}

func TestCardFormats(t *testing.T) {
	for _, tc := range []struct {
		value        float64
		format, want string
	}{{1024, "bytes", "1.0 KiB"}, {0.25, "percent", "25.0%"}, {0.002, "duration", "2.0 ms"}} {
		if got := formatMetricNumber(tc.value, tc.format); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.format, got, tc.want)
		}
	}
}

func TestMetricRecovery(t *testing.T) {
	var failed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if failed.Load() && req.URL.Query().Get("query") == "first" {
			w.WriteHeader(503)
			return
		}
		value := "1"
		if failed.Load() {
			value = "2"
		}
		_, _ = fmt.Fprintf(
			w,
			`{"status":"success","data":{"resultType":"scalar","result":[1,"%s"]}}`,
			value,
		)
	}))
	defer server.Close()
	cfg := config.MonitoringConfig{
		Name:     "prom",
		URL:      server.URL,
		Interval: "1m",
		Metrics: map[string][]config.MetricField{
			"zapp.home": {
				{Title: "One", Query: "first"},
				{Title: "Two", Query: "second"},
			},
			"https://zapp.home/sub": {{Title: "Sub", Query: "second"}},
			"missing":               {{Title: "Absent", Query: "first"}},
		},
	}
	r := NewFromEntries(nil, nil, nil, WithPrometheusMetrics(cfg, server.Client()))
	r.services.Store(
		&[]compass.Service{{URL: "https://ZAPP.home:443"}, {URL: "https://zapp.home/sub/"}},
	)
	r.refreshCards(t.Context(), r.cards[0])
	failed.Store(true)
	r.refreshCards(t.Context(), r.cards[0])
	got := r.Services()
	if len(got[0].Metrics) != 2 || got[0].Metrics[0].Value != "1" ||
		got[0].Metrics[1].Value != "2" ||
		got[1].Metrics[0].Title != "Sub" {
		t.Fatalf("unexpected values: %+v", got)
	}
	errs := strings.Join(r.MetricErrors(), " ")
	if !strings.Contains(errs, "503") || !strings.Contains(errs, "matches no service") {
		t.Fatal(errs)
	}
	failed.Store(false)
	r.refreshCards(t.Context(), r.cards[0])
	if len(r.MetricErrors()) != 1 {
		t.Fatal(r.MetricErrors())
	}
}

func TestMetricStartup(t *testing.T) {
	requested := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requested <- struct{}{}
		w.WriteHeader(503)
	}))
	defer server.Close()
	cfg := config.MonitoringConfig{
		URL:      server.URL,
		Interval: "1h",
		Metrics:  map[string][]config.MetricField{"app": {{Title: "Count", Query: "up"}}},
	}
	r := NewFromEntries(nil, nil, nil, WithPrometheusMetrics(cfg, server.Client()))
	r.services.Store(&[]compass.Service{{Name: "app"}})
	if _, err := r.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-requested:
		t.Fatal("Load ran metric queries")
	default:
	}
	r.Watch(t.Context())
	select {
	case <-requested:
	case <-time.After(3 * time.Second):
		t.Fatal("Watch did not start initial refresh")
	}
}

func TestMetricFailuresLogOnce(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	var logs bytes.Buffer
	cfg := config.MonitoringConfig{
		Name:     "prom",
		URL:      server.URL,
		Interval: "1m",
		Metrics: map[string][]config.MetricField{
			"app":     {{Title: "Count", Query: "up"}},
			"missing": {{Title: "Count", Query: "up"}},
		},
	}
	r := NewFromEntries(nil, slog.New(slog.NewTextHandler(&logs, nil)), nil,
		WithPrometheusMetrics(cfg, server.Client()))
	r.services.Store(&[]compass.Service{{Name: "app"}})
	r.refreshCards(t.Context(), r.cards[0])
	r.refreshCards(t.Context(), r.cards[0])
	if got := strings.Count(logs.String(), "level=WARN"); got != 2 {
		t.Fatalf(
			"expected one warning per failure across refreshes, got %d:\n%s",
			got,
			logs.String(),
		)
	}
	if len(r.MetricErrors()) != 2 {
		t.Fatalf("expected both failures on /debug, got %v", r.MetricErrors())
	}
}
