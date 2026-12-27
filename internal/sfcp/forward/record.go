// SPDX-License-Identifier: Apache-2.0

// Package forward carries many application connections between two nodes over
// a few long-lived byte streams: one for control records and the others for
// data, in an ordinary and a realtime pool.
//
// Every connection has its own allowance in each direction, so a connection
// whose reader stops never holds back the others on the same stream: a
// receiver allows only what it has room for, and each stream's read loop only
// moves bytes into that room. A data record names its connection and its
// position, so records of one connection may arrive on different streams in
// any order.
package forward

import (
	"encoding/binary"
	"errors"
	"io"
)

// Class is what a stream carries.
type Class uint8

const (
	// Control carries every record that is not data.
	Control Class = iota + 1
	// Ordinary carries the data of request and response connections.
	Ordinary
	// Realtime carries the data of connections that stay open and may wait.
	Realtime
)

// A record is kind(1) connection(8) length(4) payload.
const (
	recordOpen   uint8 = iota + 1 // window(4) request
	recordAnswer                  // accepted(1) window(4) reply
	recordCredit                  // position(8): the peer may send up to here
	recordData                    // position(8) bytes
	recordEnd                     // position(8): this direction ends here
	recordStop                    // the sender will read no more
	recordReset                   // reason: the connection is gone
	recordMove                    // class(1): send the rest on this pool
	recordAck                     // position(8): received up to here
	recordResume                  // last(1) entries: where connections stand
)

const (
	headerBytes = 13
	// maxChunk bounds the data of one record, so connections sharing a stream
	// take turns.
	maxChunk = 16 << 10
	// sharedChunk is the most while other connections send on the stream.
	sharedChunk = 4 << 10
	// shortConn is how much a connection sends before it queues as bulk.
	shortConn = 64 << 10
	// MaxBody bounds the request and the reply of Open.
	MaxBody   = 4 << 10
	maxReason = 256
)

var errRecord = errors.New("forward: malformed record")

type record struct {
	kind    uint8
	id      uint64
	payload []byte
}

// encode lays out one record; head is copied before body.
func encode(kind uint8, id uint64, head, body []byte) []byte {
	b := make([]byte, headerBytes, headerBytes+len(head)+len(body))
	b[0] = kind
	binary.BigEndian.PutUint64(b[1:], id)
	binary.BigEndian.PutUint32(b[9:], uint32(len(head)+len(body)))
	return append(append(b, head...), body...)
}

// payloadBounds is the shortest and longest payload of each kind.
func payloadBounds(kind uint8) (int, int) {
	switch kind {
	case recordOpen:
		return 4, 4 + MaxBody
	case recordAnswer:
		return 5, 5 + MaxBody
	case recordCredit, recordEnd, recordAck:
		return 8, 8
	case recordData:
		return 9, 8 + maxChunk
	case recordStop:
		return 0, 0
	case recordReset:
		return 0, maxReason
	case recordMove:
		return 1, 1
	case recordResume:
		return 1, 1 + resumePerRecord*resumeEntry
	}
	return 1, 0 // unknown: nothing fits
}

func readRecord(r io.Reader, header []byte) (record, error) {
	if _, err := io.ReadFull(r, header[:headerBytes]); err != nil {
		return record{}, err
	}
	out := record{kind: header[0], id: binary.BigEndian.Uint64(header[1:])}
	n := int(binary.BigEndian.Uint32(header[9:]))
	low, high := payloadBounds(out.kind)
	if n < low || n > high {
		return record{}, errRecord
	}
	out.payload = make([]byte, n)
	_, err := io.ReadFull(r, out.payload)
	return out, err
}

func position(p uint64) []byte { return binary.BigEndian.AppendUint64(nil, p) }
