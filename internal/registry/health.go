package registry

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/adinhodovic/compass/internal/compass"
	"github.com/adinhodovic/compass/internal/health"
	"github.com/adinhodovic/compass/internal/metrics"
)

// WithHealthProviders attaches health providers. Their checks are matched
// to services on every Services() read, in provider order; the first
// provider with a match wins.
func WithHealthProviders(providers ...*health.Provider) Option {
	return func(r *Registry) {
		for _, p := range providers {
			r.healthProviders = append(r.healthProviders, &healthState{provider: p})
		}
	}
}

type healthState struct {
	provider *health.Provider
	// snapshot is nil until the first successful fetch. A failed fetch
	// keeps the previous snapshot so a flaky provider doesn't blank every
	// health dot.
	snapshot        atomic.Pointer[healthSnapshot]
	lastErr         atomic.Pointer[string]
	lastAttemptUnix atomic.Int64
}

type healthSnapshot struct {
	// up is keyed by healthKey of each check's service value. Duplicate
	// keys resolve to down if any is down.
	up        map[healthKey]bool
	checks    int
	checkedAt time.Time
}

// healthKey is a normalized service identifier. A check's service value
// is stored under its keys (see checkKeys); a compass service is looked up
// under its keys, most specific first (see serviceKeys).
type healthKey struct {
	kind  string // "url", "host", or "name"
	value string
}

func (k healthKey) String() string { return fmt.Sprintf("%s %q", k.kind, k.value) }

// HealthProviderState is a snapshot of one health provider for /debug.
type HealthProviderState struct {
	Name string
	Type string
	// LastChecked is the most recent fetch attempt, successful or not;
	// pair with Error like SourceStatus.LastLoaded.
	LastChecked time.Time
	Checks      int
	Matched     int
	Error       string
}

// HealthProviders returns the state of every health provider, including how
// many currently published services each one matched.
func (r *Registry) HealthProviders() []HealthProviderState {
	services := r.Services()
	out := make([]HealthProviderState, 0, len(r.healthProviders))
	for _, st := range r.healthProviders {
		ps := HealthProviderState{Name: st.provider.Name(), Type: st.provider.Type()}
		if p := st.lastErr.Load(); p != nil {
			ps.Error = *p
		}
		if u := st.lastAttemptUnix.Load(); u > 0 {
			ps.LastChecked = time.Unix(u, 0)
		}
		if snap := st.snapshot.Load(); snap != nil {
			ps.Checks = snap.checks
		}
		for _, service := range services {
			if service.Health != nil && service.Health.Provider == ps.Name {
				ps.Matched++
			}
		}
		out = append(out, ps)
	}
	return out
}

func (r *Registry) refreshHealth(ctx context.Context) {
	for _, st := range r.healthProviders {
		r.refreshHealthProvider(ctx, st)
	}
}

func (r *Registry) refreshHealthProvider(ctx context.Context, st *healthState) {
	if r.loadTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.loadTimeout)
		defer cancel()
	}
	name := st.provider.Name()
	start := time.Now()
	checks, err := st.provider.Fetch(ctx)
	st.lastAttemptUnix.Store(time.Now().Unix())
	metrics.ObserveHealthRefresh(name, len(checks), time.Since(start), err)
	if err != nil {
		msg := err.Error()
		st.lastErr.Store(&msg)
		if r.logger != nil {
			r.logger.WarnContext(ctx, "Health refresh failed",
				slog.String("provider", name), slog.String("err", msg))
		}
		return
	}
	up := make(map[healthKey]bool, len(checks))
	for _, check := range checks {
		for _, key := range checkKeys(check.Service) {
			if prev, seen := up[key]; seen {
				up[key] = prev && check.Up
				continue
			}
			up[key] = check.Up
		}
	}
	st.snapshot.Store(&healthSnapshot{up: up, checks: len(checks), checkedAt: time.Now()})
	st.lastErr.Store(nil)
	if r.logger != nil {
		r.logger.DebugContext(ctx, "Health refresh complete",
			slog.String("provider", name), slog.Int("checks", len(checks)))
	}
}

func (r *Registry) healthWatchLoop(ctx context.Context, st *healthState) {
	ticker := time.NewTicker(st.provider.Interval())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.refreshHealthProvider(ctx, st)
		}
	}
}

// applyHealth sets Health on each service from the first provider whose
// snapshot has a matching key. services must already be clones.
func (r *Registry) applyHealth(services []compass.Service) {
	if len(r.healthProviders) == 0 {
		return
	}
	for i := range services {
		for _, st := range r.healthProviders {
			snap := st.snapshot.Load()
			if snap == nil {
				continue
			}
			if up, _, ok := snap.lookup(services[i]); ok {
				services[i].Health = &compass.Health{
					Up:        up,
					Provider:  st.provider.Name(),
					CheckedAt: snap.checkedAt,
				}
				break
			}
		}
	}
}

// lookup finds a check for service, trying its keys from most to least
// specific: URL with path, then host, then name.
func (snap *healthSnapshot) lookup(service compass.Service) (up bool, key healthKey, ok bool) {
	for _, key := range serviceKeys(service) {
		if up, ok := snap.up[key]; ok {
			return up, key, true
		}
	}
	return false, healthKey{}, false
}

// explainHealth appends a health step to each explanation so /debug says
// which provider set a service's dot, or which keys were tried when none
// matched. Providers that have not fetched successfully yet are skipped.
func (r *Registry) explainHealth(explanations []ServiceExplanation) {
	if len(r.healthProviders) == 0 {
		return
	}
	services := make(map[string]compass.Service)
	for _, service := range r.Services() {
		services[service.ID] = service
	}
	for i := range explanations {
		service, ok := services[explanations[i].ID]
		if !ok {
			continue
		}
		if step := r.healthStep(service); step != "" {
			explanations[i].Steps = append(explanations[i].Steps, step)
		}
	}
}

func (r *Registry) healthStep(service compass.Service) string {
	checked := false
	for _, st := range r.healthProviders {
		snap := st.snapshot.Load()
		if snap == nil {
			continue
		}
		checked = true
		if up, key, ok := snap.lookup(service); ok {
			state := "down"
			if up {
				state = "up"
			}
			return fmt.Sprintf(
				"Health: %s, reported by %s (matched %s)",
				state,
				st.provider.Name(),
				key,
			)
		}
	}
	if !checked {
		return ""
	}
	keys := serviceKeys(service)
	tried := make([]string, len(keys))
	for i, key := range keys {
		tried[i] = key.String()
	}
	return "No health: no check matched " + strings.Join(tried, ", ")
}

// checkKeys classifies a check's service value by its shape: a plain word
// is a service name, and a URL or host[:port] is a host. A value with a
// path is also a URL key, so it matches a service at that exact URL first
// and otherwise its host, as for a blackbox probe of https://app/health.
func checkKeys(value string) []healthKey {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	if !strings.Contains(value, "://") && !strings.ContainsAny(value, ".:/") {
		return []healthKey{{kind: "name", value: strings.ToLower(value)}}
	}
	host, path := hostPath(value)
	switch {
	case host == "":
		return nil
	case path != "":
		return []healthKey{{kind: "url", value: host + path}, {kind: "host", value: host}}
	default:
		return []healthKey{{kind: "host", value: host}}
	}
}

// serviceKeys lists the keys a compass service can be matched under, most
// specific first.
func serviceKeys(service compass.Service) []healthKey {
	var keys []healthKey
	host, path := hostPath(service.URL)
	if host != "" && path != "" {
		keys = append(keys, healthKey{kind: "url", value: host + path})
	}
	if host != "" {
		keys = append(keys, healthKey{kind: "host", value: host})
	}
	if name := strings.ToLower(strings.TrimSpace(service.Name)); name != "" {
		keys = append(keys, healthKey{kind: "name", value: name})
	}
	return keys
}

// hostPath reduces a URL or bare host[:port][/path] to a lowercase host and
// a path without trailing slash. The port is kept unless it is 80 or 443, so
// services told apart only by port (http://192.168.1.10:3000 vs :8080) stay
// apart, while https://grafana.home and grafana.home:443 still match.
func hostPath(value string) (host, path string) {
	u, err := url.Parse(value)
	if err != nil || u.Host == "" {
		u, err = url.Parse("//" + value)
		if err != nil {
			return "", ""
		}
	}
	host = strings.ToLower(u.Hostname())
	if host == "" {
		return "", ""
	}
	switch port := u.Port(); port {
	case "", "80", "443":
	default:
		host = net.JoinHostPort(host, port)
	}
	return host, strings.TrimRight(u.Path, "/")
}
