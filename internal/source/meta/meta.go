package meta

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/adinhodovic/compass/internal/compass"
	"github.com/samber/lo"
)

const (
	AnnotationPrefix        = "compass.adinhodovic.com/"
	AnnotationTags          = AnnotationPrefix + "tags"
	AnnotationDescription   = AnnotationPrefix + "description"
	AnnotationIcon          = AnnotationPrefix + "icon"
	AnnotationName          = AnnotationPrefix + "name"
	AnnotationPrimaryTag    = AnnotationPrefix + "primary-tag"
	AnnotationURLs          = AnnotationPrefix + "urls"
	AnnotationLinks         = AnnotationPrefix + "links"
	AnnotationGrafanaPanels = AnnotationPrefix + "grafana-panels"
	LabelEnabled            = AnnotationPrefix + "enabled"
)

// StringFromPath returns the scalar string value at path. Composite values
// (maps, slices) deliberately return "" so that a misconfigured mapping path
// can't dump the entire item into a service field.
func StringFromPath(item any, path string) string {
	value := LookupPath(item, path)
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool, int, int64, float64:
		return fmt.Sprint(typed)
	default:
		return ""
	}
}

// StringSliceFromPath returns a string list at path. Strings are split as a
// comma-separated list; scalar values are ignored so misconfigured paths do not
// accidentally leak object dumps into service tags.
func StringSliceFromPath(item any, path string) []string {
	value := LookupPath(item, path)
	return StringSlice(value)
}

func StringSlice(value any) []string {
	var raw []string
	switch typed := value.(type) {
	case []any:
		raw = lo.Map(typed, func(item any, _ int) string { return fmt.Sprint(item) })
	case []string:
		raw = typed
	case string:
		return CommaList(typed)
	default:
		return nil
	}
	return trimNonEmpty(raw)
}

// DefaultBool returns fallback when value is nil.
func DefaultBool(value *bool, fallback bool) bool {
	if value == nil {
		return fallback
	}
	return *value
}

// EnabledByLabel applies the compass.adinhodovic.com/enabled gate shared by source
// implementations. Empty labels follow the source's auto-discovery default.
func EnabledByLabel(labels map[string]string, autoDiscoverAll bool) bool {
	value := strings.TrimSpace(labels[LabelEnabled])
	if value == "" {
		return autoDiscoverAll
	}
	enabled, err := strconv.ParseBool(value)
	return err == nil && enabled
}

// WithScheme prepends scheme:// when value has no URL scheme.
func WithScheme(value, scheme string) string {
	value = strings.TrimSpace(value)
	scheme = strings.TrimSpace(scheme)
	if value == "" || strings.Contains(value, "://") || scheme == "" {
		return value
	}
	return scheme + "://" + value
}

// ValidHTTPURL returns a normalized HTTP(S) URL and whether it is safe to use
// as a service link or iframe source.
func ValidHTTPURL(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", false
	}
	return u.String(), true
}

func ValidLinkURL(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "//") {
		return "", false
	}
	if strings.HasPrefix(raw, "/") {
		return raw, true
	}
	return ValidHTTPURL(raw)
}

// MergeTags returns base ++ extra with whitespace trimmed, blanks dropped,
// and duplicates removed. Order is preserved (base first, then extra).
// Returns nil when both inputs are empty.
func MergeTags(base, extra []string) []string {
	if len(base) == 0 && len(extra) == 0 {
		return nil
	}
	return lo.Uniq(append(trimNonEmpty(base), trimNonEmpty(extra)...))
}

func LookupPath(value any, path string) any {
	if path == "" || path == "$" {
		return value
	}
	path = strings.TrimPrefix(path, "$.")
	path = strings.TrimPrefix(path, ".")
	current := value
	for _, part := range strings.Split(path, ".") {
		if part == "" {
			continue
		}
		switch typed := current.(type) {
		case map[string]any:
			current = typed[part]
		case []any:
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index >= len(typed) {
				return nil
			}
			current = typed[index]
		case []string:
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index >= len(typed) {
				return nil
			}
			current = typed[index]
		default:
			return nil
		}
	}

	return current
}

func CommaList(value string) []string {
	if value == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	return trimNonEmpty(parts)
}

func trimNonEmpty(values []string) []string {
	return lo.FilterMap(values, func(value string, _ int) (string, bool) {
		trimmed := strings.TrimSpace(value)
		return trimmed, trimmed != ""
	})
}

// URLEntry is one item from a multi-URL annotation. Title is empty when the
// entry was given as a bare URL.
type URLEntry struct {
	Title string
	URL   string
}

// URLEntriesFromAnnotation parses the AnnotationURLs value into one or more
// entries. Format: [Title=]URL,[Title=]URL,... Bare URLs are accepted (no
// Title=); a single bare URL preserves the legacy single-card behaviour.
//
// "Title=" parsing is skipped when the part before "=" looks like a URL
// scheme, so query strings like "https://x?foo=bar" don't get mistaken for a
// title.
func URLEntriesFromAnnotation(value string) []URLEntry {
	if value == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	entries := make([]URLEntry, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		title, raw, ok := strings.Cut(part, "=")
		if !ok || strings.Contains(title, "://") {
			entries = append(entries, URLEntry{URL: part})
			continue
		}
		title = strings.TrimSpace(title)
		raw = strings.TrimSpace(raw)
		if title == "" || raw == "" {
			continue
		}
		entries = append(entries, URLEntry{Title: title, URL: raw})
	}
	return entries
}

func PanelsFromAnnotations(annotations map[string]string) []compass.Panel {
	if annotations[AnnotationGrafanaPanels] == "" {
		return nil
	}

	entries := strings.Split(annotations[AnnotationGrafanaPanels], ",")
	panels := make([]compass.Panel, 0, len(entries))
	for _, entry := range entries {
		title, panelURL, ok := strings.Cut(strings.TrimSpace(entry), "=")
		if !ok || title == "" || panelURL == "" {
			continue
		}
		panelURL, ok = ValidHTTPURL(panelURL)
		if !ok {
			continue
		}
		panels = append(panels, compass.Panel{Title: title, URL: panelURL})
	}

	return panels
}

// LinksFromAnnotations parses compass.adinhodovic.com/links entries.
// Format: [icon|]Label=URL,[icon|]Label=URL. URLs may be http(s) or
// root-relative paths.
func LinksFromAnnotations(annotations map[string]string) []compass.Link {
	if annotations[AnnotationLinks] == "" {
		return nil
	}

	entries := strings.Split(annotations[AnnotationLinks], ",")
	links := make([]compass.Link, 0, len(entries))
	for _, entry := range entries {
		label, linkURL, ok := strings.Cut(strings.TrimSpace(entry), "=")
		if !ok || label == "" || linkURL == "" {
			continue
		}
		icon := ""
		if left, right, ok := strings.Cut(label, "|"); ok {
			icon = strings.TrimSpace(left)
			label = right
		}
		label = strings.TrimSpace(label)
		linkURL, ok = ValidLinkURL(linkURL)
		if label == "" || !ok {
			continue
		}
		links = append(links, compass.Link{Label: label, URL: linkURL, Icon: icon})
	}

	return links
}

// RedactURLError strips userinfo and the query string from the URL inside a
// *url.Error so endpoint credentials (basic-auth passwords, ?apikey=) never
// reach logs or the debug page. Other errors pass through unchanged.
func RedactURLError(err error) error {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return err
	}
	if u, parseErr := url.Parse(ue.URL); parseErr == nil {
		u.User = nil
		u.RawQuery = ""
		u.Fragment = ""
		ue.URL = u.String()
	} else {
		ue.URL = "<redacted>"
	}
	return err
}

// SameOriginRedirect is an http.Client CheckRedirect policy. Go strips only
// Authorization and Cookie on cross-host redirects, so custom credential
// headers (X-Api-Key, ...) would follow a redirect to any host. Refuse
// redirects that change host or downgrade https to http.
func SameOriginRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	prev := via[len(via)-1].URL
	if req.URL.Host != prev.Host {
		return fmt.Errorf("refusing redirect to a different host %q", req.URL.Host)
	}
	if prev.Scheme == "https" && req.URL.Scheme != "https" {
		return errors.New("refusing redirect from https to http")
	}
	return nil
}
