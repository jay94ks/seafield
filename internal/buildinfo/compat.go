// SPDX-License-Identifier: Apache-2.0

package buildinfo

// ReleaseLine is a release line: major.minor. Builds inside a line (0.2.x.y) belong
// to it.
type ReleaseLine struct{ Major, Minor int }

func (l ReleaseLine) less(o ReleaseLine) bool {
	return l.Major < o.Major || l.Major == o.Major && l.Minor < o.Minor
}

// compatRows is keyed by the version of the app group's compat feature set
// (SetAppCompat). Each row holds the inclusive range of release lines that
// store and speak that version. Version n+1 breaks compatibility with
// version n; a new line that breaks nothing raises the upper bound of the
// last row in the change that moves Minor, and one that breaks adds a row.
// Rows are contiguous and do not overlap (TestCompatTableShape), and the
// build's own line must be inside one (TestCompatTableCoversThisLine), so a
// minor bump cannot ship without a decision here. Everything that asks
// whether two builds or a build and a state are compatible reads this table
// and compares the versions, never the lines (Jay 2026-12-22):
//
//	v1 = {0.1 ~ 0.1}   the whole apps book in one object
//	v2 = {0.2 ~ 0.2}   a small apps root and one object per app
var compatRows = []struct {
	Version  uint16
	From, To ReleaseLine
}{
	{1, ReleaseLine{0, 1}, ReleaseLine{0, 1}},
	{2, ReleaseLine{0, 2}, ReleaseLine{0, 2}},
}

// CompatOf is the app/compat version of a release line, or false for a line
// no row holds.
func CompatOf(l ReleaseLine) (uint16, bool) {
	for _, r := range compatRows {
		if !l.less(r.From) && !r.To.less(l) {
			return r.Version, true
		}
	}
	return 0, false
}

// AppCompat is the app/compat version of this build. A build whose line is in
// no row is a mistake the tests catch.
func AppCompat() uint16 {
	v, _ := CompatOf(ReleaseLine{Major, Minor})
	return v
}

// AppCompatFeature is this build's announced app/compat feature.
func AppCompatFeature() Feature { return Feature{GroupApp, SetAppCompat, AppCompat(), ""} }

// CompatBreaks reports whether a state or node of compat version from cannot
// be used by a build of version to.
func CompatBreaks(from, to uint16) bool { return from != to }

// CompatOfVersion is the app/compat version of a build version string
// ("0.1.0-dev", "0.2.0", "0.1.2.45"), or false when it names no known line.
func CompatOfVersion(version string) (uint16, bool) {
	var l ReleaseLine
	rest := version
	for i, dst := range []*int{&l.Major, &l.Minor} {
		n, end := 0, 0
		for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' && end < 6 {
			n = n*10 + int(rest[end]-'0')
			end++
		}
		if end == 0 || i == 0 && (end >= len(rest) || rest[end] != '.') {
			return 0, false
		}
		*dst = n
		if i == 0 {
			rest = rest[end+1:]
		}
	}
	return CompatOf(l)
}

// AppCompat is the app/compat version a feature set announces; a set without
// the feature (a 0.1.x build, which predates it) is v1.
func (s Features) AppCompat() uint16 {
	if v := s.Best(GroupApp, SetAppCompat); v != 0 {
		return v
	}
	return 1
}
