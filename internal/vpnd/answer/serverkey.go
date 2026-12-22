// SPDX-License-Identifier: Apache-2.0

package answer

import (
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/vpnd"
)

// ErrCommandBusy is the refusal to open a command while another is open.
var ErrCommandBusy = errors.New("a command for this node's server key is already in progress")

// ErrCommandUnknown is the refusal of a command that is not one of the three.
var ErrCommandUnknown = errors.New("the command is not create, recreate or destroy")

// States of a command, as an administrator's tool sees them.
const (
	CmdOpen      = "open"      // asked for; sfvd has not reported it done
	CmdDone      = "done"      // sfvd reported the result
	CmdFailed    = "failed"    // sfvd could not do it (Reason says why)
	CmdCancelled = "cancelled" // the requester gave up before sfvd took it
	CmdUnknown   = "unknown"   // no such command: never made here, or sfcd restarted
)

// Command is one command of the server key and where it stands.
type Command struct {
	ID      string
	Command string
	State   string
	KeyID   string // the key sfvd reported when it was done ("" after a destroy)
	Reason  string // why it failed
}

// Held is what sfvd last reported: the public half of its server key (the
// private half never leaves sfvd), its own version and the protocols it can
// serve. Has is false when sfvd holds no key.
type Held struct {
	// Reported is false until sfvd reported to this run of sfcd: nothing is
	// known of its key then, which is not the same as "holds no key".
	Reported  bool
	Has       bool
	KeyID     string
	Key       string // base64
	SFVD      string
	Protocols []string
	At        time.Time
}

const keepDone = 16

// ServerKey is what this node's sfcd knows of its sfvd's server key. Only sfvd
// holds the key and nothing here is stored or written to Raft: sfcd keeps the
// last report in memory (node-local live state) and the one open command.
// sfvd reports at connect and after every change; sfcd never pushes, so a
// command waits here until sfvd asks (Command).
//
// A command ends only when sfvd reports its result, so a tool says "done"
// only for a key that is in use.
type ServerKey struct {
	// Now is the clock (default time.Now). The command counter begins at the
	// start time, so a restart of sfcd never repeats a Seq that sfvd holds.
	Now func() time.Time

	mu      sync.Mutex
	seq     uint64
	started bool
	cur     *Command
	taken   bool
	done    []Command // newest last, at most keepDone
	changed chan struct{}
	held    Held
	seen    time.Time
}

func (k *ServerKey) now() time.Time {
	if k.Now != nil {
		return k.Now()
	}
	return time.Now()
}

// begin sets the counter on first use, under mu.
func (k *ServerKey) begin() {
	if k.started {
		return
	}
	k.started = true
	k.seq = uint64(k.now().UnixMilli()) << 20
}

func (k *ServerKey) wake() {
	if k.changed != nil {
		close(k.changed)
	}
	k.changed = make(chan struct{})
}

func (k *ServerKey) finish(state, keyID, reason string) {
	c := *k.cur
	c.State, c.KeyID, c.Reason = state, keyID, reason
	k.done = append(k.done, c)
	if len(k.done) > keepDone {
		k.done = k.done[len(k.done)-keepDone:]
	}
	k.cur, k.taken = nil, false
	k.begin()
	k.seq++
	k.wake()
}

// Touch notes that sfvd asked something now: it is what tells that sfvd is
// there (it asks at least every MaxWait).
func (k *ServerKey) Touch() {
	k.mu.Lock()
	k.seen = k.now()
	k.mu.Unlock()
}

// Alive says sfvd asked within the last two long waits.
func (k *ServerKey) Alive() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return !k.seen.IsZero() && k.now().Sub(k.seen) <= 2*vpnd.MaxWait
}

// Held is the last report of sfvd and whether sfvd is there now. A report of a
// sfvd that stopped is not an answer: it is returned with alive false.
func (k *ServerKey) Held() (Held, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	alive := !k.seen.IsZero() && k.now().Sub(k.seen) <= 2*vpnd.MaxWait
	return k.held, alive
}

// Supports says sfvd reported that it serves the protocol.
func (k *ServerKey) Supports(protocol string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Contains(k.held.Protocols, protocol)
}

// Request opens a command. One command is open at a time.
func (k *ServerKey) Request(id, command string) error {
	switch command {
	case vpnd.CmdCreate, vpnd.CmdRecreate, vpnd.CmdDestroy:
	default:
		return ErrCommandUnknown
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.cur != nil {
		return ErrCommandBusy
	}
	k.begin()
	k.cur, k.taken = &Command{ID: id, Command: command, State: CmdOpen}, false
	k.seq++
	k.wake()
	return nil
}

// Status is where a command stands.
func (k *ServerKey) Status(id string) Command {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.cur != nil && k.cur.ID == id {
		return *k.cur
	}
	for i := len(k.done) - 1; i >= 0; i-- {
		if k.done[i].ID == id {
			return k.done[i]
		}
	}
	return Command{ID: id, State: CmdUnknown}
}

// Cancel ends a command sfvd has not taken yet. One it took cannot be taken
// back: it stays open until sfvd reports.
func (k *ServerKey) Cancel(id string) Command {
	k.mu.Lock()
	if k.cur != nil && k.cur.ID == id && !k.taken {
		k.finish(CmdCancelled, "", "")
	}
	k.mu.Unlock()
	return k.Status(id)
}

// Open is the id of the open command ("" if none).
func (k *ServerKey) Open() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.cur == nil {
		return ""
	}
	return k.cur.ID
}

// Command waits until the command differs from the one the caller holds and
// hands the open command to sfvd.
func (k *ServerKey) Command(ctx context.Context, after uint64) (vpnd.CommandAnswer, error) {
	for {
		k.mu.Lock()
		k.begin()
		k.seen = k.now()
		if k.changed == nil {
			k.changed = make(chan struct{})
		}
		ch, a := k.changed, vpnd.CommandAnswer{Seq: k.seq, Report: !k.held.Reported}
		if k.cur != nil && k.cur.State == CmdOpen {
			a.Request, a.Command = k.cur.ID, k.cur.Command
			if a.Seq != after {
				k.taken = true
			}
		}
		k.mu.Unlock()
		if a.Seq != after {
			return a, nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return a, ctx.Err()
		}
	}
}

// Report takes what sfvd holds. The command it answers ends with it.
func (k *ServerKey) Report(r vpnd.Request) error {
	h := Held{Reported: true, SFVD: r.SFVD, Protocols: slices.Clone(r.Protocols)}
	if r.Key != "" || r.KeyID != "" {
		raw, err := base64.StdEncoding.DecodeString(r.Key)
		if err != nil || len(raw) != 32 {
			return errors.New("vpn: the reported public key is not 32 bytes of base64")
		}
		var pub [32]byte
		copy(pub[:], raw)
		if vpnd.KeyIDOf(pub) != r.KeyID {
			return errors.New("vpn: the reported key id does not name the reported key")
		}
		h.Has, h.KeyID, h.Key = true, r.KeyID, r.Key
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	h.At = k.now()
	k.seen = h.At
	k.held = h
	if r.Request != "" && k.cur != nil && k.cur.ID == r.Request {
		if r.Failed != "" {
			k.finish(CmdFailed, "", r.Failed)
		} else {
			k.finish(CmdDone, h.KeyID, "")
		}
	}
	return nil
}
