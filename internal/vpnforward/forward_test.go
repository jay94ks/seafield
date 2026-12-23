// SPDX-License-Identifier: Apache-2.0

package vpnforward

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"sync"
	"testing"

	"github.com/jay94ks/seafield/internal/sfcp"
)

var (
	app  = [32]byte{9}
	gA   = sfcp.Identity{1}
	gB   = sfcp.Identity{2}
	user = netip.MustParseAddr("10.9.0.5")
	cont = netip.MustParseAddr("10.9.0.1")
)

type rules struct {
	mu       sync.Mutex
	entrance map[sfcp.Identity]bool
	owned    map[netip.Addr]bool
	asked    int
}

func (r *rules) Entrance(_ [32]byte, n sfcp.Identity) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked++
	if r.entrance[n] {
		return ""
	}
	return "denied"
}
func (r *rules) Owns(_ [32]byte, a netip.Addr) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.owned[a]
}
func (r *rules) set(n sfcp.Identity, ok bool) {
	r.mu.Lock()
	r.entrance[n] = ok
	r.mu.Unlock()
}

type inj struct {
	got []netip.Addr
	err error
}

func (i *inj) Inject(_ [32]byte, src netip.Addr, _ []byte) error {
	if i.err != nil {
		return i.err
	}
	i.got = append(i.got, src)
	return nil
}

type sent struct {
	to     sfcp.Identity
	kind   uint8
	packet []byte
}
type link struct {
	sent []sent
	err  error
}

func (l *link) SendIngressVPN(to sfcp.Identity, kind uint8, _ [32]byte, p []byte) error {
	if l.err != nil {
		return l.err
	}
	l.sent = append(l.sent, sent{to, kind, p})
	return nil
}

func v4(src, dst netip.Addr, payload int, proto byte) []byte {
	p := make([]byte, 20+payload)
	p[0] = 0x45
	binary.BigEndian.PutUint16(p[2:4], uint16(len(p)))
	p[8], p[9] = 64, proto
	copy(p[12:16], src.AsSlice())
	copy(p[16:20], dst.AsSlice())
	return p
}

func v6(src, dst netip.Addr, payload int, next byte) []byte {
	p := make([]byte, 40+payload)
	p[0] = 0x60
	binary.BigEndian.PutUint16(p[4:6], uint16(payload))
	p[6], p[7] = next, 64
	copy(p[8:24], src.AsSlice())
	copy(p[24:40], dst.AsSlice())
	return p
}

func setup() (*Anchor, *rules, *inj, *link) {
	r := &rules{entrance: map[sfcp.Identity]bool{gA: true}, owned: map[netip.Addr]bool{user: true}}
	i, l := &inj{}, &link{}
	return NewAnchor(sfcp.Identity{7}, r, i, l), r, i, l
}

func TestAnchorInjectsAPermittedEntrancesPacketAndRemembersIt(t *testing.T) {
	a, _, i, _ := setup()
	a.Handle(gA, sfcp.IngressVPNUp, app, v4(user, cont, 8, 17))
	if len(i.got) != 1 || i.got[0] != user {
		t.Fatalf("injected %v", i.got)
	}
	if e, ok := a.Entrance(app, user); !ok || e != gA {
		t.Fatalf("remembered %v %v", e, ok)
	}
}

// Losing the permit stops the very next packet: nothing has to find and close
// a session.
func TestAnchorStopsAtOnceWhenThePermitIsLost(t *testing.T) {
	a, r, i, _ := setup()
	pk := v4(user, cont, 8, 17)
	a.Handle(gA, sfcp.IngressVPNUp, app, pk)
	r.set(gA, false)
	a.Handle(gA, sfcp.IngressVPNUp, app, pk)
	a.Handle(gB, sfcp.IngressVPNUp, app, pk) // never an entrance
	if len(i.got) != 1 {
		t.Fatalf("%d packets injected, want 1", len(i.got))
	}
	if _, notEntrance, _, _, _, _, _ := a.Counts(); notEntrance != 2 {
		t.Fatalf("not-entrance drops %d", notEntrance)
	}
}

// A permitted entrance still cannot speak for an address that is no user of
// the app, and a packet that is not whole is dropped.
func TestAnchorJudgesTheSourceAndTheShapeOfEveryPacket(t *testing.T) {
	a, _, i, _ := setup()
	other := netip.MustParseAddr("10.9.0.77")
	a.Handle(gA, sfcp.IngressVPNUp, app, v4(other, cont, 8, 17))
	a.Handle(gA, sfcp.IngressVPNUp, app, v4(cont, cont, 8, 17)) // a container's address
	short := v4(user, cont, 8, 17)
	a.Handle(gA, sfcp.IngressVPNUp, app, short[:len(short)-1])
	a.Handle(gA, sfcp.IngressVPNUp, app, []byte{0x45})
	a.Handle(gA, sfcp.IngressVPNUp, app, []byte{0x10, 0, 0, 0})
	a.Handle(gA, sfcp.IngressVPNDown, app, v4(user, cont, 8, 17))
	if len(i.got) != 0 {
		t.Fatalf("injected %v", i.got)
	}
	_, _, bad, foreign, _, _, kind := a.Counts()
	if bad != 3 || foreign != 2 || kind != 1 {
		t.Fatalf("bad %d foreign %d kind %d", bad, foreign, kind)
	}
}

func TestAnchorRefusedInjectionIsNotRemembered(t *testing.T) {
	a, _, i, _ := setup()
	i.err = errors.New("plane closed")
	a.Handle(gA, sfcp.IngressVPNUp, app, v4(user, cont, 8, 17))
	if _, ok := a.Entrance(app, user); ok {
		t.Fatal("an address was remembered for a packet the plane refused")
	}
}

// When the entrance is the anchor itself nothing crosses the network, so no
// permit is asked; the source is still judged.
func TestAnchorLocalEntranceNeedsNoPermit(t *testing.T) {
	a, r, i, _ := setup()
	self := sfcp.Identity{7}
	a.HandleLocal(self, app, v4(user, cont, 8, 17))
	a.HandleLocal(self, app, v4(cont, cont, 8, 17))
	if r.asked != 0 {
		t.Fatalf("the permit was asked %d times for a local entrance", r.asked)
	}
	if len(i.got) != 1 {
		t.Fatalf("injected %d, want 1", len(i.got))
	}
}

// The reply goes where the address last came from; an address nobody has
// spoken for yet, or one whose entrance is gone, has no way back.
func TestAnchorReturnFollowsTheLastEntranceAndForgets(t *testing.T) {
	a, r, _, l := setup()
	reply := v4(cont, user, 8, 17)
	if _, ok := a.Return(app, reply); ok || len(l.sent) != 0 {
		t.Fatal("a packet was sent for an address with no entrance")
	}
	a.Handle(gA, sfcp.IngressVPNUp, app, v4(user, cont, 8, 17))
	if _, ok := a.Return(app, reply); !ok || len(l.sent) != 1 || l.sent[0].to != gA || l.sent[0].kind != sfcp.IngressVPNDown {
		t.Fatalf("sent %+v", l.sent)
	}
	// the user moved to another entrance
	r.set(gB, true)
	a.Handle(gB, sfcp.IngressVPNUp, app, v4(user, cont, 8, 17))
	a.Return(app, reply)
	if l.sent[1].to != gB {
		t.Fatalf("went to %v, want the last entrance", l.sent[1].to)
	}
	a.Forget(gB)
	if _, ok := a.Return(app, reply); ok || len(l.sent) != 2 {
		t.Fatal("a packet went to an entrance whose session closed")
	}
}

func TestOversizedPacketAnswersTheSenderWithICMPTooBig(t *testing.T) {
	l := &link{err: &sfcp.IngressVPNTooBigError{Limit: 1200}}
	e := NewEntrance(l)
	big := v4(user, cont, 1400, 17)
	reply, sent := e.Forward(gA, app, big)
	if sent || reply == nil {
		t.Fatalf("sent %v, reply %v", sent, reply)
	}
	src, dst, ok := ParseIP(reply)
	if !ok || src != cont || dst != user || reply[9] != 1 {
		t.Fatalf("reply %v -> %v ok %v proto %d", src, dst, ok, reply[9])
	}
	if reply[20] != 3 || reply[21] != 4 || binary.BigEndian.Uint16(reply[26:28]) != 1200 {
		t.Fatalf("icmp %v", reply[20:28])
	}
	if checksum(reply[:20]) != 0 || checksum(reply[20:]) != 0 {
		t.Fatal("a checksum is wrong")
	}
	// the quote is the head of the packet that was too big
	if string(reply[28:48]) != string(big[:20]) {
		t.Fatal("the quote is not the packet head")
	}
}

func TestICMPTooBigForIPv6AndNeverForAnError(t *testing.T) {
	u6, c6 := netip.MustParseAddr("fd00::5"), netip.MustParseAddr("fd00::1")
	reply := ICMPTooBig(v6(u6, c6, 1400, 17), 1100)
	src, dst, ok := ParseIP(reply)
	if !ok || src != c6 || dst != u6 || reply[6] != 58 || reply[40] != 2 || binary.BigEndian.Uint32(reply[44:48]) != 1100 {
		t.Fatalf("reply %v %v %v % x", src, dst, ok, reply[:48])
	}
	var pseudo []byte
	pseudo = append(pseudo, reply[8:40]...)
	pseudo = binary.BigEndian.AppendUint32(pseudo, uint32(len(reply)-40))
	pseudo = append(pseudo, 0, 0, 0, 58)
	pseudo = append(pseudo, reply[40:]...)
	if checksum(pseudo) != 0 {
		t.Fatal("the ICMPv6 checksum is wrong")
	}
	// no error about an error
	icmp4 := v4(user, cont, 8, 1)
	icmp4[20] = 3
	if ICMPTooBig(icmp4, 1200) != nil {
		t.Fatal("an ICMP error was answered with an ICMP error")
	}
	echo := v4(user, cont, 8, 1)
	echo[20] = 8
	if ICMPTooBig(echo, 1200) == nil {
		t.Fatal("a ping got no answer")
	}
	if ICMPTooBig([]byte{1, 2}, 1200) != nil {
		t.Fatal("a broken packet was answered")
	}
}

func TestAnotherSendFailureDropsLikeALostPacket(t *testing.T) {
	l := &link{err: sfcp.ErrIngressVPNNoSession}
	if reply, sent := NewEntrance(l).Forward(gA, app, v4(user, cont, 8, 17)); sent || reply != nil {
		t.Fatalf("sent %v reply %v", sent, reply)
	}
}

func liveAt(at uint64, addrs ...netip.Addr) []byte {
	var b []byte
	for _, a := range addrs {
		v := a.As4()
		b = append(b, v[:]...)
		b = binary.BigEndian.AppendUint64(b, at)
	}
	return b
}

func liveList(addrs ...netip.Addr) []byte { return liveAt(1, addrs...) }

// A user that only listens is known through the live list of its entrance,
// without having sent a packet: the anchor that now serves it can answer.
func TestLiveListMakesAListeningUserReachable(t *testing.T) {
	a, _, _, _ := setup()
	a.HandleLive(gA, app, liveList(user))
	if e, ok := a.Entrance(app, user); !ok || e != gA {
		t.Fatalf("entrance = %v %v", e, ok)
	}
	if !a.Reaches(app, user) {
		t.Fatal("a known entrance is not reachable")
	}
}

// The list is the whole set: an address that left it is forgotten, and the
// entrance's other addresses and other entrances' addresses stay.
func TestLiveListReplacesTheEntrancesEarlierList(t *testing.T) {
	a, r, _, _ := setup()
	other := netip.MustParseAddr("10.9.0.6")
	r.owned[other] = true
	r.entrance[gB] = true
	a.HandleLive(gB, app, liveList(other))
	a.HandleLive(gA, app, liveList(user))
	a.HandleLive(gA, app, nil)
	if _, ok := a.Entrance(app, user); ok {
		t.Fatal("an address that left the list is still remembered")
	}
	if e, ok := a.Entrance(app, other); !ok || e != gB {
		t.Fatal("another entrance's address was forgotten")
	}
}

// An address live on two entrances goes to the newer handshake, not to the
// datagram that arrived last; a user that moved is taken from the old entrance.
func TestLiveListNewestHandshakeWins(t *testing.T) {
	a, r, _, _ := setup()
	r.entrance[gB] = true
	a.HandleLive(gA, app, liveAt(5, user))
	a.HandleLive(gB, app, liveAt(3, user)) // older, arrives later
	if e, _ := a.Entrance(app, user); e != gA {
		t.Fatalf("an older handshake took the address: %v", e)
	}
	a.HandleLive(gB, app, liveAt(9, user))
	if e, _ := a.Entrance(app, user); e != gB {
		t.Fatalf("the newer handshake did not take it: %v", e)
	}
	// the old entrance's list, sent again later, does not take it back
	a.HandleLive(gA, app, liveAt(5, user))
	if e, _ := a.Entrance(app, user); e != gB {
		t.Fatal("the old entrance took the user back")
	}
	// and when it drops the address, the new holder stays
	a.HandleLive(gA, app, nil)
	if e, ok := a.Entrance(app, user); !ok || e != gB {
		t.Fatal("an entrance that no longer lists an address removed another's")
	}
}

// A packet through another entrance outranks the handshake it replaces.
func TestPacketThroughAnotherEntranceOutranksTheLastAnnouncement(t *testing.T) {
	a, r, _, _ := setup()
	r.entrance[gB] = true
	a.HandleLive(gA, app, liveAt(5, user))
	a.Handle(gB, sfcp.IngressVPNUp, app, v4(user, cont, 8, 17))
	a.HandleLive(gA, app, liveAt(5, user)) // the same list again
	if e, _ := a.Entrance(app, user); e != gB {
		t.Fatalf("entrance = %v", e)
	}
}

// Delivery asks again: an entrance that lost its permit, or an address that is
// no user address any more, is not reachable and nothing is sent.
func TestReturnAsksAgainAtDelivery(t *testing.T) {
	a, r, _, l := setup()
	a.HandleLive(gA, app, liveList(user))
	r.set(gA, false)
	if a.Reaches(app, user) {
		t.Fatal("an entrance without its permit is reachable")
	}
	if _, sent := a.Return(app, v4(cont, user, 8, 17)); sent || len(l.sent) != 0 {
		t.Fatal("a packet went to an entrance that lost its permit")
	}
	r.set(gA, true)
	a.HandleLive(gA, app, liveList(user))
	delete(r.owned, user)
	if a.Reaches(app, user) {
		t.Fatal("a released address is reachable")
	}
	if _, sent := a.Return(app, v4(cont, user, 8, 17)); sent || len(l.sent) != 0 {
		t.Fatal("a packet went to a released address")
	}
}

// The checks of a packet apply: a sender without the permit, an address that
// is no user of the app, and a list that is not whole entries.
func TestLiveListIsJudgedLikeAPacket(t *testing.T) {
	a, r, _, _ := setup()
	a.HandleLive(gB, app, liveList(user))
	if _, ok := a.Entrance(app, user); ok {
		t.Fatal("a sender that is no entrance was believed")
	}
	foreign := netip.MustParseAddr("10.9.0.99")
	if err := a.HandleLive(gA, app, liveList(foreign, user)); !errors.Is(err, ErrLiveLagging) {
		t.Fatalf("an address the books do not show must be asked again, got %v", err)
	}
	if _, ok := a.Entrance(app, foreign); ok {
		t.Fatal("a foreign address was remembered")
	}
	if _, ok := a.Entrance(app, user); !ok {
		t.Fatal("the good address beside a foreign one was dropped")
	}
	a.HandleLive(gA, app, []byte{1, 2, 3})
	if _, ok := a.Entrance(app, user); !ok {
		t.Fatal("a malformed list changed what was known")
	}
	r.set(gA, false)
	a.HandleLive(gA, app, nil)
	if _, ok := a.Entrance(app, user); !ok {
		t.Fatal("a sender that lost its permit changed what was known")
	}
}

func TestEncodeLiveIsTwelveBytesPerIPv4UserAndBounded(t *testing.T) {
	b, cut := EncodeLive([]Live{{user, 7}, {netip.MustParseAddr("fd00::1"), 8}, {netip.MustParseAddr("::ffff:10.9.0.6"), 9}})
	if cut || len(b) != 2*sfcp.LiveEntrySize || b[0] != 10 || binary.BigEndian.Uint64(b[4:12]) != 7 {
		t.Fatalf("encoded %v cut=%v", b, cut)
	}
	many := make([]Live, sfcp.MaxIngressVPNLive+5)
	for i := range many {
		many[i] = Live{netip.AddrFrom4([4]byte{10, 9, byte(i >> 8), byte(i)}), uint64(i)}
	}
	if b, cut = EncodeLive(many); !cut || len(b) != sfcp.LiveEntrySize*sfcp.MaxIngressVPNLive {
		t.Fatalf("a long list: %d bytes cut=%v", len(b), cut)
	}
	if err := newAnchorForLive().HandleLiveLocal(sfcp.Identity{7}, app, b[:len(b)-1]); err == nil {
		t.Fatal("a list that is not whole entries was taken")
	}
}

func newAnchorForLive() *Anchor { a, _, _, _ := setup(); return a }

// Taken is an answer: a list from an entrance without the permit is an error,
// one from the own node needs none.
func TestHandleLiveAnswers(t *testing.T) {
	a, _, _, _ := setup()
	if err := a.HandleLive(gB, app, liveList(user)); err == nil {
		t.Fatal("a sender that is no entrance was taken")
	}
	if err := a.HandleLive(gA, app, liveList(user)); err != nil {
		t.Fatal(err)
	}
	if err := a.HandleLiveLocal(sfcp.Identity{7}, app, liveList(user)); err != nil {
		t.Fatal(err)
	}
	if e, _ := a.Entrance(app, user); e != gA {
		// the own node's list has the same stamp and does not take it over
		t.Fatalf("entrance = %v", e)
	}
}

// A packet's stamp (old+1) survives the same entrance listing the user again
// at the lower stamp, so another entrance's stale list does not win either.
func TestSameEntranceNeverLowersItsOwnStamp(t *testing.T) {
	a, r, _, _ := setup()
	r.entrance[gB] = true
	a.HandleLive(gA, app, liveAt(5, user))
	a.Handle(gB, sfcp.IngressVPNUp, app, v4(user, cont, 8, 17)) // B holds it at 6
	a.HandleLive(gB, app, liveAt(2, user))                      // B lists it lower
	a.HandleLive(gA, app, liveAt(5, user))                      // A's stale list again
	if e, _ := a.Entrance(app, user); e != gB {
		t.Fatalf("entrance = %v", e)
	}
	a.HandleLive(gA, app, liveAt(7, user)) // a newer handshake on A does take it
	if e, _ := a.Entrance(app, user); e != gA {
		t.Fatalf("entrance = %v", e)
	}
}

// A user that goes G1 -> G2 -> back to G1 while only listening: each move is a
// newer handshake reported by the entrance it arrived at, so the last one holds
// the user, and G2's older list sent again does not take it back.
func TestListeningUserMovingBackAndForthBetweenEntrances(t *testing.T) {
	a, r, _, _ := setup()
	r.entrance[gB] = true
	a.HandleLive(gA, app, liveAt(10, user)) // on G1
	a.HandleLive(gB, app, liveAt(20, user)) // moved to G2
	if e, _ := a.Entrance(app, user); e != gB {
		t.Fatalf("after the move to G2: %v", e)
	}
	a.HandleLive(gA, app, liveAt(30, user)) // back on G1, before G1 released it
	if e, _ := a.Entrance(app, user); e != gA {
		t.Fatalf("after the move back to G1: %v", e)
	}
	a.HandleLive(gB, app, liveAt(20, user)) // G2 lists its old handshake again
	if e, _ := a.Entrance(app, user); e != gA {
		t.Fatalf("a stale list took the user back: %v", e)
	}
	a.HandleLive(gB, app, nil) // and G2 lets go
	if e, ok := a.Entrance(app, user); !ok || e != gA {
		t.Fatal("G2 letting go removed the user from G1")
	}
}

// The log says why the plane did not take a packet, by fixed text; anything
// else keeps the general text.
func TestInjectRefusalsHaveTheirOwnReasons(t *testing.T) {
	if got := injectReasonOf(&InjectRefused{Why: ReasonNoPlane}); got != ReasonNoPlane {
		t.Fatal(got)
	}
	if got := injectReasonOf(errors.New("write: broken pipe 10.9.0.5")); got != ReasonInject {
		t.Fatalf("an unknown error must not put its text in the log: %q", got)
	}
}
