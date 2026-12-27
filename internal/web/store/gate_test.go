// SPDX-License-Identifier: Apache-2.0

package store

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

// Only these write whether or not this server is the writer: what a mere
// reader causes, and the record of a signed operation. Everything else goes
// through update, which asks the gate.
func TestWritesWithoutTheGate(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	decl := regexp.MustCompile(`(?m)^func (?:\([^)]*\) )?(\w+)`)
	var found []string
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if file == "gate_test.go" {
			continue
		}
		for _, at := range regexp.MustCompile(`db\.Update\(`).FindAllIndex(raw, -1) {
			names := decl.FindAllSubmatch(raw[:at[0]], -1)
			found = append(found, string(names[len(names)-1][1]))
		}
	}
	slices.Sort(found)
	want := []string{"AppendAudit", "CreateOp", "EndSession", "ExpireOpenSessions", "ExtendSession", "MarkNotificationsRead", "PruneAudit", "PruneOps", "PruneSessions", "PutLayout", "PutPrefs", "PutSession", "UpdateOp", "migrate", "update"}
	slices.Sort(want)
	if !slices.Equal(found, want) {
		t.Fatalf("writes without the gate %v, want %v", found, want)
	}
}

func TestGate(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "web.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	open := false
	s.SetGate(func() error {
		if open {
			return nil
		}
		return errors.New("another server writes")
	})
	if err := s.PutWriterNumber(1, 2); !errors.Is(err, ErrNotWriter) {
		t.Fatal(err)
	}
	if err := s.PutPrefs("u", []byte("{}")); err != nil {
		t.Fatal("a reader's write", err)
	}
	open = true
	if err := s.PutWriterNumber(1, 2); err != nil {
		t.Fatal(err)
	}
	if term, seq, err := s.WriterNumber(); err != nil || term != 1 || seq != 2 {
		t.Fatal(term, seq, err)
	}
}
