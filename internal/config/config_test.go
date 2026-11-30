package config

import (
	"os"
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	// Restore even variables that were absent before the test.
	for _, key := range []string{"HTTP_ADDR", "DB_PATH"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := Load()
	if err != nil || cfg.HTTPAddr != ":8080" || cfg.DBPath != "./data/invest.db" {
		t.Fatalf("defaults: %+v, %v", cfg, err)
	}
	t.Setenv("HTTP_ADDR", "127.0.0.1:9090")
	t.Setenv("DB_PATH", "/tmp/example/app.db")
	cfg, err = Load()
	if err != nil || cfg.HTTPAddr != "127.0.0.1:9090" || cfg.DBPath != "/tmp/example/app.db" {
		t.Fatalf("overrides: %+v, %v", cfg, err)
	}
}

func TestInvalidConfiguration(t *testing.T) {
	for _, tc := range []struct{ key, value string }{
		{"HTTP_ADDR", ""}, {"HTTP_ADDR", "localhost"}, {"HTTP_ADDR", ":0"},
		{"HTTP_ADDR", ":65536"}, {"HTTP_ADDR", ":http"}, {"HTTP_ADDR", " :8080"},
		{"DB_PATH", ""}, {"DB_PATH", "   "}, {"DB_PATH", ":memory:"}, {"DB_PATH", "file:test.db"},
	} {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			t.Setenv("HTTP_ADDR", ":8080")
			t.Setenv("DB_PATH", "./data/invest.db")
			t.Setenv(tc.key, tc.value)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("expected an actionable %s error, got %v", tc.key, err)
			}
		})
	}
}
