package registry

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adinhodovic/compass/internal/compass"
	"github.com/adinhodovic/compass/internal/config"
)

func TestCardOverrides(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
			server.URL,
			time.Second,
			time.Minute,
			2,
			map[string][]config.MetricField{
				"one": {
					{Label: "Count", Query: "zero_query"},
					{Label: "Hidden", Query: "many"},
					{Label: "Failed", Query: "bad"},
					{Label: "Version", Query: "info_query", ValueLabel: "version"},
				},
			},
		),
	)
	r.services.Store(&[]compass.Service{{ID: "one", Name: "App"}, {ID: "two", Name: "App"}})
	r.refreshCards(t.Context())
	services := r.Services()
	want := []compass.MetricValue{{Label: "Count", Value: "0"}, {Label: "Version", Value: "v2"}}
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
