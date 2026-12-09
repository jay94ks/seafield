// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/workload"
)

// Z2, Z7: resource limits, the stop grace period, readiness, labels, a
// declared healthcheck and log rotation limits change on the running
// container; anything else needs a new generation.
func TestTaskSettingsRuntimeUpdateAcceptsOnlyRunningSettings(t *testing.T) {
	base := ComposeService{Image: "img@sha256:" + strings.Repeat("a", 64), CPUs: "0.5", Memory: "256m", StopGracePeriod: "10s", Labels: map[string]string{"team": "a"}, Networks: map[string]Attachment{"front": {IPv4: "10.1.0.5"}}}
	base.Healthcheck = &Healthcheck{Test: []string{"CMD", "true"}, Interval: "10s"}
	base.Logging = &workload.LogPolicy{Driver: "local", Options: map[string]string{"max-size": "10m", "max-file": "3"}}
	logging := func(driver string, options map[string]string) *workload.LogPolicy {
		return &workload.LogPolicy{Driver: driver, Options: options}
	}
	claim, step := aliasClaim(t, base)
	if TaskSettingsRuntimeUpdate(claim, step) {
		t.Fatal("unchanged Task reported as an update instead of Keep")
	}
	for name, mutate := range map[string]func(*ComposeService){
		"cpus":      func(s *ComposeService) { s.CPUs = "1" },
		"memory":    func(s *ComposeService) { s.Memory = "512m" },
		"stop":      func(s *ComposeService) { s.StopGracePeriod = "30s" },
		"labels":    func(s *ComposeService) { s.Labels = map[string]string{"team": "b"} },
		"readiness": func(s *ComposeService) { s.Sfc.Readiness = &Readiness{Kind: "http", Path: "/ok", Port: 80} },
		"together":  func(s *ComposeService) { s.CPUs, s.Memory, s.Labels = "2", "1g", nil },
		"healthcheck interval": func(s *ComposeService) {
			s.Healthcheck = &Healthcheck{Test: []string{"CMD", "true"}, Interval: "30s"}
		},
		"healthcheck command": func(s *ComposeService) {
			s.Healthcheck = &Healthcheck{Test: []string{"CMD-SHELL", "curl -f localhost"}}
		},
		"healthcheck off": func(s *ComposeService) { s.Healthcheck = &Healthcheck{Disable: true} },
		"log max-size": func(s *ComposeService) {
			s.Logging = logging("local", map[string]string{"max-size": "50m", "max-file": "3"})
		},
		"log max-file": func(s *ComposeService) {
			s.Logging = logging("local", map[string]string{"max-size": "10m", "max-file": "9"})
		},
	} {
		next := base
		mutate(&next)
		target := step
		target.Goal = goal(next)
		if !TaskSettingsRuntimeUpdate(claim, target) {
			t.Fatal("running-container setting requires replacement", name)
		}
	}
	for name, mutate := range map[string]func(*ComposeService){
		"image":       func(s *ComposeService) { s.Image = "img@sha256:" + strings.Repeat("b", 64) },
		"stop signal": func(s *ComposeService) { s.StopSignal = "SIGINT" },
		"lift memory": func(s *ComposeService) { s.Memory = "" },
		"lift cpus":   func(s *ComposeService) { s.CPUs = "" },
		"and init":    func(s *ComposeService) { s.CPUs, s.Init = "1", true },
		"and addresses": func(s *ComposeService) {
			s.Memory, s.Networks = "1g", map[string]Attachment{"front": {IPv4: "10.1.0.6"}}
		},
		// The image's own healthcheck would take over or be overridden.
		"healthcheck dropped": func(s *ComposeService) { s.Healthcheck = nil },
		"log driver":          func(s *ComposeService) { s.Logging = logging("json-file", base.Logging.Options) },
		"log option added": func(s *ComposeService) {
			s.Logging = logging("local", map[string]string{"max-size": "10m", "max-file": "3", "compress": "true"})
		},
		"log option dropped": func(s *ComposeService) { s.Logging = logging("local", map[string]string{"max-size": "10m"}) },
		"logging dropped":    func(s *ComposeService) { s.Logging = nil },
	} {
		next := base
		mutate(&next)
		target := step
		target.Goal = goal(next)
		if TaskSettingsRuntimeUpdate(claim, target) {
			t.Fatal("other change applied in place", name)
		}
	}
	next := base
	next.CPUs = "1"
	target := step
	target.Goal = goal(next)
	for name, change := range map[string]func(*Claim, *Step){
		"removed":    func(c *Claim, _ *Step) { c.Removed = true },
		"node":       func(_ *Claim, s *Step) { s.Node = "node-b" },
		"activation": func(_ *Claim, s *Step) { s.Activation = []Dependency{{Key: "dns/x", Condition: Applied}} },
		"command":    func(c *Claim, _ *Step) { c.Command.Value = "{" },
	} {
		c, s := claim, target
		change(&c, &s)
		if TaskSettingsRuntimeUpdate(c, s) {
			t.Fatal("settings update accepted without the exact original Task", name)
		}
	}
}
