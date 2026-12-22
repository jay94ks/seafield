// SPDX-License-Identifier: Apache-2.0

package buildinfo

import "testing"

func TestCompatTableCoversThisLine(t *testing.T) {
	if v, ok := CompatOf(ReleaseLine{Major, Minor}); !ok || v == 0 {
		t.Fatalf("line %d.%d is in no compat row: decide its compat in compat.go", Major, Minor)
	}
	if AppCompatFeature() != AppCompatV2 {
		t.Fatalf("this build announces %v, the table says v%d", AppCompatFeature(), AppCompat())
	}
	if !Own.Has(AppCompatV2) || Own.Has(AppCompatV1) {
		t.Fatal("a build announces exactly its own compat version")
	}
}

// Rows start at v1 and rise by one; each range is ordered, and the next row
// starts on the line after the previous one ends, with no gap or overlap.
func TestCompatTableShape(t *testing.T) {
	if len(compatRows) == 0 || compatRows[0].Version != 1 {
		t.Fatal("the first row is v1")
	}
	for i, r := range compatRows {
		if r.To.less(r.From) {
			t.Fatalf("row v%d: range is reversed", r.Version)
		}
		if i == 0 {
			continue
		}
		p := compatRows[i-1]
		if r.Version != p.Version+1 {
			t.Fatalf("row v%d follows v%d", r.Version, p.Version)
		}
		next := ReleaseLine{p.To.Major, p.To.Minor + 1}
		if r.From != next && r.From != (ReleaseLine{p.To.Major + 1, 0}) {
			t.Fatalf("row v%d starts at %v, after v%d ending at %v", r.Version, r.From, p.Version, p.To)
		}
	}
}

// A line that breaks nothing extends the row's range: both lines read the
// same version and nothing refuses an in-place upgrade between them; the
// next row breaks.
func TestCompatRangeSharedByLines(t *testing.T) {
	saved := compatRows
	defer func() { compatRows = saved }()
	compatRows = append([]struct {
		Version  uint16
		From, To ReleaseLine
	}{}, saved...)
	compatRows[1].To = ReleaseLine{0, 3}
	compatRows = append(compatRows, struct {
		Version  uint16
		From, To ReleaseLine
	}{3, ReleaseLine{0, 4}, ReleaseLine{0, 8}})
	two, ok2 := CompatOf(ReleaseLine{0, 2})
	three, ok3 := CompatOf(ReleaseLine{0, 3})
	four, ok4 := CompatOf(ReleaseLine{0, 4})
	if !ok2 || !ok3 || !ok4 || two != 2 || three != 2 || four != 3 {
		t.Fatal("range lookup", two, three, four)
	}
	if CompatBreaks(two, three) || !CompatBreaks(three, four) || !CompatBreaks(1, two) {
		t.Fatal("compat breaks are decided by the version only")
	}
	if _, ok := CompatOf(ReleaseLine{0, 9}); ok {
		t.Fatal("a line past the last row has a version")
	}
	if _, ok := CompatOf(ReleaseLine{0, 0}); ok {
		t.Fatal("a line before the first row has a version")
	}
}
