package main

import (
	"errors"
	"io"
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
