package urlnorm

import "testing"

func TestNormalize(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"already normal", "https://bips.dev/9/", "https://bips.dev/9/"},
		{"surrounding whitespace", "  https://bips.dev/9/\n", "https://bips.dev/9/"},
		{"uppercase scheme and host", "HTTPS://BIPS.Dev/9/", "https://bips.dev/9/"},
		{"path case kept", "https://bips.dev/Authors/", "https://bips.dev/Authors/"},
		{"empty path", "https://bips.dev", "https://bips.dev/"},
		{"trailing dot on host", "https://bips.dev./9/", "https://bips.dev/9/"},
		{"default https port", "https://bips.dev:443/9/", "https://bips.dev/9/"},
		{"default http port", "http://example.com:80/a", "http://example.com/a"},
		{"non-default port kept", "http://127.0.0.1:8080/a", "http://127.0.0.1:8080/a"},
		{"https on port 80 kept", "https://example.com:80/a", "https://example.com:80/a"},
		{"IPv6 host", "http://[::1]:8080/a", "http://[::1]:8080/a"},
		{"IPv6 default port", "http://[::1]:80/a", "http://[::1]/a"},
		{"fragment removed", "https://bips.dev/9/#abstract", "https://bips.dev/9/"},
		{"dot segments", "https://bips.dev/a/./b/../c", "https://bips.dev/a/c"},
		{"leading dot-dot", "https://bips.dev/../9/", "https://bips.dev/9/"},
		{"trailing slash kept", "https://bips.dev/9", "https://bips.dev/9"},
		{"double slash kept", "https://bips.dev//9/", "https://bips.dev//9/"},
		{"lowercase escape uppercased", "https://example.com/a%2fb", "https://example.com/a%2Fb"},
		{"unreserved escape decoded", "https://example.com/%7Euser/%41", "https://example.com/~user/A"},
		{"space stays encoded", "https://example.com/a%20b", "https://example.com/a%20b"},
		{"query sorted", "https://example.com/?b=2&a=1", "https://example.com/?a=1&b=2"},
		{"repeated names keep order", "https://example.com/?b=2&a=1&b=1", "https://example.com/?a=1&b=2&b=1"},
		{"empty query removed", "https://example.com/a?", "https://example.com/a"},
		{"empty pairs removed", "https://example.com/a?&x=1&&", "https://example.com/a?x=1"},
		{"query escapes normalized", "https://example.com/?q=%7e%2f", "https://example.com/?q=~%2F"},
		{"forum style query", "https://bitcointalk.org/index.php?topic=5.0", "https://bitcointalk.org/index.php?topic=5.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Normalize(tt.in)
			if err != nil {
				t.Fatalf("Normalize(%q) error = %v", tt.in, err)
			}
			if got != tt.want {
				t.Errorf("Normalize(%q) = %q, want %q", tt.in, got, tt.want)
			}
			// Normalizing twice must not change the result.
			again, err := Normalize(got)
			if err != nil || again != got {
				t.Errorf("Normalize is not idempotent: %q -> %q (%v)", got, again, err)
			}
		})
	}
}

func TestNormalizeRejects(t *testing.T) {
	tests := map[string]string{
		"relative":          "/9/",
		"no scheme":         "bips.dev/9/",
		"ftp":               "ftp://bips.dev/9/",
		"mailto":            "mailto:someone@example.com",
		"javascript":        "javascript:alert(1)",
		"credentials":       "https://user:secret@bips.dev/9/",
		"missing host":      "https:///9/",
		"invalid escape":    "https://bips.dev/%zz",
		"invalid host char": "https://bips dev/",
		"empty":             "",
	}
	for name, in := range tests {
		t.Run(name, func(t *testing.T) {
			if got, err := Normalize(in); err == nil {
				t.Errorf("Normalize(%q) = %q, want an error", in, got)
			}
		})
	}
}

func TestHost(t *testing.T) {
	tests := map[string]string{
		"https://BIPS.dev/9/":     "bips.dev",
		"https://bips.dev:443/9/": "bips.dev",
		"http://127.0.0.1:8080/a": "127.0.0.1",
		"https://bips.dev./":      "bips.dev",
		"http://[::1]:8080/a":     "::1",
	}
	for in, want := range tests {
		got, err := Host(in)
		if err != nil || got != want {
			t.Errorf("Host(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := Host("/relative"); err == nil {
		t.Error("Host(relative) error = nil, want an error")
	}
}
