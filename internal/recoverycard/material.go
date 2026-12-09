// SPDX-License-Identifier: Apache-2.0

package recoverycard

import "bytes"

// MaterialSize is the length of Seal's output: schema, serial, cells, key.
const MaterialSize = 1 + SerialLength + Cells + 32

// Seal is the byte form the builtin credential store seals. It is not a
// public format: only the store and Open read it.
func (c Card) Seal() ([]byte, error) {
	if !c.Valid() {
		return nil, ErrInvalid
	}
	out := make([]byte, 0, MaterialSize)
	out = append(out, 1)
	out = append(out, c.Serial...)
	out = append(out, c.Values[:]...)
	out = append(out, c.QuestionKey[:]...)
	return out, nil
}

// Open reads Seal's output back. It keeps no reference to raw.
func Open(raw []byte) (Card, error) {
	if len(raw) != MaterialSize || raw[0] != 1 {
		return Card{}, ErrInvalid
	}
	var c Card
	c.Serial = string(bytes.Clone(raw[1 : 1+SerialLength]))
	copy(c.Values[:], raw[1+SerialLength:1+SerialLength+Cells])
	copy(c.QuestionKey[:], raw[1+SerialLength+Cells:])
	if !c.Valid() {
		c.Destroy()
		return Card{}, ErrInvalid
	}
	return c, nil
}
