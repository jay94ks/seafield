// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"crypto/hkdf"
	"crypto/sha256"
	"net"

	quic "github.com/quic-go/quic-go"
)

const resetKeyLabel = "seafield sfcp stateless reset v1"

// newUnderlay is the QUIC transport of one UDP socket. Its stateless reset key
// is derived from the node's identity, so a node that started again can end the
// connections its earlier process held: a peer that sends on one of them gets a
// reset. A connection that carries nothing but keepalives ends at the idle
// timeout, since those packets are too small to be answered with a reset.
func (t *Transport) newUnderlay(socket net.PacketConn) *quic.Transport {
	underlay := &quic.Transport{Conn: socket, ConnContext: acceptPath}
	derived, err := hkdf.Key(sha256.New, t.self.Private.Seed(), nil, resetKeyLabel, 32)
	if err != nil {
		panic("SFCP stateless reset key: " + err.Error())
	}
	key := quic.StatelessResetKey(derived)
	underlay.StatelessResetKey = &key
	return underlay
}
