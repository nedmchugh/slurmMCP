// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package config

import (
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func envFrom(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(nil, envFrom(nil), io.Discard)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Config{Timeout: DefaultTimeout, LogLevel: slog.LevelInfo, ParseMode: ParseModeAuto}
	if cfg != want {
		t.Errorf("got %+v, want %+v", cfg, want)
	}
}

func TestLoadEnv(t *testing.T) {
	env := map[string]string{
		EnvReadOnly:       "true",
		EnvAllowNodeAdmin: "1",
		EnvTimeout:        "5s",
		EnvSlurmBinDir:    "/opt/slurm/bin/",
		EnvLogLevel:       "DEBUG",
		EnvParseMode:      "text",
	}
	cfg, err := Load(nil, envFrom(env), io.Discard)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Config{
		ReadOnly: true, AllowNodeAdmin: true, Timeout: 5 * time.Second,
		SlurmBinDir: "/opt/slurm/bin", LogLevel: slog.LevelDebug, ParseMode: ParseModeText,
	}
	if cfg != want {
		t.Errorf("got %+v, want %+v", cfg, want)
	}
}

func TestFlagsOverrideEnv(t *testing.T) {
	env := map[string]string{EnvReadOnly: "true", EnvTimeout: "5s", EnvLogLevel: "error"}
	args := []string{"-read-only=false", "--timeout", "1m", "-log-level", "warn", "-allow-node-admin"}
	cfg, err := Load(args, envFrom(env), io.Discard)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ReadOnly || !cfg.AllowNodeAdmin || cfg.Timeout != time.Minute || cfg.LogLevel != slog.LevelWarn {
		t.Errorf("unexpected config %+v", cfg)
	}
}

func TestLoadErrors(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		env     map[string]string
		wantErr string
	}{
		{"bad bool env", nil, map[string]string{EnvReadOnly: "maybe"}, EnvReadOnly},
		{"bad admin env", nil, map[string]string{EnvAllowNodeAdmin: "x"}, EnvAllowNodeAdmin},
		{"bad timeout env", nil, map[string]string{EnvTimeout: "soon"}, EnvTimeout},
		{"bad level env", nil, map[string]string{EnvLogLevel: "loud"}, EnvLogLevel},
		{"bad level flag", []string{"-log-level=loud"}, nil, "log level"},
		{"zero timeout", []string{"-timeout=0s"}, nil, "timeout must be positive"},
		{"negative timeout", []string{"-timeout=-1s"}, nil, "timeout must be positive"},
		{"bad parse mode", []string{"-parse-mode=xml"}, nil, "parse mode"},
		{"relative bin dir", []string{"-slurm-bin-dir=bin"}, nil, "absolute"},
		{"unknown flag", []string{"-bogus"}, nil, "bogus"},
		{"positional", []string{"extra"}, nil, "unexpected arguments"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(tt.args, envFrom(tt.env), io.Discard)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("got error %v, want one containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestHelp(t *testing.T) {
	var sb strings.Builder
	_, err := Load([]string{"-h"}, envFrom(nil), &sb)
	if !errors.Is(err, ErrHelp) {
		t.Fatalf("got %v, want ErrHelp", err)
	}
	for _, flagName := range []string{"read-only", "allow-node-admin", "timeout", "slurm-bin-dir", "log-level", "parse-mode"} {
		if !strings.Contains(sb.String(), flagName) {
			t.Errorf("usage does not mention %q", flagName)
		}
	}
}

func TestParseLevel(t *testing.T) {
	for in, want := range map[string]slog.Level{
		"debug": slog.LevelDebug, "INFO": slog.LevelInfo, "": slog.LevelInfo,
		"warning": slog.LevelWarn, "warn": slog.LevelWarn, "error": slog.LevelError, "\twarn": slog.LevelWarn,
	} {
		got, err := parseLevel(in)
		if err != nil || got != want {
			t.Errorf("parseLevel(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
}
