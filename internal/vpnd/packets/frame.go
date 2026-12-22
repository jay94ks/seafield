// SPDX-License-Identifier: Apache-2.0

package packets

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// ReadFrame reads one frame into buf and returns the packet (a slice of buf).
// A zero length or a frame larger than buf is an error: the stream cannot be
// resynchronised after it.
func ReadFrame(r io.Reader, buf []byte) ([]byte, error) {
	var head [2]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint16(head[:]))
	if n == 0 {
		return nil, errors.New("packets: empty frame")
	}
	if n > len(buf) {
		return nil, fmt.Errorf("packets: a frame of %d bytes does not fit the buffer", n)
	}
	if _, err := io.ReadFull(r, buf[:n]); err != nil {
		return nil, err
	}
	return buf[:n], nil
}

// WriteFrame writes one packet as one frame, in one Write.
func WriteFrame(w io.Writer, p []byte) error {
	if len(p) == 0 {
		return errors.New("packets: empty packet")
	}
	if len(p) > MaxPacket {
		return ErrTooBig
	}
	b := make([]byte, 2+len(p))
	binary.BigEndian.PutUint16(b, uint16(len(p)))
	copy(b[2:], p)
	_, err := w.Write(b)
	return err
}
