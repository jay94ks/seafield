// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"slices"
	"testing"
	"time"
)

func drainedFirst(o Observation) bool {
	return slices.ContainsFunc(o.DrainedBackends, func(b BackendObservation) bool { return b.Generation == 1 })
}

// cutAfter waits for a request's end and requires that it came no earlier than
// kept and broke the answer off.
func cutAfter(t *testing.T, ended <-chan error, kept time.Duration) {
	t.Helper()
	if !isOpen(ended, kept) {
		t.Fatal("the request ended before its limit")
	}
	select {
	case err := <-ended:
		if err == nil {
			t.Fatal("a cut answer looks complete")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the request outlived its limit")
	}
}

// A request on a leaving backend whose successor serves may run for the long
// limit; past it the answer is broken off and the backend is drained.
func TestLongRequestOnLeavingBackendIsCut(t *testing.T) {
	f := newLeaveFixture(t, true, false)
	f.m.leaveLongest, f.m.stopLongest = 1500*time.Millisecond, 100*time.Millisecond
	_, slow := f.open("/slow", "")
	f.reconcile(1, f.spec(2, true, true))
	cutAfter(t, slow, 800*time.Millisecond)
	f.until("old generation drained", drainedFirst)
}

// A backend that is stopped with nothing to take over gives the short limit:
// an upload still coming is answered 503.
func TestSlowUploadToStoppingBackendIsAnswered(t *testing.T) {
	f := newLeaveFixture(t, false, false)
	f.m.stopLongest = 500 * time.Millisecond
	c, err := net.Dial("tcp", f.listen)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err = io.WriteString(c, "POST /upload HTTP/1.1\r\nHost: example.test\r\nContent-Length: 100\r\n\r\nhalf"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	start := time.Now()
	f.reconcile(1, f.spec(2, true, false))
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	response, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusServiceUnavailable || response.Header.Get("Retry-After") == "" {
		t.Fatal("answer", response.Status, response.Header)
	}
	if took := time.Since(start); took < 400*time.Millisecond {
		t.Fatal("cut after", took)
	}
	f.until("old generation drained", drainedFirst)
}

// A draining ingress gives the long limit, also with nothing to take over.
func TestLongRequestOnDrainingIngressIsCut(t *testing.T) {
	f := newLeaveFixture(t, false, false)
	f.m.leaveLongest, f.m.stopLongest = 1500*time.Millisecond, 100*time.Millisecond
	_, slow := f.open("/slow", "")
	s := f.spec(2, false, false)
	s.Lifecycle.Drain, s.Lifecycle.Nonce = true, [16]byte{1}
	f.reconcile(2, s)
	cutAfter(t, slow, 800*time.Millisecond)
	f.until("gone", func(o Observation) bool {
		if !o.Gone {
			f.reconcile(2, s)
		}
		return o.Gone
	})
}
