package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adinhodovic/compass/internal/compass"
	"github.com/adinhodovic/compass/internal/config"
	"github.com/adinhodovic/compass/internal/metrics"
	"github.com/adinhodovic/compass/internal/source/meta"
)

type cardMetrics struct {
	cfg      config.MonitoringConfig
	client   *http.Client
	interval time.Duration
	keys     map[healthKey]string
	snapshot atomic.Pointer[metricSnapshot]
}

type metricSnapshot struct {
	values   map[string][]string
	failures []string
}

func WithPrometheusMetrics(cfg config.MonitoringConfig, client *http.Client) Option {
	return func(r *Registry) {
		interval, _ := time.ParseDuration(cfg.Interval)
		c := &cardMetrics{
			cfg:      cfg,
			client:   client,
			interval: interval,
			keys:     make(map[healthKey]string),
		}
		// Explicit hosts take precedence over host fallbacks from URL keys.
		for _, key := range slices.Sorted(maps.Keys(cfg.Metrics)) {
			for i, k := range checkKeys(key) {
				if i == 0 || c.keys[k] == "" {
					c.keys[k] = key
				}
			}
		}
		r.cards = append(r.cards, c)
	}
}

func (r *Registry) watchCards(ctx context.Context, c *cardMetrics) {
	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()
	for {
		r.refreshCards(ctx, c)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Resolve configured keys against the current discovery snapshot, in the
// same URL, host, name order as health.
func (c *cardMetrics) matches(services []compass.Service) []string {
	matches := make([]string, len(services))
	for i, s := range services {
		for _, k := range serviceKeys(s) {
			if key := c.keys[k]; key != "" {
				matches[i] = key
				break
			}
		}
	}
	return matches
}

func (r *Registry) applyMetrics(services []compass.Service) {
	for _, c := range r.cards {
		snap := c.snapshot.Load()
		if snap == nil {
			continue
		}
		for i, key := range c.matches(services) {
			for j, v := range snap.values[key] {
				if v != "" {
					services[i].Metrics = append(
						services[i].Metrics,
						compass.MetricValue{Title: c.cfg.Metrics[key][j].Title, Value: v},
					)
				}
			}
		}
	}
}

func (r *Registry) MetricErrors() []string {
	var out []string
	for _, c := range r.cards {
		if snap := c.snapshot.Load(); snap != nil {
			out = append(out, snap.failures...)
		}
	}
	return out
}

func (r *Registry) refreshCards(ctx context.Context, c *cardMetrics) {
	services := r.services.Load()
	if services == nil {
		return
	}
	matched := map[string]bool{}
	for _, key := range c.matches(*services) {
		matched[key] = true
	}
	prev := c.snapshot.Load()
	next := &metricSnapshot{values: map[string][]string{}}
	var wg sync.WaitGroup
	limit := make(chan struct{}, 8)
	var mu sync.Mutex
	warn := func(msg string) {
		mu.Lock()
		defer mu.Unlock()
		next.failures = append(next.failures, "Metrics "+c.cfg.Name+": "+msg)
	}
	for key, fields := range c.cfg.Metrics {
		if !matched[key] {
			warn(fmt.Sprintf("%q matches no service", key))
			continue
		}
		values := make([]string, len(fields))
		if prev != nil {
			copy(values, prev.values[key])
		}
		next.values[key] = values
		for i, field := range fields {
			select {
			case limit <- struct{}{}:
			case <-ctx.Done():
				wg.Wait()
				return
			}
			wg.Go(func() {
				defer func() { <-limit }()
				start := time.Now()
				value, err := c.query(ctx, field)
				if ctx.Err() != nil {
					return
				}
				outcome := "success"
				if err != nil {
					outcome = "error"
				}
				metrics.MetricQueryDuration.WithLabelValues(c.cfg.Name, outcome).
					Observe(time.Since(start).Seconds())
				if err != nil {
					warn(fmt.Sprintf("%s / %s: %v", key, field.Title, err))
					return
				}
				values[i] = value
			})
		}
	}
	wg.Wait()
	if ctx.Err() == nil {
		slices.Sort(next.failures)
		r.logNewMetricFailures(ctx, prev, next)
		c.snapshot.Store(next)
	}
}

// logNewMetricFailures warns once when a failure first appears, so an
// unmatched key or a down query doesn't log on every refresh.
func (r *Registry) logNewMetricFailures(ctx context.Context, prev, next *metricSnapshot) {
	if r.logger == nil {
		return
	}
	for _, msg := range next.failures {
		if prev == nil || !slices.Contains(prev.failures, msg) {
			r.logger.WarnContext(ctx, msg)
		}
	}
}

const maxMetricResponseBytes = 1 << 20

func (c *cardMetrics) query(ctx context.Context, field config.MetricField) (string, error) {
	endpoint := strings.TrimRight(
		c.cfg.URL,
		"/",
	) + "/api/v1/query?query=" + url.QueryEscape(
		field.Query,
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", errors.New("invalid monitoring URL")
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range c.cfg.Headers {
		req.Header.Set(k, v)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("request failed: %w", meta.RedactURLError(err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetricResponseBytes+1))
	if err != nil || len(body) > maxMetricResponseBytes {
		return "", errors.New("unreadable or oversized response")
	}
	var response struct {
		Status string `json:"status"`
		Data   struct {
			ResultType string          `json:"resultType"`
			Result     json.RawMessage `json:"result"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &response) != nil || response.Status != "success" {
		return "", errors.New("invalid Prometheus response")
	}
	var number json.RawMessage
	var labels map[string]string
	switch response.Data.ResultType {
	case "scalar":
		var scalar []json.RawMessage
		if json.Unmarshal(response.Data.Result, &scalar) != nil || len(scalar) != 2 {
			return "", errors.New("invalid scalar")
		}
		number = scalar[1]
	case "vector":
		var vector []struct {
			Metric map[string]string `json:"metric"`
			Value  []json.RawMessage `json:"value"`
		}
		if json.Unmarshal(response.Data.Result, &vector) != nil || len(vector) != 1 ||
			len(vector[0].Value) != 2 {
			return "", errors.New("expected one vector sample")
		}
		number, labels = vector[0].Value[1], vector[0].Metric
	default:
		return "", errors.New("unsupported result type")
	}
	var raw string
	if json.Unmarshal(number, &raw) != nil || raw == "" {
		return "", errors.New("invalid sample")
	}
	if field.Label != "" {
		value := labels[field.Label]
		if value == "" {
			return "", errors.New("missing sample label")
		}
		return value, nil
	}
	parsed, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
		return "", errors.New("invalid number")
	}
	value := formatMetricNumber(parsed, field.Format)
	return value, nil
}

func formatMetricNumber(value float64, format string) string {
	switch format {
	case "percent":
		return strconv.FormatFloat(value*100, 'f', 1, 64) + "%"
	case "bytes":
		if value == 0 {
			return "0 B"
		}
		units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
		exponent := int(math.Log(math.Abs(value)) / math.Log(1024))
		if exponent < 0 {
			exponent = 0
		}
		if exponent >= len(units) {
			exponent = len(units) - 1
		}
		return strconv.FormatFloat(
			value/math.Pow(1024, float64(exponent)),
			'f',
			1,
			64,
		) + " " + units[exponent]
	case "duration":
		if math.Abs(value) < 1 {
			return strconv.FormatFloat(value*1000, 'f', 1, 64) + " ms"
		}
		return strconv.FormatFloat(value, 'f', 2, 64) + " s"
	default:
		return strconv.FormatFloat(value, 'f', -1, 64)
	}
}
