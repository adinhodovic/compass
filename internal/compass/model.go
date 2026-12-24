package compass

import "time"

const (
	GroupByTags   = "tags"
	GroupBySource = "source"

	SourceTypeAPI        = "api"
	SourceTypeDNSSD      = "dns_sd"
	SourceTypeDocker     = "docker"
	SourceTypeHeadscale  = "headscale"
	SourceTypeKubernetes = "kubernetes"
	SourceTypeNetbird    = "netbird"
	SourceTypeStatic     = "static"
	SourceTypeTailscale  = "tailscale"
)

type MetricValue struct {
	Label string `json:"label" yaml:"label"`
	Value string `json:"value" yaml:"value"`
}

type Service struct {
	ID          string         `json:"id"          yaml:"id"`
	Name        string         `json:"name"        yaml:"name"`
	URL         string         `json:"url"         yaml:"url"`
	Source      string         `json:"source"      yaml:"source"`
	SourceType  string         `json:"source_type" yaml:"source_type"`
	PrimaryTag  string         `json:"primary_tag" yaml:"primary_tag"`
	Tags        []string       `json:"tags"        yaml:"tags"`
	Description string         `json:"description" yaml:"description"`
	Icon        string         `json:"icon"        yaml:"icon"`
	Metadata    map[string]any `json:"metadata"    yaml:"metadata"`
	Links       []Link         `json:"links"       yaml:"links"`
	Panels      []Panel        `json:"panels"      yaml:"panels"`
	// Metrics contains only the values for display on this card.
	Metrics []MetricValue `json:"metrics,omitempty" yaml:"-"`
	// Health is attached by the registry from configured health providers;
	// sources never set it, and static config cannot.
	Health *Health `json:"health,omitempty" yaml:"-"`
}

// Health is a service's up/down state as reported by an external
// monitoring system (Prometheus, Gatus, ...). Nil means no provider
// matched the service.
type Health struct {
	Up        bool      `json:"up"`
	Provider  string    `json:"provider"`
	CheckedAt time.Time `json:"checked_at"`
}

type Link struct {
	Label  string `json:"label"   yaml:"label"`
	URL    string `json:"url"     yaml:"url"`
	Icon   string `json:"icon"    yaml:"icon"`
	NewTab *bool  `json:"new_tab" yaml:"new_tab"`
}

func (l Link) OpensInNewTab() bool {
	if l.NewTab != nil {
		return *l.NewTab
	}
	return true
}

type Panel struct {
	Title string `json:"title" yaml:"title"`
	URL   string `json:"url"   yaml:"url"`
}

// SourceID is the canonical "<type>/<name>" identifier for a service's
// source. The pair is unique even when two sources share a Name (e.g.
// docker `local` and kubernetes `local`); using only Source as a key
// silently buckets them together.
func (s Service) SourceID() string {
	return s.SourceType + "/" + s.Source
}

func CloneService(service Service) Service {
	service.Tags = append([]string(nil), service.Tags...)
	service.Links = append([]Link(nil), service.Links...)
	for i := range service.Links {
		if service.Links[i].NewTab != nil {
			newTab := *service.Links[i].NewTab
			service.Links[i].NewTab = &newTab
		}
	}
	service.Panels = append([]Panel(nil), service.Panels...)
	service.Metrics = append([]MetricValue(nil), service.Metrics...)
	if service.Health != nil {
		health := *service.Health
		service.Health = &health
	}
	if service.Metadata != nil {
		service.Metadata = cloneMetadata(service.Metadata)
	}
	return service
}

func CloneServices(services []Service) []Service {
	if services == nil {
		return nil
	}
	out := make([]Service, len(services))
	for i, service := range services {
		out[i] = CloneService(service)
	}
	return out
}

func cloneMetadata(metadata map[string]any) map[string]any {
	out := make(map[string]any, len(metadata))
	for key, value := range metadata {
		out[key] = cloneMetadataValue(value)
	}
	return out
}

func cloneMetadataValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return cloneMetadata(typed)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = cloneMetadataValue(item)
		}
		return out
	case []string:
		return append([]string(nil), typed...)
	default:
		return value
	}
}
