package main

import (
	"os"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// The Blueprint stays deployable on a free account and safe to publish.
func TestBlueprint(t *testing.T) {
	b, err := os.ReadFile("../../render.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var bp struct {
		Services []struct {
			Type, Name, Runtime, Plan, DockerfilePath, DockerCommand, HealthCheckPath string
			AutoDeploy                                                                bool
			EnvVars                                                                   []struct {
				Key, Value string
				Sync       *bool `json:"sync"`
			} `json:"envVars"`
		} `json:"services"`
	}
	if err := yaml.UnmarshalStrict(b, &bp); err != nil {
		t.Fatalf("render.yaml: %v", err)
	}
	if len(bp.Services) != 1 {
		t.Fatalf("want one service, got %d", len(bp.Services))
	}
	s := bp.Services[0]
	if s.Type != "web" || s.Runtime != "docker" || s.Plan != "free" || s.HealthCheckPath != "/healthz" {
		t.Errorf("service: %+v", s)
	}
	if _, err := os.Stat("../../" + strings.TrimPrefix(s.DockerfilePath, "./")); err != nil {
		t.Errorf("dockerfilePath: %v", err)
	}
	// Render doesn't interpolate dockerCommand, and the image has no shell.
	if strings.ContainsAny(s.DockerCommand, "$\"'|;&") {
		t.Errorf("dockerCommand must be a plain argument list: %q", s.DockerCommand)
	}
	for _, want := range []string{"-listen=:10000", "-admin-listen=127.0.0.1:", "-policy-config=/opt/writ/policy/simulators.yaml"} {
		if !strings.Contains(s.DockerCommand, want) {
			t.Errorf("dockerCommand missing %s", want)
		}
	}
	// No real credentials in the file: nothing that looks like a Render key.
	if strings.Contains(string(b), "rnd_") {
		t.Error("render.yaml must not contain API keys")
	}
}
