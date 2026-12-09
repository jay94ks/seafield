// SPDX-License-Identifier: Apache-2.0

package recoverycard

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
)

// Sheet is what a downloaded card shows: the serial, the issue date and the
// secret cells. Neither the username nor the cluster name is on it, so a
// found card does not say whose or which cluster's it is (Jay 2026-11-30).
type Sheet struct {
	Serial string
	Issued string // YYYY-MM-DD in the viewer's zone
	Values [Cells]byte
}

// SheetOf builds the printable sheet of a card.
func SheetOf(c Card, issued string) Sheet {
	return Sheet{Serial: c.Serial, Issued: issued, Values: c.Values}
}

// Destroy clears the cells.
func (s *Sheet) Destroy() {
	if s != nil {
		clear(s.Values[:])
		s.Serial = ""
	}
}

func (s Sheet) valid() bool {
	return ValidSerial(s.Serial)
}

// Markdown renders the card as a Markdown file.
func (s Sheet) Markdown() ([]byte, error) {
	if !s.valid() {
		return nil, ErrInvalid
	}
	var b bytes.Buffer
	b.WriteString("# Seafield Cluster 복구 카드\n\n")
	fmt.Fprintf(&b, "일련번호: %s · 발급: %s\n\n", PrintedSerial(s.Serial), mdText(s.Issued))
	b.WriteString("|    |")
	for col := 0; col < 10; col++ {
		fmt.Fprintf(&b, " %d  |", col)
	}
	b.WriteString("\n|----|")
	for col := 0; col < 10; col++ {
		b.WriteString("----|")
	}
	b.WriteString("\n")
	for row := 0; row < 10; row++ {
		fmt.Fprintf(&b, "| %d_ |", row)
		for col := 0; col < 10; col++ {
			fmt.Fprintf(&b, " %02X |", s.Values[row*10+col])
		}
		b.WriteString("\n")
	}
	b.WriteString("\n칸 번호 = 행 + 열 (예: 37번 칸 = 3_ 행의 7 열)\n\n")
	b.WriteString("이 카드는 로그인 수단을 모두 잃었을 때 한 번 쓰는 복구 수단입니다. 비밀번호처럼 보관하고, 복구에 쓰면 새 카드가 발급되어 이 카드는 쓸 수 없게 됩니다.\n")
	return b.Bytes(), nil
}

func mdText(s string) string {
	r := strings.NewReplacer("|", "\\|", "\n", " ", "\r", " ", "*", "\\*", "_", "\\_", "`", "\\`", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}

// PNG layout, in pixels at 1x. The card is A6 landscape (148×105 mm).
const (
	pngWidth  = 1480
	pngHeight = 1050
	pngMargin = 60
	cellW     = 120
	cellH     = 68
	gridX     = pngMargin + 100
	gridY     = 270
)

var (
	ink   = color.Gray{Y: 0}
	faint = color.Gray{Y: 140}
	rule  = color.Gray{Y: 190}
	paper = color.Gray{Y: 255}
)

// PNG renders the card as a black-and-white image that still reads when
// printed: small light cell numbers, large dark values.
func (s Sheet) PNG() ([]byte, error) {
	if !s.valid() {
		return nil, ErrInvalid
	}
	img := image.NewGray(image.Rect(0, 0, pngWidth, pngHeight))
	fill(img, img.Rect, paper)
	text(img, pngMargin, pngMargin, 6, ink, "SEAFIELD CLUSTER RECOVERY CARD")
	text(img, pngMargin, pngMargin+90, 4, ink, "SERIAL "+PrintedSerial(s.Serial)+"   ISSUED "+asciiLine(s.Issued, 10))
	for col := 0; col < 10; col++ {
		text(img, gridX+col*cellW+cellW/2-10, gridY-40, 4, faint, fmt.Sprint(col))
	}
	for row := 0; row < 10; row++ {
		y := gridY + row*cellH
		text(img, pngMargin+20, y+cellH/2-14, 4, faint, fmt.Sprintf("%d_", row))
		for col := 0; col < 10; col++ {
			x := gridX + col*cellW
			text(img, x+cellW/2-35, y+cellH/2-21, 6, ink, fmt.Sprintf("%02X", s.Values[row*10+col]))
		}
	}
	for i := 0; i <= 10; i++ {
		fill(img, image.Rect(gridX, gridY+i*cellH-1, gridX+10*cellW, gridY+i*cellH+1), rule)
		fill(img, image.Rect(gridX+i*cellW-1, gridY, gridX+i*cellW+1, gridY+10*cellH), rule)
	}
	text(img, pngMargin, pngHeight-pngMargin-21, 3, faint, "CELL = ROW + COLUMN   EXAMPLE: CELL 37 = ROW 3_ COLUMN 7")
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// asciiLine keeps what the built-in font can draw.
func asciiLine(s string, max int) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if b.Len() == max {
			break
		}
		if _, ok := glyphs[r]; ok {
			b.WriteRune(r)
		} else {
			b.WriteRune('?')
		}
	}
	return b.String()
}

func fill(img *image.Gray, r image.Rectangle, c color.Gray) {
	r = r.Intersect(img.Rect)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			img.SetGray(x, y, c)
		}
	}
}

// text draws s with the 5×7 font at scale pixels per dot.
func text(img *image.Gray, x, y, scale int, c color.Gray, s string) {
	for _, r := range s {
		g, ok := glyphs[r]
		if !ok {
			g = glyphs['?']
		}
		for gy, line := range g {
			for gx, dot := range line {
				if dot == '#' {
					fill(img, image.Rect(x+gx*scale, y+gy*scale, x+(gx+1)*scale, y+(gy+1)*scale), c)
				}
			}
		}
		x += 6 * scale
	}
}

var glyphs = map[rune][7]string{
	' ': {".....", ".....", ".....", ".....", ".....", ".....", "....."},
	'0': {".###.", "#...#", "#..##", "#.#.#", "##..#", "#...#", ".###."},
	'1': {"..#..", ".##..", "..#..", "..#..", "..#..", "..#..", ".###."},
	'2': {".###.", "#...#", "....#", "...#.", "..#..", ".#...", "#####"},
	'3': {"####.", "....#", "....#", ".###.", "....#", "....#", "####."},
	'4': {"...#.", "..##.", ".#.#.", "#..#.", "#####", "...#.", "...#."},
	'5': {"#####", "#....", "####.", "....#", "....#", "#...#", ".###."},
	'6': {"..##.", ".#...", "#....", "####.", "#...#", "#...#", ".###."},
	'7': {"#####", "....#", "...#.", "..#..", ".#...", ".#...", ".#..."},
	'8': {".###.", "#...#", "#...#", ".###.", "#...#", "#...#", ".###."},
	'9': {".###.", "#...#", "#...#", ".####", "....#", "...#.", ".##.."},
	'A': {".###.", "#...#", "#...#", "#####", "#...#", "#...#", "#...#"},
	'B': {"####.", "#...#", "#...#", "####.", "#...#", "#...#", "####."},
	'C': {".###.", "#...#", "#....", "#....", "#....", "#...#", ".###."},
	'D': {"####.", "#...#", "#...#", "#...#", "#...#", "#...#", "####."},
	'E': {"#####", "#....", "#....", "####.", "#....", "#....", "#####"},
	'F': {"#####", "#....", "#....", "####.", "#....", "#....", "#...."},
	'G': {".###.", "#...#", "#....", "#.###", "#...#", "#...#", ".####"},
	'H': {"#...#", "#...#", "#...#", "#####", "#...#", "#...#", "#...#"},
	'I': {".###.", "..#..", "..#..", "..#..", "..#..", "..#..", ".###."},
	'J': {"..###", "...#.", "...#.", "...#.", "...#.", "#..#.", ".##.."},
	'K': {"#...#", "#..#.", "#.#..", "##...", "#.#..", "#..#.", "#...#"},
	'L': {"#....", "#....", "#....", "#....", "#....", "#....", "#####"},
	'M': {"#...#", "##.##", "#.#.#", "#.#.#", "#...#", "#...#", "#...#"},
	'N': {"#...#", "#...#", "##..#", "#.#.#", "#..##", "#...#", "#...#"},
	'O': {".###.", "#...#", "#...#", "#...#", "#...#", "#...#", ".###."},
	'P': {"####.", "#...#", "#...#", "####.", "#....", "#....", "#...."},
	'Q': {".###.", "#...#", "#...#", "#...#", "#.#.#", "#..#.", ".##.#"},
	'R': {"####.", "#...#", "#...#", "####.", "#.#..", "#..#.", "#...#"},
	'S': {".####", "#....", "#....", ".###.", "....#", "....#", "####."},
	'T': {"#####", "..#..", "..#..", "..#..", "..#..", "..#..", "..#.."},
	'U': {"#...#", "#...#", "#...#", "#...#", "#...#", "#...#", ".###."},
	'V': {"#...#", "#...#", "#...#", "#...#", "#...#", ".#.#.", "..#.."},
	'W': {"#...#", "#...#", "#...#", "#.#.#", "#.#.#", "#.#.#", ".#.#."},
	'X': {"#...#", "#...#", ".#.#.", "..#..", ".#.#.", "#...#", "#...#"},
	'Y': {"#...#", "#...#", ".#.#.", "..#..", "..#..", "..#..", "..#.."},
	'Z': {"#####", "....#", "...#.", "..#..", ".#...", "#....", "#####"},
	'-': {".....", ".....", ".....", "#####", ".....", ".....", "....."},
	'_': {".....", ".....", ".....", ".....", ".....", ".....", "#####"},
	'.': {".....", ".....", ".....", ".....", ".....", ".##..", ".##.."},
	':': {".....", ".##..", ".##..", ".....", ".##..", ".##..", "....."},
	'=': {".....", ".....", "#####", ".....", "#####", ".....", "....."},
	'+': {".....", "..#..", "..#..", "#####", "..#..", "..#..", "....."},
	'/': {"....#", "....#", "...#.", "..#..", ".#...", "#....", "#...."},
	'?': {".###.", "#...#", "....#", "...#.", "..#..", ".....", "..#.."},
}
