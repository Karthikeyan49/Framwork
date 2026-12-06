package main

import (
	"io"
	"slices"
	"testing"
)

func TestM21WorkerAdminModes(t *testing.T) {
	assignment := []string{"--principal", "hosted_pool_1", "--tenant", "7cef5059-d2ba-4a61-84d3-addcd1c8f966", "--operator", "WORK-123"}
	pool := append(slices.Clone(assignment), "--pool")
	config := []string{"--pool-config", "--operator", "WORK-123"}
	for _, tc := range []struct {
		name, env, hosted string
		args              []string
		want              string
		burst             int
	}{
		{"legacy", "test", "", assignment, "single", 1},
		{"check", "test", "", []string{"--check"}, "check", 1},
		{"add", "production", "true", pool, "add", 1},
		{"remove", "production", "true", append(slices.Clone(pool), "--disable"), "remove", 1},
		{"add-while-preview", "test", "true", pool, "", 0},
		{"add-without-opt-in", "production", "false", pool, "", 0},
		{"pool-with-check", "production", "true", []string{"--check", "--pool"}, "", 0},
		{"pool-with-config", "production", "true", append(slices.Clone(pool), "--pool-config"), "", 0},
		{"config-default", "production", "true", config, "config", 1},
		{"config-burst", "production", "true", append(slices.Clone(config), "--pool-burst", "4"), "config", 4},
		{"config-disable", "production", "true", append(slices.Clone(config), "--disable"), "config", 0},
		{"config-out-of-range", "production", "true", append(slices.Clone(config), "--pool-burst", "17"), "", 0},
		{"config-conflicting-burst", "production", "true", append(slices.Clone(config), "--disable", "--pool-burst", "1"), "", 0},
		{"bad-principal", "production", "true", append(slices.Clone(pool), "--principal", "not a role"), "", 0},
		{"bad-tenant", "production", "true", append(slices.Clone(pool), "--tenant", "unknown"), "", 0},
		{"missing-reference", "production", "true", append(slices.Clone(pool), "--operator", ""), "", 0},
		{"free-text-reference", "production", "true", append(slices.Clone(pool), "--operator", "free text"), "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{"APP_ENV": tc.env, "HOSTED_WORKSPACES_ENABLED": tc.hosted}
			o, err := parseOptions(tc.args, func(key string) string { return env[key] }, io.Discard)
			if tc.want == "" {
				if err == nil {
					t.Fatal("invalid options were accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			mode := "single"
			switch {
			case o.check:
				mode = "check"
			case o.poolConfig:
				mode = "config"
			case o.pool && o.disable:
				mode = "remove"
			case o.pool:
				mode = "add"
			}
			if mode != tc.want || o.burst != tc.burst {
				t.Fatalf("mode %q, burst %d", mode, o.burst)
			}
		})
	}
}
