package main

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

// TestDLQArgumentsAreValidatedFirst: invalid dlq arguments are refused
// before any configuration is read or any connection is made.
func TestDLQArgumentsAreValidatedFirst(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	for _, args := range [][]string{
		{"dlq"},
		{"dlq", "retry"},
		{"dlq", "retry", "0"},
		{"dlq", "retry", "-3"},
		{"dlq", "retry", "abc"},
		{"dlq", "retry", "1", "2"},
		{"dlq", "remove", "1"},
		{"dlq", "list", "-page", "0"},
		{"dlq", "list", "-page-size", "0"},
		{"dlq", "list", "-page-size", "101"},
		{"dlq", "list", "-page", "x"},
		{"dlq", "list", "extra"},
	} {
		if err := run(args, io.Discard); !errors.Is(err, errUsage) {
			t.Errorf("%v: err = %v, want a usage error", args, err)
		}
	}
	// Valid arguments get as far as the configuration.
	for _, args := range [][]string{{"dlq", "list", "-page", "2", "-page-size", "100"}, {"dlq", "retry", "42"}} {
		if err := run(args, io.Discard); err == nil || errors.Is(err, errUsage) {
			t.Errorf("valid arguments %v: err = %v, want the missing DATABASE_URL", args, err)
		}
	}
}

// TestBrowserSitePilotStages (D-80): Site B, rendered in a browser, takes
// scope-mode stages only (its scripts and data files cannot be listed in
// advance), with a budget of at most robots.txt plus its page limit times
// its per-page request limit. Both refusals come before Redis is used (the
// address is unreachable).
func TestBrowserSitePilotStages(t *testing.T) {
	const unreachable = "127.0.0.1:1"
	err := pilotCommand(context.Background(), "pilot-set", []string{"forkcast", "https://forkcast.org/calls/"}, 100, false, "test", unreachable, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "use pilot-set -scope") {
		t.Errorf("URL-mode stage for a browser site: %v, want a refusal", err)
	}
	limit := int64(121*41 + 1)
	err = pilotCommand(context.Background(), "pilot-set", []string{"forkcast"}, limit+1, true, "test", unreachable, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "exceeds the site's page limit 121 x 41 request(s) per page") {
		t.Errorf("budget above the cap: %v, want a refusal", err)
	}
	// Site C's cap is unchanged: 600 pages + robots.txt.
	err = pilotCommand(context.Background(), "pilot-set", []string{"bitcointalk"}, 602, true, "test", unreachable, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "(601)") {
		t.Errorf("Site C budget above 601: %v, want a refusal", err)
	}
}
