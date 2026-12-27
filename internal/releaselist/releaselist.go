// SPDX-License-Identifier: Apache-2.0

// Package releaselist reads the signed list of a release's binaries,
// sfc-binaries_v<version>_linux_<arch>.json with its .json.sig
// (devel/design/install-packages.md 7). A leader checks the engine files it
// sends to a new VPS against it (devel/design/vps-nodes.md 4).
package releaselist

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// List is one release's binaries for one platform.
type List struct {
	Schema  int    `json:"schema"`  // 1
	Kind    string `json:"kind"`    // "binaries"
	Version string `json:"version"` // release, e.g. 0.1.0
	OS      string `json:"os"`      // linux
	Arch    string `json:"arch"`    // amd64, arm64
	Files   []File `json:"files"`   // by name
}

// File is one executable by file name and sha256 digest.
type File struct {
	Name   string `json:"name"`
	Digest string `json:"digest"` // sha256:<hex>
}

// Digest is name's "sha256:<hex>", empty when the list does not hold it.
func (l List) Digest(name string) string {
	for _, f := range l.Files {
		if f.Name == name {
			return f.Digest
		}
	}
	return ""
}

// Trust checks a release key's signature (clusterapp.Trust).
type Trust interface {
	Verify(message, sig []byte) bool
}

// PublicBase is where published releases keep their assets.
const PublicBase = "https://github.com/jay94ks/seafield/releases/download/"

const (
	maxList         = 64 << 10
	maxSig          = 1 << 10
	downloadTimeout = time.Minute
)

var version = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*)){2,3}$`)

// Name is the list's file name; its signature adds ".sig".
func Name(v, arch string) string { return "sfc-binaries_v" + v + "_linux_" + arch + ".json" }

// Raw is a list's signed bytes and signature file.
type Raw struct{ List, Sig []byte }

// Parse checks raw's signature and that it names exactly version v for arch:
// an old list, though validly signed, is refused.
func Parse(raw Raw, trust Trust, v, arch string) (List, error) {
	sig, err := hex.DecodeString(strings.TrimSpace(string(raw.Sig)))
	if err != nil || !trust.Verify(raw.List, sig) {
		return List{}, errors.New("the release list is not signed by a release key")
	}
	var l List
	d := json.NewDecoder(bytes.NewReader(raw.List))
	d.DisallowUnknownFields()
	if err := d.Decode(&l); err != nil || l.Schema != 1 || l.Kind != "binaries" || l.OS != "linux" {
		return List{}, errors.New("the release list has an unknown form")
	}
	if l.Version != v || l.Arch != arch {
		return List{}, fmt.Errorf("the release list is for %s/%s, not %s/%s", l.Version, l.Arch, v, arch)
	}
	return l, nil
}

// Source says where Load looks, in order: Installed (put there by a
// package), Cache (kept from an earlier download), then Base.
type Source struct {
	Installed, Cache string
	// Base is empty when nothing is downloaded (a development build).
	Base   string
	Client *http.Client
}

// Load reads the list of version v for arch and checks it every time, from
// disk too. A downloaded list is kept in Cache after the check.
func (s Source) Load(ctx context.Context, trust Trust, v, arch string) (List, Raw, error) {
	if !version.MatchString(v) || (arch != "amd64" && arch != "arm64") {
		return List{}, Raw{}, fmt.Errorf("no release list: %s/%s is not a released build", v, arch)
	}
	name := Name(v, arch)
	var bad error
	for _, dir := range []string{s.Installed, s.Cache} {
		if dir == "" {
			continue
		}
		raw, err := read(filepath.Join(dir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		var l List
		if err == nil {
			l, err = Parse(raw, trust, v, arch)
		}
		if err == nil {
			return l, raw, nil
		}
		bad = fmt.Errorf("%s: %w", filepath.Join(dir, name), err)
	}
	if s.Base == "" {
		if bad != nil {
			return List{}, Raw{}, bad
		}
		return List{}, Raw{}, fmt.Errorf("no release list %s on this server", name)
	}
	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	var raw Raw
	var err error
	url := s.Base + "v" + v + "/" + name
	if raw.List, err = s.get(ctx, url, maxList); err == nil {
		raw.Sig, err = s.get(ctx, url+".sig", maxSig)
	}
	if err != nil {
		return List{}, Raw{}, fmt.Errorf("download the release list %s: %w", name, err)
	}
	l, err := Parse(raw, trust, v, arch)
	if err != nil {
		return List{}, Raw{}, err
	}
	// Kept for the next VPS; a failed write only means another download.
	if s.Cache != "" && os.MkdirAll(s.Cache, 0o700) == nil {
		_ = os.WriteFile(filepath.Join(s.Cache, name+".sig"), raw.Sig, 0o600)
		_ = os.WriteFile(filepath.Join(s.Cache, name), raw.List, 0o600)
	}
	return l, raw, nil
}

func (s Source) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	client := s.Client
	if client == nil {
		client = http.DefaultClient
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	return limited(res.Body, limit)
}

func read(path string) (Raw, error) {
	var raw Raw
	for _, f := range []struct {
		path  string
		into  *[]byte
		limit int64
	}{{path, &raw.List, maxList}, {path + ".sig", &raw.Sig, maxSig}} {
		file, err := os.Open(f.path)
		if err != nil {
			return Raw{}, err
		}
		*f.into, err = limited(file, f.limit)
		_ = file.Close()
		if err != nil {
			return Raw{}, err
		}
	}
	return raw, nil
}

func limited(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = errors.New("too large")
	}
	return b, err
}
