// SPDX-License-Identifier: Apache-2.0

// Package recoverycard is the account recovery card: one hundred two-digit
// cells and a printed serial, made once, shown once, and later checked by
// asking ten fixed cells. It holds no catalog policy; access and the
// credential store decide who may use a card and what a match grants.
package recoverycard

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	// Cells is the number of cells on a card, numbered 00–99.
	Cells = 100
	// Asked is how many cells one recovery asks.
	Asked = 10
	// SerialLength is the printed serial without its separator.
	SerialLength = 8
	// MaxFailures is how many wrong answers a card survives; the next one
	// locks it for good.
	MaxFailures = 3
)

// serialAlphabet is Crockford base32: no I, L, O or U, so a printed serial
// reads back without confusion.
const serialAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var ErrInvalid = errors.New("invalid recovery card")

// Card is the secret part of a recovery card. It is sealed in the builtin
// credential store and never logged; Format and MarshalJSON refuse to show it.
type Card struct {
	Serial      string
	Values      [Cells]byte
	QuestionKey [32]byte
}

func (Card) MarshalJSON() ([]byte, error) { return nil, ErrInvalid }
func (Card) Format(s fmt.State, _ rune) {
	_, _ = io.WriteString(s, "[redacted recovery card]")
}

// Destroy clears the secret bytes.
func (c *Card) Destroy() {
	if c != nil {
		clear(c.Values[:])
		clear(c.QuestionKey[:])
		c.Serial = ""
	}
}

// New makes a card from random. Pass crypto/rand.Reader outside tests.
func New(random io.Reader) (Card, error) {
	var c Card
	if _, err := io.ReadFull(random, c.QuestionKey[:]); err != nil {
		return Card{}, err
	}
	serial := make([]byte, SerialLength)
	if err := uniform(random, serial, byte(len(serialAlphabet))); err != nil {
		return Card{}, err
	}
	for i, v := range serial {
		serial[i] = serialAlphabet[v]
	}
	c.Serial = string(serial)
	// Each cell holds one random byte, printed 00–FF (Jay 2026-11-30).
	if _, err := io.ReadFull(random, c.Values[:]); err != nil {
		return Card{}, err
	}
	return c, nil
}

// uniform fills out with values in [0, n) without modulo bias.
func uniform(random io.Reader, out []byte, n byte) error {
	limit := byte(256 / int(n) * int(n) % 256)
	buf := make([]byte, 64)
	for i := 0; i < len(out); {
		if _, err := io.ReadFull(random, buf); err != nil {
			return err
		}
		for _, b := range buf {
			if limit != 0 && b >= limit {
				continue
			}
			out[i] = b % n
			if i++; i == len(out) {
				break
			}
		}
	}
	return nil
}

// Valid checks the shape of a card.
func (c Card) Valid() bool {
	return ValidSerial(c.Serial) && c.QuestionKey != ([32]byte{})
}

// ValidSerial reports whether s is a canonical serial (eight characters,
// upper case, no separator).
func ValidSerial(s string) bool {
	if len(s) != SerialLength {
		return false
	}
	for _, r := range s {
		if !strings.ContainsRune(serialAlphabet, r) {
			return false
		}
	}
	return true
}

// NormalizeSerial turns what a person typed ("k7q2-9mxa", "K7Q2 9MXA") into
// the canonical serial, or "" if it cannot be one. It maps the letters
// Crockford base32 reads as digits (O→0, I and L→1).
func NormalizeSerial(typed string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(typed) {
		switch r {
		case '-', ' ':
			continue
		case 'O':
			r = '0'
		case 'I', 'L':
			r = '1'
		}
		b.WriteRune(r)
	}
	if s := b.String(); ValidSerial(s) {
		return s
	}
	return ""
}

// PrintedSerial is the serial as the card shows it: "K7Q2-9MXA".
func PrintedSerial(serial string) string {
	if !ValidSerial(serial) {
		return ""
	}
	return serial[:4] + "-" + serial[4:]
}

// ShortSerial is what logs, alerts and listings show: the first four
// characters. The whole serial is typed during recovery, so it stays off
// every record other than the card itself.
func ShortSerial(serial string) string {
	if !ValidSerial(serial) {
		return ""
	}
	return serial[:4]
}

// Question is the ten cells one recovery asks, in asking order.
type Question [Asked]uint8

// Positions derives the asked cells from the card's question key and the
// card credential ID. Every voter derives the same cells without a Raft
// write, and they stay the same for the life of the card (a locked card is
// replaced, never unlocked), so asking again cannot fish for cells someone
// already saw.
func Positions(key [32]byte, credential string) Question {
	var q Question
	var seen [Cells]bool
	mac := hmac.New(sha256.New, key[:])
	for counter, n := uint32(0), 0; n < Asked; counter++ {
		mac.Reset()
		mac.Write([]byte("sfc-recovery-card-question-1\x00"))
		mac.Write([]byte(credential))
		var tail [4]byte
		binary.BigEndian.PutUint32(tail[:], counter)
		mac.Write(tail[:])
		for _, b := range mac.Sum(nil) {
			if b >= 200 { // 200 = 2×100, keeps cells uniform
				continue
			}
			cell := b % Cells
			if seen[cell] {
				continue
			}
			seen[cell] = true
			q[n] = cell
			if n++; n == Asked {
				break
			}
		}
	}
	return q
}

// Answer is what a person read off the card for each asked cell (a byte,
// printed as two hex digits), in the question's order.
type Answer [Asked]uint8

// Check compares a typed serial and answer with the card in constant time
// for a fixed question. serialOK alone decides whether the attempt counts:
// a wrong serial is no attempt on this card and writes nothing.
func (c Card) Check(serial string, q Question, a Answer) (serialOK, match bool) {
	serialOK = subtle.ConstantTimeCompare([]byte(NormalizeSerial(serial)), []byte(c.Serial)) == 1 && c.Serial != ""
	diff := byte(0)
	for i, cell := range q {
		if cell >= Cells {
			diff = 1
			continue
		}
		diff |= c.Values[cell] ^ a[i]
	}
	return serialOK, serialOK && diff == 0
}

// Locks reports whether a wrong answer with this many earlier failures locks
// the card: more than MaxFailures wrong answers lock it for good.
func Locks(failuresBefore uint8) bool { return failuresBefore >= MaxFailures }
