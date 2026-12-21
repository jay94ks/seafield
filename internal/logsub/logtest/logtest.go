// SPDX-License-Identifier: Apache-2.0

// Package logtest captures the process log in a test so it can assert that a
// refusal or wait reason was logged once, and again only when the reason
// changed (the refusal/wait logging rule). Test code only.
package logtest

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/jay94ks/seafield/internal/logsub"
)

// Capture is the log written since Start.
type Capture struct {
	t    *testing.T
	mu   sync.Mutex
	buf  bytes.Buffer
	read func() string // set by Of: the text comes from elsewhere
}

// Of asserts over log text that read returns (a child process's log file,
// for example) in place of this process's log.
func Of(t *testing.T, read func() string) *Capture { return &Capture{t: t, read: read} }

func (c *Capture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}

// Start makes the default log write to a Capture until the test ends.
func Start(t *testing.T) *Capture {
	t.Helper()
	c := &Capture{t: t}
	old, slogOld := logsub.Default(), slog.Default()
	logsub.SetDefault(logsub.New(c, 1<<16))
	// SetDefault(nil) leaves slog's default as it is, so put it back too:
	// a later test that reads the std log must not find this capture.
	t.Cleanup(func() { logsub.SetDefault(old); slog.SetDefault(slogOld) })
	return c
}

// Text is everything logged so far.
func (c *Capture) Text() string {
	if c.read != nil {
		return c.read()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

// Count is how many log lines contain substr.
func (c *Capture) Count(substr string) int {
	n := 0
	for _, line := range strings.Split(c.Text(), "\n") {
		if strings.Contains(line, substr) {
			n++
		}
	}
	return n
}

// Once fails the test unless exactly one line contains substr.
func (c *Capture) Once(substr string) {
	c.t.Helper()
	if n := c.Count(substr); n != 1 {
		c.t.Fatalf("%q logged %d times, want once:\n%s", substr, n, c.Text())
	}
}

// Never fails the test if any line contains substr.
func (c *Capture) Never(substr string) {
	c.t.Helper()
	if n := c.Count(substr); n != 0 {
		c.t.Fatalf("%q logged %d times, want none:\n%s", substr, n, c.Text())
	}
}

// OnlyOnChange runs act repeatedly (times) and fails unless substr was
// logged exactly want times in total: a repeated refusal with one reason
// logs once.
func (c *Capture) OnlyOnChange(substr string, times, want int, act func()) {
	c.t.Helper()
	before := c.Count(substr)
	for i := 0; i < times; i++ {
		act()
	}
	if got := c.Count(substr) - before; got != want {
		c.t.Fatalf("%q logged %d times over %d runs, want %d:\n%s", substr, got, times, want, c.Text())
	}
}
