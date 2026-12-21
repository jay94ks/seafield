// SPDX-License-Identifier: Apache-2.0

package state

import (
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/logsub"
	"strings"
)

// A user's ledger holds LedgerLimit receipts. With buildinfo.StateLedgerReleaseV1
// an operation names up to MaxRelease of the actor's own earlier requests; when
// the operation is applied their receipts leave the ledger and each becomes a
// tombstone: the request ID and digest only, no result body. A replay of a
// released request is refused as a duplicate (RequestConflict), never run
// again. Tombstones live under a key prefix no real actor can have, so the
// 256 count is unchanged; they have their own cap (TombstoneLimit per actor)
// and go with the epoch (rotate-ledger, window retirement).
//
// Memory: a tombstone is one tree row, about 71 bytes of actor prefix plus the
// ID (<=256, 36 for the web and sfcli) plus a 32-byte digest and a Result (~80
// bytes): about 250 bytes. TombstoneLimit rows for one actor are 2 MiB at most
// (TestTombstoneMemory measures it). Only user actors release, and a user's
// tombstones are cleared by rotate-ledger, so the bound is 2 MiB per user.
const (
	MaxRelease = 32
	// TombstoneLimit is the most tombstones one actor keeps in an epoch.
	TombstoneLimit = 8192

	tombstoneMark = "\x01"
)

// JoinRelease and ReleaseIDs convert between the IDs and Command.Release.
func JoinRelease(ids []string) string { return strings.Join(ids, "\x00") }

func (c Command) ReleaseIDs() []string {
	if c.Release == "" {
		return nil
	}
	return strings.Split(c.Release, "\x00")
}

func tombstoneKey(k requestKey) requestKey {
	return requestKey{actor: tombstoneMark + k.actor, id: k.id}
}

func isTombstoneActor(actor string) bool { return strings.HasPrefix(actor, tombstoneMark) }

func (s State) tombstoneCount(actor string) int {
	count := 0
	s.actorRequests(tombstoneMark+actor, func(requestKey, receipt) bool { count++; return true })
	return count
}

// releasable lists the entries of c.Release whose receipts s holds for the
// actor, when the entry uses the feature. At most MaxRelease; unknown IDs and
// the request's own ID are ignored (one log line says so). The ledger is
// released only through an authenticated user module entry.
func releasable(s State, c Command) []string {
	if c.Release == "" || !c.Uses(buildinfo.From(buildinfo.StateLedgerReleaseV1)) || !strings.HasPrefix(c.Actor, "user/") {
		return nil
	}
	if len(c.ReleaseIDs()) > MaxRelease {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, id := range c.ReleaseIDs() {
		if id == c.RequestID || seen[id] {
			continue
		}
		seen[id] = true
		if _, ok := s.request(requestKey{c.Actor, id}); ok {
			out = append(out, id)
		}
	}
	if len(out) != len(seen) {
		logsub.Infof(logsub.Engine, "ledger release of %s: %d of %d named requests are not in its ledger (ignored)", c.Actor, len(seen)-len(out), len(seen))
	}
	if len(out) == 0 {
		return nil
	}
	if have := s.tombstoneCount(c.Actor); have+len(out) > TombstoneLimit {
		logsub.Infof(logsub.Engine, "ledger release of %s ignored: %d tombstones held, limit %d; rotate-ledger clears them", c.Actor, have, TombstoneLimit)
		return nil
	}
	return out
}

// releaseReceipts turns the named receipts of actor into tombstones.
func releaseReceipts(n *State, actor string, ids []string, index uint64) {
	for _, id := range ids {
		k := requestKey{actor, id}
		old, ok := n.request(k)
		if !ok {
			continue
		}
		n.dropRequest(k)
		n.putRequest(tombstoneKey(k), receipt{digest: old.digest, result: Result{Code: RequestConflict, Index: old.result.Index}})
	}
	logsub.Infof(logsub.Engine, "entry %d: released %d receipts of %s (%d/%d held)", index, len(ids), actor, n.requestCount(actor), LedgerLimit)
}

// dropActorReceipts removes the receipts and the tombstones of actor.
func dropActorReceipts(n *State, actor string) {
	var drop []requestKey
	for _, a := range []string{actor, tombstoneMark + actor} {
		n.actorRequests(a, func(k requestKey, _ receipt) bool {
			drop = append(drop, k)
			return true
		})
	}
	for _, k := range drop {
		n.dropRequest(k)
	}
}

func noteReleasedReplay(c Command, _ receipt) {
	noteModuleRefusal(0, c, Result{Code: RequestConflict, Reason: "the request's receipt was released from the ledger; its result is not kept"}, "released-duplicate")
}
