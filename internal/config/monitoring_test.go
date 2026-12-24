package config

import (
	"reflect"
	"strings"
	"testing"
)

const monitoringTestSources = `
services:
  sources:
    - type: static
      name: manual
      services:
        - name: Grafana
          url: https://grafana.local
`

func TestSetMonitoringDefaultsExpandsPresets(t *testing.T) {
	tests := []struct {
		name string
		in   MonitoringConfig
		want MonitoringConfig
	}{
		{
			name: "prometheus defaults",
			in: MonitoringConfig{
				Type:   "prometheus",
				URL:    "http://prom:9090/",
				Status: &MonitoringStatusConfig{},
			},
			want: MonitoringConfig{
				Type:     MonitoringTypePrometheus,
				Name:     MonitoringTypePrometheus,
				URL:      "http://prom:9090/",
				Interval: "30s",
				Status: &MonitoringStatusConfig{
					Query:    "probe_success",
					Items:    "data.result",
					Service:  "metric.instance",
					Up:       "value.1",
					Endpoint: "http://prom:9090/api/v1/query?query=probe_success",
				},
			},
		},
		{
			name: "prometheus uptime kuma recipe escapes query",
			in: MonitoringConfig{
				Type: "Prometheus",
				Name: "kuma",
				URL:  "http://prom:9090",
				Status: &MonitoringStatusConfig{
					Query:   `monitor_status{job="kuma"}`,
					Service: "metric.monitor_url",
				},
			},
			want: MonitoringConfig{
				Type:     MonitoringTypePrometheus,
				Name:     "kuma",
				URL:      "http://prom:9090",
				Interval: "30s",
				Status: &MonitoringStatusConfig{
					Query:    `monitor_status{job="kuma"}`,
					Items:    "data.result",
					Service:  "metric.monitor_url",
					Up:       "value.1",
					Endpoint: "http://prom:9090/api/v1/query?query=monitor_status%7Bjob%3D%22kuma%22%7D",
				},
			},
		},
		{
			name: "gatus defaults",
			in: MonitoringConfig{
				Type:     "gatus",
				URL:      "http://gatus:8080",
				Interval: "1m",
				Status:   &MonitoringStatusConfig{},
			},
			want: MonitoringConfig{
				Type:     MonitoringTypeGatus,
				Name:     MonitoringTypeGatus,
				URL:      "http://gatus:8080",
				Interval: "1m",
				Status: &MonitoringStatusConfig{
					Service:  "results.@reverse.0.hostname",
					Up:       "results.@reverse.0.success",
					Endpoint: "http://gatus:8080/api/v1/endpoints/statuses",
				},
			},
		},
		{
			name: "json fetches url as-is",
			in: MonitoringConfig{
				URL:    "http://health/checks",
				Status: &MonitoringStatusConfig{Service: "host", Up: "ok"},
			},
			want: MonitoringConfig{
				Type:     MonitoringTypeJSON,
				Name:     MonitoringTypeJSON,
				URL:      "http://health/checks",
				Interval: "30s",
				Status: &MonitoringStatusConfig{
					Service:  "host",
					Up:       "ok",
					Endpoint: "http://health/checks",
				},
			},
		},
		{
			name: "no status block",
			in:   MonitoringConfig{Type: "prometheus", URL: "http://prom:9090"},
			want: MonitoringConfig{
				Type:     MonitoringTypePrometheus,
				Name:     MonitoringTypePrometheus,
				URL:      "http://prom:9090",
				Interval: "30s",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.in
			setMonitoringDefaults(&got)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestLoadValidatesMonitoring(t *testing.T) {
	tests := []struct {
		name    string
		entry   string
		wantErr string
	}{
		{
			name:  "valid prometheus",
			entry: `{type: prometheus, url: "http://prom:9090", status: {}}`,
		},
		{
			name:    "unknown type",
			entry:   `{type: nagios, url: "http://nagios", status: {}}`,
			wantErr: "type must be json, prometheus, or gatus",
		},
		{
			name:    "url required",
			entry:   `{type: gatus, status: {}}`,
			wantErr: "url must be an http(s) URL",
		},
		{
			name:    "url must be http",
			entry:   `{url: "ftp://health", status: {service: host, up: ok}}`,
			wantErr: "url must be an http(s) URL",
		},
		{
			name: "duplicate names",
			entry: `{type: prometheus, url: "http://prom-a:9090", status: {}},
  {type: prometheus, url: "http://prom-b:9090", status: {}}`,
			wantErr: `duplicate monitoring name "prometheus"`,
		},
		{
			name:    "bad interval",
			entry:   `{type: prometheus, url: "http://prom:9090", interval: soon, status: {}}`,
			wantErr: "interval must be a positive duration",
		},
		{
			name:    "zero interval",
			entry:   `{type: prometheus, url: "http://prom:9090", interval: 0s, status: {}}`,
			wantErr: "interval must be a positive duration",
		},
		{
			name:    "json needs service",
			entry:   `{url: "http://health", status: {up: ok}}`,
			wantErr: "status.service is required for type json",
		},
		{
			name:    "json needs up",
			entry:   `{url: "http://health", status: {service: host}}`,
			wantErr: "status.up is required for type json",
		},
		{
			name:    "status block required",
			entry:   `{type: prometheus, url: "http://prom:9090"}`,
			wantErr: "monitoring[0]: status is required",
		},
		{
			name:    "status paths belong in the status block",
			entry:   `{type: prometheus, url: "http://prom:9090", query: up}`,
			wantErr: "field query not found",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeConfig(t, monitoringTestSources+"monitoring: ["+tt.entry+"]\n")
			_, err := Load(path)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tt.wantErr, err)
			}
		})
	}
}
