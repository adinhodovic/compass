package registry

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adinhodovic/compass/internal/compass"
	"github.com/adinhodovic/compass/internal/config"
)

type cardMetrics struct {
	endpoint string
	client   *http.Client
	interval time.Duration
	fields   map[string][]config.MetricField
	limit    chan struct{}
	values   atomic.Pointer[map[string][]compass.MetricValue]
}

// WithPrometheusMetrics attaches operator-defined queries by exact service ID.
func WithPrometheusMetrics(
	endpoint string,
	timeout, refresh time.Duration,
	concurrency int,
	fields map[string][]config.MetricField,
) Option {
	return func(r *Registry) {
		if len(fields) == 0 || concurrency < 1 || refresh <= 0 || timeout <= 0 {
			return
		}
		r.cards = &cardMetrics{
			endpoint: endpoint,
			interval: refresh,
			fields:   fields,
			limit:    make(chan struct{}, concurrency),
			client: &http.Client{
				Timeout:       timeout,
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			},
		}
	}
}

func (r *Registry) watchCards(ctx context.Context) {
	ticker := time.NewTicker(r.cards.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.refreshCards(ctx)
		}
	}
}

// Refresh independently of discovery so static services also get fresh values.
func (r *Registry) refreshCards(ctx context.Context) {
	c := r.cards
	if c == nil {
		return
	}
	services := r.services.Load()
	if services == nil {
		return
	}
	values := make(map[string][]compass.MetricValue)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, service := range *services {
		id := service.ID
		fields := c.fields[id]
		if len(fields) == 0 {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			var stats []compass.MetricValue
			for _, field := range fields {
				select {
				case c.limit <- struct{}{}:
				case <-ctx.Done():
					return
				}
				value, ok := c.query(ctx, field)
				<-c.limit
				if ok {
					stats = append(stats, compass.MetricValue{Label: field.Label, Value: value})
				}
			}
			mu.Lock()
			values[id] = stats
			mu.Unlock()
		}()
	}
	wg.Wait()
	if ctx.Err() == nil {
		c.values.Store(&values)
	}
}

const maxMetricResponseBytes = 1 << 20

func (c *cardMetrics) query(ctx context.Context, field config.MetricField) (string, bool) {
	u, err := url.Parse(c.endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", false
	}
	q := u.Query()
	q.Set("query", field.Query)
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", false
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return "", false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetricResponseBytes+1))
	if err != nil || len(body) > maxMetricResponseBytes {
		return "", false
	}
	var response struct {
		Status string `json:"status"`
		Data   struct {
			ResultType string          `json:"resultType"`
			Result     json.RawMessage `json:"result"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &response) != nil || response.Status != "success" {
		return "", false
	}
	var number json.RawMessage
	var labels map[string]string
	switch response.Data.ResultType {
	case "scalar":
		var scalar []json.RawMessage
		if json.Unmarshal(response.Data.Result, &scalar) != nil || len(scalar) != 2 {
			return "", false
		}
		number = scalar[1]
	case "vector":
		var vector []struct {
			Metric map[string]string `json:"metric"`
			Value  []json.RawMessage `json:"value"`
		}
		if json.Unmarshal(response.Data.Result, &vector) != nil || len(vector) != 1 ||
			len(vector[0].Value) != 2 {
			return "", false
		}
		number, labels = vector[0].Value[1], vector[0].Metric
	default:
		return "", false
	}
	var raw string
	if json.Unmarshal(number, &raw) != nil || raw == "" {
		return "", false
	}
	if field.ValueLabel != "" {
		value := labels[field.ValueLabel]
		if value == "" {
			return "", false
		}
		return value, true
	}
	parsed, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
		return "", false
	}
	value := formatMetricNumber(parsed, field.Format)
	return value, true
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
	case "number", "":
		return strconv.FormatFloat(value, 'f', -1, 64)
	default:
		return strconv.FormatFloat(value, 'f', -1, 64)
	}
}
