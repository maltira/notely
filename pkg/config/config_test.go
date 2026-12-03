package config

import (
	"testing"
	"time"
)

type sampleCfg struct {
	Port    int           `env:"TEST_PORT" envDefault:"8080"`
	Timeout time.Duration `env:"TEST_TIMEOUT" envDefault:"5s"`
	Secret  string        `env:"TEST_SECRET,required"`
}

func TestLoad(t *testing.T) {
	t.Setenv("TEST_SECRET", "super-secret")
	t.Setenv("TEST_PORT", "9090")

	var cfg sampleCfg
	if err := Load(&cfg); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Port != 9090 || cfg.Timeout != 5*time.Second || cfg.Secret != "super-secret" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestLoadMissingRequired(t *testing.T) {
	var cfg sampleCfg
	if err := Load(&cfg); err == nil {
		t.Fatal("expected error when required env var is missing")
	}
}

func TestParseRateLimit(t *testing.T) {
	tests := []struct {
		spec    string
		wantN   int
		wantWin time.Duration
		wantErr bool
	}{
		{spec: "300/1m", wantN: 300, wantWin: time.Minute},
		{spec: "10 / 10s", wantN: 10, wantWin: 10 * time.Second},
		{spec: "0/1m", wantErr: true},
		{spec: "-5/1m", wantErr: true},
		{spec: "10/0s", wantErr: true},
		{spec: "bad-format", wantErr: true},
	}

	for _, tc := range tests {
		n, win, err := ParseRateLimit(tc.spec)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseRateLimit(%q): expected error, got nil", tc.spec)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseRateLimit(%q): unexpected error: %v", tc.spec, err)
		}
		if n != tc.wantN || win != tc.wantWin {
			t.Errorf("ParseRateLimit(%q) = (%d, %v), want (%d, %v)", tc.spec, n, win, tc.wantN, tc.wantWin)
		}
	}
}
