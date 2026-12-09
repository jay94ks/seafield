// SPDX-License-Identifier: Apache-2.0

// Command clusterapp-bundle makes release keys and signs cluster app image
// bundles (devel/design/cluster-apps.md 3.3).
//
//	go run ./tools/clusterapp-bundle keygen -out release.key
//	go run ./tools/clusterapp-bundle sign -key release.key -app web -version 0.9.1 -bundle dist/images/sfc-web
//	go run ./tools/clusterapp-bundle verify -pub release.pub -app web -bundle dist/images/sfc-web
//	go run ./tools/clusterapp-bundle verify -builtin -app web -bundle dist/images/sfc-web
//	go run ./tools/clusterapp-bundle sign-file -key-env SFC_RELEASE_KEY -file dist/SHA256SUMS
//	go run ./tools/clusterapp-bundle verify-file -builtin -file dist/SHA256SUMS
//	go run ./tools/clusterapp-bundle binaries -version 0.1.0 -arch amd64 -dir dist/pkg-amd64/bin -out dist/sfc-binaries_v0.1.0_linux_amd64.json
//	go run ./tools/clusterapp-bundle verify-binaries -builtin -manifest sfc-binaries_v0.1.0_linux_amd64.json -dir /usr/lib/sfc/bin,/usr/bin
//
// keygen writes the private key (hex Ed25519 seed, mode 0600) to -out and
// its public key to -out with .pub in place of .key. The public key goes into
// sfcd's built-in release keys, or onto a node as /etc/sfc/release-keys/*.pub.
// sign reads the key from -key, or from the environment variable that
// -key-env names (the release workflow's secret). verify -builtin checks
// against the keys built into sfcd, so a release signed with a key sfcd does
// not trust fails before it is published.
// sign writes sfc-release.json and sfc-release.sig into an OCI layout
// directory that holds exactly one image manifest.
// sign-file signs any file (the release's SHA256SUMS) with the same key and
// writes the hex Ed25519 signature of its exact bytes to <file>.sig, the
// format of sfc-release.sig (devel/design/install-packages.md 7).
// binaries writes the binary manifest: the sha256 digest of every file in
// -dir (sfcd, sfcli, sfed and the engine's containerd, shim, runc and init),
// for the release that sign-file then signs. verify-binaries checks that
// manifest's signature and that each binary it names, looked up in the -dir
// list, has its digest (devel/design/install-packages.md 7).
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/jay94ks/seafield/internal/clusterapp"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: clusterapp-bundle keygen|sign|verify|sign-file|verify-file|binaries|verify-binaries [flags]")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "keygen":
		err = keygen(os.Args[2:])
	case "sign":
		err = sign(os.Args[2:])
	case "verify":
		err = verify(os.Args[2:])
	case "sign-file":
		err = signFile(os.Args[2:])
	case "verify-file":
		err = verifyFile(os.Args[2:])
	case "binaries":
		err = binaries(os.Args[2:])
	case "verify-binaries":
		err = verifyBinaries(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "clusterapp-bundle:", err)
		os.Exit(1)
	}
}

func keygen(args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ExitOnError)
	out := fs.String("out", "", "private key file to create (*.key)")
	_ = fs.Parse(args)
	if !strings.HasSuffix(*out, ".key") {
		return errors.New("-out must name a new *.key file")
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err = f.WriteString(hex.EncodeToString(key.Seed()) + "\n"); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	pubFile := strings.TrimSuffix(*out, ".key") + ".pub"
	if err = os.WriteFile(pubFile, []byte(hex.EncodeToString(pub)+"\n"), 0644); err != nil {
		return err
	}
	fmt.Println(hex.EncodeToString(pub))
	return nil
}

func sign(args []string) error {
	fs := flag.NewFlagSet("sign", flag.ExitOnError)
	keyFile := fs.String("key", "", "private key file from keygen")
	keyEnv := fs.String("key-env", "", "environment variable holding the private key instead of -key")
	app := fs.String("app", "", "cluster app image name (web)")
	version := fs.String("version", "", "release version (0.9.1)")
	bundle := fs.String("bundle", "", "OCI layout directory of the image")
	_ = fs.Parse(args)
	image, ok := clusterapp.Lookup(*app)
	if !ok {
		return fmt.Errorf("unknown cluster app image %q", *app)
	}
	seed, err := readSeed(*keyFile, *keyEnv)
	if err != nil {
		return err
	}
	p, err := layout.FromPath(*bundle)
	if err != nil {
		return err
	}
	index, err := p.ImageIndex()
	if err != nil {
		return err
	}
	m, err := index.IndexManifest()
	if err != nil {
		return err
	}
	if len(m.Manifests) != 1 || !m.Manifests[0].MediaType.IsImage() {
		return errors.New("-bundle must hold exactly one image manifest (one platform)")
	}
	r := clusterapp.Release{Schema: 1, App: image.Name, Repository: image.Repository, Version: *version, Digest: m.Manifests[0].Digest.String()}
	if err = clusterapp.SignRelease(*bundle, r, ed25519.NewKeyFromSeed(seed)); err != nil {
		return err
	}
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	if _, err = clusterapp.Open(filepath.Dir(*bundle), withLayout(image, *bundle), clusterapp.TrustKeys(pub)); err != nil {
		return fmt.Errorf("signed bundle does not verify: %w", err)
	}
	fmt.Println(r.Digest)
	return nil
}

func verify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	pubFile := fs.String("pub", "", "public key file (*.pub)")
	builtin := fs.Bool("builtin", false, "verify against sfcd's built-in release keys instead of -pub")
	app := fs.String("app", "", "cluster app image name (web)")
	bundle := fs.String("bundle", "", "OCI layout directory of the image")
	_ = fs.Parse(args)
	image, ok := clusterapp.Lookup(*app)
	if !ok {
		return fmt.Errorf("unknown cluster app image %q", *app)
	}
	trust, err := readTrust(*pubFile, *builtin)
	if err != nil {
		return err
	}
	got, err := clusterapp.Open(filepath.Dir(*bundle), withLayout(image, *bundle), trust)
	if err != nil {
		return err
	}
	fmt.Println(got.Release.Version, got.Release.Digest)
	return nil
}

// withLayout points image at bundle, whatever its directory is named.
func withLayout(image clusterapp.Image, bundle string) clusterapp.Image {
	image.Layout = filepath.Base(filepath.Clean(bundle))
	return image
}

// signFile writes <file>.sig: the hex Ed25519 signature of file's bytes.
func signFile(args []string) error {
	fs := flag.NewFlagSet("sign-file", flag.ExitOnError)
	keyFile := fs.String("key", "", "private key file from keygen")
	keyEnv := fs.String("key-env", "", "environment variable holding the private key instead of -key")
	file := fs.String("file", "", "file to sign (SHA256SUMS)")
	_ = fs.Parse(args)
	seed, err := readSeed(*keyFile, *keyEnv)
	if err != nil {
		return err
	}
	message, err := os.ReadFile(*file)
	if err != nil {
		return err
	}
	key := ed25519.NewKeyFromSeed(seed)
	sig := ed25519.Sign(key, message)
	if !ed25519.Verify(key.Public().(ed25519.PublicKey), message, sig) {
		return errors.New("signature does not verify")
	}
	return os.WriteFile(*file+".sig", []byte(hex.EncodeToString(sig)+"\n"), 0644)
}

// verifyFile checks <file>.sig against -pub or the built-in release keys.
func verifyFile(args []string) error {
	fs := flag.NewFlagSet("verify-file", flag.ExitOnError)
	pubFile := fs.String("pub", "", "public key file (*.pub)")
	builtin := fs.Bool("builtin", false, "verify against sfcd's built-in release keys instead of -pub")
	file := fs.String("file", "", "signed file (SHA256SUMS); the signature is <file>.sig")
	_ = fs.Parse(args)
	trust, err := readTrust(*pubFile, *builtin)
	if err != nil {
		return err
	}
	if _, err = readSigned(*file, trust); err != nil {
		return err
	}
	fmt.Println("OK", *file)
	return nil
}

// readSigned returns file's bytes once <file>.sig verifies against trust.
func readSigned(file string, trust clusterapp.Trust) ([]byte, error) {
	message, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	text, err := os.ReadFile(file + ".sig")
	if err != nil {
		return nil, err
	}
	sig, err := hex.DecodeString(strings.TrimSpace(string(text)))
	if err != nil || len(sig) != ed25519.SignatureSize || !trust.Verify(message, sig) {
		return nil, fmt.Errorf("%s.sig is not a signature of %s by a trusted key", file, file)
	}
	return message, nil
}

// Binaries is the binary manifest of one release for one platform: the
// digest of every executable the packages install. The release key signs
// its exact bytes like SHA256SUMS (sign-file), so the binaries on a node can
// be checked against the release without the package files.
type Binaries struct {
	Schema  int      `json:"schema"`  // 1
	Kind    string   `json:"kind"`    // "binaries"
	Version string   `json:"version"` // release, e.g. 0.1.0
	OS      string   `json:"os"`      // linux
	Arch    string   `json:"arch"`    // amd64, arm64
	Files   []Binary `json:"files"`   // by name
}

// Binary is one executable by file name and sha256 digest.
type Binary struct {
	Name   string `json:"name"`
	Digest string `json:"digest"` // sha256:<hex>
}

func binaries(args []string) error {
	fs := flag.NewFlagSet("binaries", flag.ExitOnError)
	version := fs.String("version", "", "release version (0.1.0)")
	arch := fs.String("arch", "", "GOARCH of the binaries (amd64, arm64)")
	dir := fs.String("dir", "", "directory of the binaries (make packages' dist/pkg-<arch>/bin)")
	out := fs.String("out", "", "manifest file to write")
	_ = fs.Parse(args)
	if *version == "" || *arch == "" || *dir == "" || *out == "" {
		return errors.New("give -version, -arch, -dir and -out")
	}
	entries, err := os.ReadDir(*dir)
	if err != nil {
		return err
	}
	m := Binaries{Schema: 1, Kind: "binaries", Version: strings.TrimPrefix(*version, "v"), OS: "linux", Arch: *arch}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			return fmt.Errorf("%s: not a regular file", filepath.Join(*dir, e.Name()))
		}
		d, err := fileDigest(filepath.Join(*dir, e.Name()))
		if err != nil {
			return err
		}
		m.Files = append(m.Files, Binary{Name: e.Name(), Digest: d})
	}
	if len(m.Files) == 0 {
		return fmt.Errorf("%s holds no binaries", *dir)
	}
	sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].Name < m.Files[j].Name })
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(*out, append(b, '\n'), 0644)
}

func verifyBinaries(args []string) error {
	fs := flag.NewFlagSet("verify-binaries", flag.ExitOnError)
	pubFile := fs.String("pub", "", "public key file (*.pub)")
	builtin := fs.Bool("builtin", false, "verify against sfcd's built-in release keys instead of -pub")
	manifest := fs.String("manifest", "", "binary manifest; the signature is <manifest>.sig")
	dirs := fs.String("dir", "", "comma-separated directories to find the binaries in, first match wins (/usr/lib/sfc/bin,/usr/bin)")
	_ = fs.Parse(args)
	trust, err := readTrust(*pubFile, *builtin)
	if err != nil {
		return err
	}
	b, err := readSigned(*manifest, trust)
	if err != nil {
		return err
	}
	var m Binaries
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&m); err != nil || m.Schema != 1 || m.Kind != "binaries" || len(m.Files) == 0 {
		return fmt.Errorf("%s is not a binary manifest", *manifest)
	}
	if *dirs == "" {
		return errors.New("give -dir")
	}
	bad := 0
	for _, f := range m.Files {
		if f.Name != filepath.Base(f.Name) || f.Name == "." || f.Name == ".." {
			return fmt.Errorf("%s names %q, not a file name", *manifest, f.Name)
		}
		path := ""
		for _, d := range strings.Split(*dirs, ",") {
			if p := filepath.Join(d, f.Name); isFile(p) {
				path = p
				break
			}
		}
		if path == "" {
			fmt.Printf("MISSING %s\n", f.Name)
			bad++
			continue
		}
		d, err := fileDigest(path)
		if err != nil {
			return err
		}
		if d != f.Digest {
			fmt.Printf("CHANGED %s (%s)\n", f.Name, path)
			bad++
			continue
		}
		fmt.Printf("OK %s (%s)\n", f.Name, path)
	}
	if bad > 0 {
		return fmt.Errorf("%d of %d binaries do not match release %s for %s/%s", bad, len(m.Files), m.Version, m.OS, m.Arch)
	}
	return nil
}

// isFile: path exists and is a regular file once links are followed.
func isFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

func fileDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// readSeed reads a keygen private key from keyFile or from the environment
// variable keyEnv (exactly one of them).
func readSeed(keyFile, keyEnv string) ([]byte, error) {
	var b []byte
	var err error
	switch {
	case keyEnv != "" && keyFile == "":
		b = []byte(os.Getenv(keyEnv))
		if len(b) == 0 {
			return nil, fmt.Errorf("environment variable %s is empty", keyEnv)
		}
	case keyFile != "" && keyEnv == "":
		if b, err = os.ReadFile(keyFile); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("give exactly one of -key and -key-env")
	}
	seed, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("-key is not a key from keygen")
	}
	return seed, nil
}

// readTrust is the key in pubFile, or sfcd's built-in release keys.
func readTrust(pubFile string, builtin bool) (clusterapp.Trust, error) {
	switch {
	case builtin && pubFile == "":
		trust, err := clusterapp.BuiltinTrust()
		if err != nil {
			return clusterapp.Trust{}, err
		}
		if trust.Empty() {
			return clusterapp.Trust{}, errors.New("this sfcd has no built-in release key (internal/clusterapp/release.go releaseKeys)")
		}
		return trust, nil
	case pubFile != "" && !builtin:
		b, err := os.ReadFile(pubFile)
		if err != nil {
			return clusterapp.Trust{}, err
		}
		pub, err := clusterapp.ParseKey(b)
		if err != nil {
			return clusterapp.Trust{}, err
		}
		return clusterapp.TrustKeys(pub), nil
	default:
		return clusterapp.Trust{}, errors.New("give exactly one of -pub and -builtin")
	}
}
