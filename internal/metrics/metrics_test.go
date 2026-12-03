package metrics

import "testing"

func TestNormalizeMethod(t *testing.T) {
	tests := []struct{ in, want string }{
		{"GET", "GET"},
		{"HEAD", "HEAD"},
		{"OPTIONS", "OPTIONS"},
		{"get", "other"},
		{"XAAAAAAAAAAAAAAAAAAAAAAAA", "other"},
		{"", "other"},
	}
	for _, tt := range tests {
		if got := NormalizeMethod(tt.in); got != tt.want {
			t.Errorf("NormalizeMethod(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
