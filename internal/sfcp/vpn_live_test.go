// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// A list far larger than a datagram goes whole and the answer says it was
// taken; a handler's refusal ends the call with an error and a list that is
// not whole entries or too long is not sent.
func TestVPNLiveCarriesALongListAndAnswers(t *testing.T) {
	n := newThreeNodes(t)
	ivpnWaitBudget(t, n.a, n.pv.Key)
	var mu sync.Mutex // the handler runs on its own goroutine
	var gotApp [32]byte
	var gotList []byte
	answer, refuse := LiveTaken, false
	set := func(a uint8, r bool) {
		mu.Lock()
		defer mu.Unlock()
		answer, refuse = a, r
	}
	handled := func() ([32]byte, string) {
		mu.Lock()
		defer mu.Unlock()
		return gotApp, string(gotList)
	}
	if err := n.v.OnVPNLive(func(_ context.Context, s *Session, app [32]byte, list []byte) (uint8, error) {
		if s.Peer().Key != n.pa.Key {
			t.Errorf("the handler saw another sender")
		}
		mu.Lock()
		defer mu.Unlock()
		gotApp, gotList = app, append([]byte(nil), list...)
		if refuse {
			return 0, errors.New("not an entrance")
		}
		return answer, nil
	}); err != nil {
		t.Fatal(err)
	}
	s := n.a.directSession(n.pv.Key)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	app := [32]byte{5}
	list := make([]byte, 300*LiveEntrySize) // far past one datagram
	for i := range list {
		list[i] = byte(i)
	}
	got, err := s.CallVPNLive(ctx, app, list)
	if seen, sent := handled(); err != nil || got != LiveTaken || seen != app || sent != string(list) {
		t.Fatalf("answer %d, %v; handler got %d bytes", got, err, len(sent))
	}
	set(LiveNotReady, false)
	got, err = s.CallVPNLive(ctx, app, nil)
	if _, sent := handled(); err != nil || got != LiveNotReady || len(sent) != 0 {
		t.Fatalf("an empty list: %d %v", got, err)
	}
	set(LiveNotReady, true)
	if _, err = s.CallVPNLive(ctx, app, list[:LiveEntrySize]); err == nil {
		t.Fatal("a refused list was answered")
	}
	for _, bad := range [][]byte{{1, 2, 3}, make([]byte, LiveEntrySize*MaxIngressVPNLive+LiveEntrySize)} {
		if _, err = s.CallVPNLive(ctx, app, bad); !errors.Is(err, ErrFrame) {
			t.Fatalf("a list of %d bytes: %v", len(bad), err)
		}
	}
}
