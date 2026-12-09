// SPDX-License-Identifier: Apache-2.0

package recoverycard

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"image/png"
	"strings"
	"testing"
)

func newCard(t *testing.T) Card {
	t.Helper()
	c, err := New(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Valid() {
		t.Fatalf("new card invalid")
	}
	return c
}

func TestNewSpreadsCellsAndSerials(t *testing.T) {
	var counts [256]int
	serials := map[string]bool{}
	for i := 0; i < 512; i++ {
		c := newCard(t)
		if serials[c.Serial] {
			t.Fatalf("serial repeated: %s", c.Serial)
		}
		serials[c.Serial] = true
		for _, v := range c.Values {
			counts[v]++
		}
	}
	// 51200 draws over 256 byte values: each expected 200.
	for v, n := range counts {
		if n < 120 || n > 290 {
			t.Fatalf("value %02X drawn %d times of 51200", v, n)
		}
	}
}

func TestPositionsAreStableAndDistinct(t *testing.T) {
	c := newCard(t)
	q := Positions(c.QuestionKey, "card-1")
	if q != Positions(c.QuestionKey, "card-1") {
		t.Fatal("positions differ between voters")
	}
	seen := map[uint8]bool{}
	for _, cell := range q {
		if cell >= Cells || seen[cell] {
			t.Fatalf("bad question %v", q)
		}
		seen[cell] = true
	}
	if q == Positions(newCard(t).QuestionKey, "card-1") {
		t.Fatal("a new card kept the same question")
	}
	if q == Positions(c.QuestionKey, "card-2") {
		t.Fatal("credential ID did not change the question")
	}
}

func answerOf(c Card, q Question) Answer {
	var a Answer
	for i, cell := range q {
		a[i] = c.Values[cell]
	}
	return a
}

func TestCheck(t *testing.T) {
	c := newCard(t)
	q := Positions(c.QuestionKey, "card-1")
	a := answerOf(c, q)
	typed := strings.ToLower(PrintedSerial(c.Serial))
	if ok, match := c.Check(typed, q, a); !ok || !match {
		t.Fatalf("right answer refused: %v %v", ok, match)
	}
	wrong := a
	wrong[9]++
	if ok, match := c.Check(c.Serial, q, wrong); !ok || match {
		t.Fatalf("wrong cell: %v %v", ok, match)
	}
	other := []byte(c.Serial)
	other[0] = serialAlphabet[(strings.IndexByte(serialAlphabet, other[0])+1)%len(serialAlphabet)]
	if ok, match := c.Check(string(other), q, a); ok || match {
		t.Fatalf("wrong serial counted: %v %v", ok, match)
	}
	if ok, _ := c.Check("", q, a); ok {
		t.Fatal("empty serial counted")
	}
	bad := a
	bad[0] = 100
	if _, match := c.Check(c.Serial, q, bad); match {
		t.Fatal("out-of-range answer matched")
	}
}

func TestLocksAfterMoreThanThreeFailures(t *testing.T) {
	for before, want := range []bool{false, false, false, true} {
		if Locks(uint8(before)) != want {
			t.Fatalf("Locks(%d) = %v", before, !want)
		}
	}
}

func TestSerialForms(t *testing.T) {
	if got := NormalizeSerial("k7q2-9mxa"); got != "K7Q29MXA" {
		t.Fatalf("normalize: %q", got)
	}
	if got := NormalizeSerial("K7Q2 9MXO"); got != "K7Q29MX0" {
		t.Fatalf("O→0: %q", got)
	}
	for _, s := range []string{"", "K7Q2-9MX", "K7Q2-9MXAA", "K7Q2-9MXU"} {
		if NormalizeSerial(s) != "" {
			t.Fatalf("accepted %q", s)
		}
	}
	if PrintedSerial("K7Q29MXA") != "K7Q2-9MXA" || ShortSerial("K7Q29MXA") != "K7Q2" {
		t.Fatal("printed or short serial")
	}
}

func TestSealOpen(t *testing.T) {
	c := newCard(t)
	raw, err := c.Seal()
	if err != nil || len(raw) != MaterialSize {
		t.Fatalf("seal: %v %d", err, len(raw))
	}
	back, err := Open(raw)
	if err != nil || back != c {
		t.Fatalf("open: %v", err)
	}
	raw[0] = 2
	if _, err := Open(raw); err == nil {
		t.Fatal("opened unknown schema")
	}
	if _, err := Open(raw[:10]); err == nil {
		t.Fatal("opened short material")
	}
}

func TestCardNeverPrints(t *testing.T) {
	c := newCard(t)
	if s := fmt.Sprintf("%v %+v %s", c, c, c); strings.Contains(s, c.Serial) {
		t.Fatalf("card printed: %s", s)
	}
	if _, err := c.MarshalJSON(); err == nil {
		t.Fatal("card marshalled")
	}
}

func TestMarkdown(t *testing.T) {
	c := newCard(t)
	md, err := SheetOf(c, "2026-11-30").Markdown()
	if err != nil {
		t.Fatal(err)
	}
	s := string(md)
	if !strings.Contains(s, PrintedSerial(c.Serial)) || strings.Contains(s, "클러스터") {
		t.Fatalf("header: %s", s)
	}
	row3 := "| 3_ |"
	for col := 0; col < 10; col++ {
		row3 += fmt.Sprintf(" %02X |", c.Values[30+col])
	}
	if !strings.Contains(s, row3+"\n") {
		t.Fatalf("row 3 missing: %s", s)
	}
}

func TestPNG(t *testing.T) {
	c := newCard(t)
	raw, err := SheetOf(c, "2026-11-30").PNG()
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != pngWidth || b.Dy() != pngHeight {
		t.Fatalf("size %v", b)
	}
	if _, err := (Sheet{}).PNG(); err == nil {
		t.Fatal("empty sheet rendered")
	}
}

func TestGlyphsAreFiveBySeven(t *testing.T) {
	for r, g := range glyphs {
		for _, line := range g {
			if len(line) != 5 || strings.Trim(line, ".#") != "" {
				t.Fatalf("glyph %q: %q", r, line)
			}
		}
	}
}
