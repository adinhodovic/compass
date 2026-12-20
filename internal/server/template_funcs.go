package server

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"html/template"
	"slices"
	"strings"
	"time"

	"github.com/adinhodovic/compass/internal/compass"
	"github.com/adinhodovic/compass/internal/logo"
	"github.com/adinhodovic/compass/internal/registry"
	"github.com/samber/lo"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// marshalJS encodes value as JSON for direct embedding in a <script> tag.
// Falls back to "[]" on error so the template never breaks. Used by
// commandIndex / serviceIDs / servicesJSON.
//
// Go's json.Marshal escapes <, >, & for HTML safety but leaves the JS
// line terminators U+2028/U+2029 raw — those break out of string literals
// in pre-ES2019 engines (and some embedded webviews still pin to older
// targets). Replace them with their \u escapes so a service name carrying
// U+2028 can't terminate the inline <script>.
func marshalJS(value any) template.JS {
	data, err := json.Marshal(value)
	if err != nil {
		return template.JS("[]")
	}
	data = bytes.ReplaceAll(data, []byte{0xe2, 0x80, 0xa8}, []byte(`\u2028`))
	data = bytes.ReplaceAll(data, []byte{0xe2, 0x80, 0xa9}, []byte(`\u2029`))
	return template.JS(data)
}

type metadataItem struct {
	Key   string
	Value string
	URL   bool
}

type serviceJSON struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	URL         string `json:"url"`
	Source      string `json:"source"`
	SourceType  string `json:"sourceType"`
	SourceID    string `json:"sourceID"`
	SourceLabel string `json:"sourceLabel"`
	// SourceName and SourceIcon drive the source filter picker. SourceIcon
	// is server-built markup from a fixed set, rendered with x-html.
	SourceName  string        `json:"sourceName"`
	SourceIcon  template.HTML `json:"sourceIcon"`
	PrimaryTag  string        `json:"primaryTag"`
	Tags        []string      `json:"tags"`
	Description string        `json:"description"`
	IconURL     string        `json:"iconURL,omitempty"`
	IconText    string        `json:"iconText,omitempty"`
	// Status is "up", "down", or empty when no status provider matched.
	Status string `json:"status,omitempty"`
}

// commandIndex builds the JSON payload that powers the global command palette.
// It's the union of services + pages with a `type` discriminator so the
// client-side code can group results.
func commandIndex(b Base) template.JS {
	type item struct {
		Type     string `json:"type"`
		Value    string `json:"value"`
		Label    string `json:"label"`
		Section  string `json:"section,omitempty"`
		Keywords string `json:"keywords,omitempty"`
		// URL is the service itself; Value stays the detail page.
		URL      string `json:"url,omitempty"`
		IconURL  string `json:"iconURL,omitempty"`
		IconText string `json:"iconText,omitempty"`
		Status   string `json:"status,omitempty"`
	}
	out := make([]item, 0, len(b.Services))
	for _, s := range b.Services {
		entry := item{
			Type:     "service",
			Value:    "/services/" + s.ID,
			Label:    s.Name,
			Section:  sourceLabel(s.SourceType, s.Source),
			Keywords: strings.Join(append([]string{s.Source, s.SourceType}, s.Tags...), " "),
			URL:      s.URL,
		}
		if s.Status != nil {
			entry.Status = "down"
			if s.Status.Up {
				entry.Status = "up"
			}
		}
		resolved := logo.Resolve(s.Icon, s.Name, s.SourceType)
		if resolved.Kind == "image" {
			entry.IconURL = resolved.URL
		} else {
			entry.IconText = resolved.Text
		}
		out = append(out, entry)
	}
	for _, section := range b.Pages {
		for _, p := range section.Pages {
			out = append(out, item{
				Type:    "page",
				Value:   p.URL(),
				Label:   p.Title,
				Section: section.Title,
			})
		}
	}
	return marshalJS(out)
}

// timeAgo renders a duration since t in a compact human form. Empty when t is
// the zero value.
func timeAgo(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours())/24)
	}
}

// sourceTypeLabel renders the human-readable label for a source's type.
func sourceTypeLabel(sourceType string) string {
	switch strings.ToLower(strings.TrimSpace(sourceType)) {
	case compass.SourceTypeKubernetes:
		return "Kubernetes"
	case compass.SourceTypeTailscale:
		return "Tailscale"
	case compass.SourceTypeNetbird:
		return "NetBird"
	case compass.SourceTypeStatic:
		return "Static"
	case compass.SourceTypeAPI:
		return "API"
	case compass.SourceTypeDNSSD:
		return "DNS SD"
	case "":
		return "Unknown Source"
	default:
		return titleWords(sourceType)
	}
}

// sourceLabel renders the type label for a source. If sourceName differs from
// the type, the name is appended; otherwise it's hidden as redundant.
func sourceLabel(sourceType, sourceName string) string {
	typeLabel := sourceTypeLabel(sourceType)
	name := strings.TrimSpace(sourceName)
	if name == "" || strings.EqualFold(name, sourceType) {
		return typeLabel
	}
	return typeLabel + " · " + titleWords(name)
}

// sourceTypeIcon renders a text-sized (1em) icon for a source type: the
// vendor logo for platform sources, a monochrome glyph that follows the
// text color for the rest. Sized inline because Tailwind does not scan Go
// files for classes.
func sourceTypeIcon(sourceType string) template.HTML {
	brand := map[string]string{
		compass.SourceTypeDocker:     "docker",
		compass.SourceTypeKubernetes: "kubernetes",
		compass.SourceTypeTailscale:  "tailscale",
		compass.SourceTypeHeadscale:  "headscale",
		compass.SourceTypeNetbird:    "netbird",
	}
	sourceType = strings.ToLower(strings.TrimSpace(sourceType))
	if slug, ok := brand[sourceType]; ok {
		return template.HTML(fmt.Sprintf(
			`<img src="%s" alt="" class="shrink-0 object-contain" style="width:1em;height:1em">`,
			template.HTMLEscapeString(logo.Resolve("dashboardicons:"+slug, "", "").URL),
		))
	}
	glyph := "lucide:server"
	switch sourceType {
	case compass.SourceTypeStatic:
		glyph = "lucide:file-text"
	case compass.SourceTypeAPI:
		glyph = "lucide:plug"
	case compass.SourceTypeDNSSD:
		glyph = "lucide:radar"
	}
	return template.HTML(fmt.Sprintf(
		`<iconify-icon class="shrink-0" icon="%s" width="1em" height="1em" aria-hidden="true"></iconify-icon>`,
		glyph,
	))
}

// sourceName is the short label for a source: its configured name, or the
// type label when the name is empty or just repeats the type.
func sourceName(sourceType, name string) string {
	name = strings.TrimSpace(name)
	if name == "" || strings.EqualFold(name, sourceType) {
		return sourceTypeLabel(sourceType)
	}
	return titleWords(name)
}

func groupLabel(group string, mode string, services []compass.Service) string {
	if group == "untagged" {
		return "Untagged Services"
	}
	if mode == compass.GroupByTags {
		return titleWords(group)
	}
	if len(services) > 0 {
		return sourceName(services[0].SourceType, services[0].Source)
	}
	return titleWords(group)
}

func serviceIDs(services []compass.Service) template.JS {
	return marshalJS(lo.Map(services, func(service compass.Service, _ int) string {
		return service.ID
	}))
}

// sourceNames emits the per-source picker options as a JSON array of
// {value, label} pairs. Value is the canonical "<type>/<name>" so two
// sources sharing a Name don't collide in the filter; label uses the
// human "<Type> · <Name>" form for display.
func sourceNames(statuses []registry.SourceStatus) template.JS {
	type option struct {
		Value string `json:"value"`
		Label string `json:"label"`
	}
	return marshalJS(lo.Map(statuses, func(s registry.SourceStatus, _ int) option {
		return option{
			Value: s.ID(),
			Label: sourceLabel(s.Type, s.Name),
		}
	}))
}

func titleWords(value string) string {
	parts := strings.FieldsFunc(value, func(r rune) bool {
		return r == '-' || r == '_' || r == ' '
	})
	title := cases.Title(language.Und)
	for i, part := range parts {
		if part == "" {
			continue
		}
		parts[i] = title.String(strings.ToLower(part))
	}

	return strings.Join(parts, " ")
}

func metadataItems(metadata map[string]any) []metadataItem {
	items := lo.MapToSlice(metadata, func(key string, value any) metadataItem {
		formatted := metadataValue(value)
		return metadataItem{
			Key:   titleWords(key),
			Value: formatted,
			URL: strings.HasPrefix(formatted, "http://") ||
				strings.HasPrefix(formatted, "https://"),
		}
	})
	slices.SortFunc(items, func(a, b metadataItem) int {
		return cmp.Compare(a.Key, b.Key)
	})

	return items
}

func metadataValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case []string:
		return strings.Join(typed, ", ")
	case []any, map[string]any, map[string]string:
		data, err := json.MarshalIndent(typed, "", "  ")
		if err == nil {
			return string(data)
		}
	}

	return fmt.Sprint(value)
}

func sub(a, b int) int {
	return max(a-b, 0)
}

func servicesJSON(services []compass.Service) template.JS {
	return marshalJS(lo.Map(services, func(service compass.Service, _ int) serviceJSON {
		// Pre-resolve the icon so client-side chips (Pinned, Recent,
		// command palette) can render an avatar without duplicating the
		// resolution logic in JS.
		resolved := logo.Resolve(service.Icon, service.Name, service.SourceType)
		entry := serviceJSON{
			ID:          service.ID,
			Name:        service.Name,
			URL:         service.URL,
			Source:      service.Source,
			SourceType:  service.SourceType,
			SourceID:    service.SourceID(),
			SourceLabel: sourceLabel(service.SourceType, service.Source),
			SourceName:  sourceName(service.SourceType, service.Source),
			SourceIcon:  sourceTypeIcon(service.SourceType),
			PrimaryTag:  service.PrimaryTag,
			Tags:        service.Tags,
			Description: service.Description,
		}
		if service.Status != nil {
			entry.Status = "down"
			if service.Status.Up {
				entry.Status = "up"
			}
		}
		if resolved.Kind == "image" {
			entry.IconURL = resolved.URL
		} else {
			entry.IconText = resolved.Text
		}
		return entry
	}))
}
