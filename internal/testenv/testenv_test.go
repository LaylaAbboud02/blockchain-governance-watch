package testenv

import "testing"

func TestCheckDatabaseURL(t *testing.T) {
	tests := []struct {
		name string
		url  string
		ok   bool
	}{
		{"test database", "postgres://bgw:pw@127.0.0.1:55432/bgw_test?sslmode=disable", true},
		{"key-value form", "host=127.0.0.1 user=bgw dbname=bgw_test sslmode=disable", true},
		{"unset", "", false},
		{"development database", "postgres://bgw:pw@postgres:5432/bgw?sslmode=disable", false},
		{"default postgres database", "postgres://bgw:pw@127.0.0.1:5432/postgres", false},
		{"suffix not at the end", "postgres://bgw:pw@127.0.0.1:5432/bgw_test_copy", false},
		{"test without underscore", "postgres://bgw:pw@127.0.0.1:5432/bgwtest", false},
		{"unparseable", "postgres://bgw:pw@127.0.0.1:notaport/bgw_test", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckDatabaseURL(tt.url)
			if tt.ok && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !tt.ok && err == nil {
				t.Fatal("expected the database to be refused")
			}
		})
	}
}

func TestCheckRedisAddr(t *testing.T) {
	tests := []struct {
		addr string
		ok   bool
	}{
		{"127.0.0.1:56379", true},
		{"localhost:6379", true},
		{"[::1]:6379", true},
		{"127.0.0.2:6379", true}, // still the loopback network
		{"", false},
		{"redis:6379", false},    // the Compose service name
		{"10.0.0.5:6379", false}, // a private network host
		{"redis.example.org:6379", false},
		{"127.0.0.1", false}, // no port
		{"localhost.example.org:6379", false},
	}
	for _, tt := range tests {
		err := CheckRedisAddr(tt.addr)
		if tt.ok && err != nil {
			t.Errorf("CheckRedisAddr(%q) = %v, want nil", tt.addr, err)
		}
		if !tt.ok && err == nil {
			t.Errorf("CheckRedisAddr(%q) = nil, want refusal", tt.addr)
		}
	}
}
