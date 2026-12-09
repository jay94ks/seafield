// SPDX-License-Identifier: Apache-2.0

package reconcile

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/logsub"
)

type appliedDriver struct{}

func (appliedDriver) Execute(context.Context, string, Operation) (Outcome, error) {
	return EffectApplied, nil
}
func (appliedDriver) Recover(context.Context, string, Operation) (Outcome, error) {
	return EffectApplied, nil
}

func TestJournalStepDebugLine(t *testing.T) {
	previous, slogPrevious := logsub.Default(), slog.Default()
	g := logsub.New(io.Discard, 1<<20)
	logsub.SetDefault(g)
	t.Cleanup(func() { logsub.SetDefault(previous); slog.SetDefault(slogPrevious) })

	j, err := OpenJournal(filepath.Join(t.TempDir(), "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	j.LogAs(logsub.Network)
	if err := j.Desired("net/a", Desired{Revision: 4, Resource: Resource{Generation: 2, Spec: "secret-spec", Present: true}}, 4); err != nil {
		t.Fatal(err)
	}
	ring := func() string {
		var lines []string
		for _, e := range g.Ring.Read(logsub.Query{MinLevel: slog.LevelDebug}).Entries {
			lines = append(lines, string(e.Line))
		}
		return strings.Join(lines, "\n")
	}
	if err := j.Step(context.Background(), "net/a", appliedDriver{}); err != nil {
		t.Fatal(err)
	}
	if text := ring(); text != "" {
		t.Fatalf("network debug off but ring = %s", text)
	}
	g.Levels.Set([]logsub.Sub{logsub.Network})
	for i := 0; i < 3; i++ {
		_ = j.Step(context.Background(), "net/a", appliedDriver{})
	}
	text := ring()
	if !strings.Contains(text, "journal step: key=net/a desired=2") || !strings.Contains(text, `"sub":"network"`) {
		t.Fatalf("ring = %s", text)
	}
	// S5 canary: a Spec never reaches a debug line.
	if strings.Contains(text, "secret-spec") {
		t.Fatalf("spec leaked: %s", text)
	}
}
