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
	if err := run([]string{"dlq", "list", "-page", "2", "-page-size", "100"}, io.Discard); err == nil || errors.Is(err, errUsage) {
		t.Errorf("valid arguments: err = %v, want the missing DATABASE_URL", err)
	}
}
