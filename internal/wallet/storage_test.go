// SPDX-License-Identifier: Apache-2.0

package wallet

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/localstore"
)

// These actual crypto/filesystem boundary cases run in U0's final validation,
// together with profiles, transport and CLI consumers, not after each edit.
func TestU0WalletAEADAuthenticatesHeaderAndCanonicalPayload(t *testing.T) {
	password := []byte("wallet-boundary-passphrase")
	entry := Entry{Name: "operator-private", Seed: [32]byte{1, 2, 3}}
	defer clear(entry.Seed[:])
	first, e := Seal(password, []Entry{entry})
	if e != nil {
		t.Fatal(e)
	}
	defer clear(first)
	second, e := Seal(password, []Entry{entry})
	if e != nil {
		t.Fatal(e)
	}
	defer clear(second)
	if bytes.Equal(first, second) || bytes.Equal(first[18:34], second[18:34]) || bytes.Equal(first[34:46], second[34:46]) {
		t.Fatal("save reused salt or nonce")
	}
	if bytes.Contains(first, []byte(entry.Name)) || bytes.Contains(first, entry.Seed[:]) || bytes.Contains(first, password) {
		t.Fatal("private wallet contains plaintext material")
	}
	entries, e := Unseal(password, first)
	if e != nil || len(entries) != 1 || entries[0].Name != entry.Name || entries[0].Seed != entry.Seed {
		Clear(entries)
		t.Fatal("actual encrypted roundtrip", e)
	}
	Clear(entries)
	if entries, e := Unseal([]byte("wrong"), first); e == nil || entries != nil {
		Clear(entries)
		t.Fatal("wrong password returned key material")
	}
	for _, offset := range []int{18, 34, len(first) - 1} {
		bad := bytes.Clone(first)
		bad[offset] ^= 1
		entries, e := Unseal(password, bad)
		clear(bad)
		if e == nil || entries != nil {
			Clear(entries)
			t.Fatal("unauthenticated wallet material", offset)
		}
	}
}
func TestU0WalletDiskPrivateOwnershipLockAndReadback(t *testing.T) {
	home := t.TempDir()
	password := []byte("native-file-password")
	nextPassword := []byte("changed-native-password")
	d, e := OpenDisk(home, true)
	if e != nil {
		t.Fatal(e)
	}
	defer d.Close()
	if e = d.Init(password); e != nil {
		t.Fatal(e)
	}
	if other, e := OpenDisk(home, false); e == nil {
		_ = other.Close()
		t.Fatal("second writer acquired lock")
	} else if !errors.Is(e, localstore.ErrBusy) {
		t.Fatal(e)
	}
	entry := Entry{Name: "operator", Seed: [32]byte{9}}
	defer clear(entry.Seed[:])
	if changed, e := d.Put(entry); e != nil || !changed {
		t.Fatal(changed, e)
	}
	if e = d.Save(password); e != nil {
		t.Fatal(e)
	}
	saved, e := os.ReadFile(filepath.Join(home, ".sfc", "wallet.bin"))
	if e != nil {
		t.Fatal(e)
	}
	defer clear(saved)
	if bytes.Contains(saved, entry.Seed[:]) {
		t.Fatal("private seed persisted unencrypted")
	}
	for _, name := range []string{"wallet.bin", "wallet.lock"} {
		info, e := os.Stat(filepath.Join(home, ".sfc", name))
		if e != nil || info.Mode().Perm() != 0600 {
			t.Fatal("private file mode", name, e)
		}
	}
	info, e := os.Stat(filepath.Join(home, ".sfc"))
	if e != nil || info.Mode().Perm() != 0700 {
		t.Fatal("private directory mode", e)
	}
	if e = d.Close(); e != nil {
		t.Fatal(e)
	}
	d, e = OpenDisk(home, false)
	if e != nil {
		t.Fatal(e)
	}
	defer d.Close()
	if e = d.Unlock(password); e != nil {
		t.Fatal(e)
	}
	read, e := d.Get("operator")
	if e != nil || read.Seed != entry.Seed {
		clear(read.Seed[:])
		t.Fatal("original key readback", e)
	}
	clear(read.Seed[:])
	if _, e = d.Put(Entry{Name: "operator", Seed: [32]byte{99}}); !errors.Is(e, ErrExists) {
		t.Fatal("named key replacement", e)
	}
	if e = d.Init(password); !errors.Is(e, ErrExists) {
		t.Fatal("wallet reinit", e)
	}
	if e = d.Save(nextPassword); e != nil {
		t.Fatal(e)
	}
	if e = d.Close(); e != nil {
		t.Fatal(e)
	}
	d, e = OpenDisk(home, false)
	if e != nil {
		t.Fatal(e)
	}
	defer d.Close()
	if e = d.Unlock(password); e == nil {
		t.Fatal("old password still accepted")
	}
	if e = d.Unlock(nextPassword); e != nil {
		t.Fatal(e)
	}
	read, e = d.Get("operator")
	if e != nil || read.Public() != entry.Public() {
		clear(read.Seed[:])
		t.Fatal("password change replaced signer", e)
	}
	clear(read.Seed[:])
}

type cutWalletFiles struct {
	diskFiles
	at    string
	fired bool
}

func (f *cutWalletFiles) WriteNew(name string, b []byte) error {
	if !f.fired && f.at == "intent" && name == intentFile {
		f.fired = true
		return localstore.ErrState
	}
	return f.diskFiles.WriteNew(name, b)
}
func (f *cutWalletFiles) Rename(a, b string) error {
	if !f.fired && f.at == "rename" {
		f.fired = true
		return localstore.ErrState
	}
	return f.diskFiles.Rename(a, b)
}
func (f *cutWalletFiles) Sync() error {
	if !f.fired && f.at == "published-sync" {
		f.fired = true
		return localstore.ErrState
	}
	return f.diskFiles.Sync()
}
func (f *cutWalletFiles) Remove(name string) error {
	if !f.fired && f.at == "intent-remove" && name == intentFile {
		f.fired = true
		return localstore.ErrState
	}
	return f.diskFiles.Remove(name)
}
func TestU0WalletCommitCutsRecoverOriginalCiphertext(t *testing.T) {
	for _, cut := range []string{"intent", "rename", "published-sync", "intent-remove"} {
		t.Run(cut, func(t *testing.T) {
			home := t.TempDir()
			pass := []byte("staged-file-password")
			d, e := OpenDisk(home, true)
			if e != nil {
				t.Fatal(e)
			}
			defer d.Close()
			if e = d.Init(pass); e != nil {
				t.Fatal(e)
			}
			original, e := os.ReadFile(filepath.Join(home, ".sfc", walletFile))
			if e != nil {
				t.Fatal(e)
			}
			defer clear(original)
			entry := Entry{Name: "kept-key", Seed: [32]byte{18}}
			defer clear(entry.Seed[:])
			if _, e = d.Put(entry); e != nil {
				t.Fatal(e)
			}
			real := d.files
			fault := &cutWalletFiles{diskFiles: real, at: cut}
			d.files = fault
			if e = d.Save(pass); !errors.Is(e, ErrPending) || !fault.fired {
				t.Fatal("cut not retained as pending", e)
			}
			d.files = real
			status, e := d.Status()
			if e != nil {
				t.Fatal(e)
			}
			candidate, _ := os.ReadFile(filepath.Join(home, ".sfc", nextFile))
			defer clear(candidate)
			published, _ := os.ReadFile(filepath.Join(home, ".sfc", walletFile))
			defer clear(published)
			goal := sha256.Sum256(candidate)
			if status.Published {
				goal = sha256.Sum256(published)
			}
			if cut == "intent" {
				if !status.UnpublishedCandidate || status.Pending || !bytes.Equal(original, published) {
					t.Fatal("unstaged candidate changed original")
				}
				if e = d.Recover(false); !errors.Is(e, ErrPending) {
					t.Fatal("unaccepted candidate promoted", e)
				}
				if e = d.Recover(true); e != nil {
					t.Fatal(e)
				}
				after, e := os.ReadFile(filepath.Join(home, ".sfc", walletFile))
				defer clear(after)
				if e != nil || !bytes.Equal(after, original) {
					t.Fatal("abort changed original", e)
				}
			} else {
				if !status.Pending {
					t.Fatal("intent lost")
				}
				if status.Published {
					if e = d.Recover(true); !errors.Is(e, ErrPublished) {
						t.Fatal("post-publication rollback allowed", e)
					}
				}
				if e = d.Close(); e != nil {
					t.Fatal(e)
				}
				d, e = OpenDisk(home, false)
				if e != nil {
					t.Fatal(e)
				}
				defer d.Close()
				if e = d.Recover(false); e != nil {
					t.Fatal(e)
				}
				after, e := os.ReadFile(filepath.Join(home, ".sfc", walletFile))
				defer clear(after)
				if e != nil || sha256.Sum256(after) != goal {
					t.Fatal("recovery reencrypted/replaced original goal", e)
				}
				if e = d.Unlock(pass); e != nil {
					t.Fatal(e)
				}
				read, e := d.Get(entry.Name)
				if e != nil || read.Seed != entry.Seed {
					clear(read.Seed[:])
					t.Fatal("recovered key changed", e)
				}
				clear(read.Seed[:])
			}
			status, e = d.Status()
			if e != nil || status.Pending || status.UnpublishedCandidate {
				t.Fatal("commit not closed", status, e)
			}
		})
	}
}
func TestU0WalletRejectsSymlinkHardlinkAndUnsafeModes(t *testing.T) {
	home := t.TempDir()
	d, e := OpenDisk(home, true)
	if e != nil {
		t.Fatal(e)
	}
	pass := []byte("original-private-wallet")
	if e = d.Init(pass); e != nil {
		t.Fatal(e)
	}
	_ = d.Close()
	root := filepath.Join(home, ".sfc")
	file := filepath.Join(root, walletFile)
	raw, e := os.ReadFile(file)
	if e != nil {
		t.Fatal(e)
	}
	defer clear(raw)
	if e = os.Chmod(file, 0644); e != nil {
		t.Fatal(e)
	}
	d, e = OpenDisk(home, false)
	if e != nil {
		t.Fatal(e)
	}
	if d.Unlock(pass) == nil {
		_ = d.Close()
		t.Fatal("unsafe wallet accepted")
	}
	_ = d.Close()
	if e = os.Chmod(file, 0600); e != nil {
		t.Fatal(e)
	}
	foreign := filepath.Join(home, "foreign.bin")
	if e = os.WriteFile(foreign, raw, 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.Remove(file); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(foreign, file); e != nil {
		t.Fatal(e)
	}
	d, e = OpenDisk(home, false)
	if e != nil {
		t.Fatal(e)
	}
	if d.Unlock(pass) == nil {
		_ = d.Close()
		t.Fatal("symlink wallet accepted")
	}
	_ = d.Close()
	unchanged, e := os.ReadFile(foreign)
	defer clear(unchanged)
	if e != nil || !bytes.Equal(unchanged, raw) {
		t.Fatal("foreign file touched", e)
	}
	if e = os.Remove(file); e != nil {
		t.Fatal(e)
	}
	if e = os.Link(foreign, file); e != nil {
		t.Fatal(e)
	}
	d, e = OpenDisk(home, false)
	if e != nil {
		t.Fatal(e)
	}
	if d.Unlock(pass) == nil {
		_ = d.Close()
		t.Fatal("hardlink wallet accepted")
	}
	_ = d.Close()
	if e = os.Remove(file); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(file, raw, 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.Chmod(root, 0755); e != nil {
		t.Fatal(e)
	}
	if d, e = OpenDisk(home, false); e == nil {
		_ = d.Close()
		t.Fatal("unsafe directory adopted")
	}
	_ = os.Chmod(root, 0700)
}

// A candidate cut short by a crash (no intent, no readable header) is removed
// by abort and never touches the installed wallet; without abort it is refused.
func TestU0WalletAbortRemovesATornUnacceptedCandidate(t *testing.T) {
	home := t.TempDir()
	pass := []byte("native-file-password")
	d, e := OpenDisk(home, true)
	if e != nil {
		t.Fatal(e)
	}
	defer d.Close()
	if e = d.Init(pass); e != nil {
		t.Fatal(e)
	}
	original, e := os.ReadFile(filepath.Join(home, ".sfc", walletFile))
	if e != nil {
		t.Fatal(e)
	}
	for name, torn := range map[string][]byte{"short": original[:HeaderSize-3], "empty": {}, "flipped": append([]byte("X"), original[1:]...)} {
		if e = os.WriteFile(filepath.Join(home, ".sfc", nextFile), torn, 0o600); e != nil {
			t.Fatal(name, e)
		}
		status, e := d.Status()
		if e != nil || !status.UnpublishedCandidate || status.Pending {
			t.Fatal(name, "status", status, e)
		}
		if e = d.Recover(false); !errors.Is(e, ErrPending) {
			t.Fatal(name, "recover without abort:", e)
		}
		if e = d.Recover(true); e != nil {
			t.Fatal(name, "abort:", e)
		}
		if _, e = os.Stat(filepath.Join(home, ".sfc", nextFile)); !errors.Is(e, os.ErrNotExist) {
			t.Fatal(name, "the candidate stayed", e)
		}
		after, e := os.ReadFile(filepath.Join(home, ".sfc", walletFile))
		if e != nil || !bytes.Equal(after, original) {
			t.Fatal(name, "the installed wallet changed", e)
		}
		if e = d.Unlock(pass); e != nil {
			t.Fatal(name, "unlock after abort:", e)
		}
	}
}

// A crash while wallet.intent was written leaves it empty, cut short or
// garbage. The rename comes after the intent is synced, so the installed wallet
// is the old one: only abort removes both files, after checking the installed
// wallet has a readable header, and every other command names the way out.
func TestU0WalletAbortRemovesAnUnreadableIntentAndItsCandidate(t *testing.T) {
	good, e := json.Marshal(commitIntent{Schema: 1, OldExists: true, Old: [32]byte{1}, New: [32]byte{2}})
	if e != nil {
		t.Fatal(e)
	}
	for name, intent := range map[string][]byte{"empty": {}, "cut short": good[:len(good)/2], "garbage": []byte("\x00\xffnot a record")} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			pass := []byte("native-file-password")
			d, e := OpenDisk(home, true)
			if e != nil {
				t.Fatal(e)
			}
			defer d.Close()
			if e = d.Init(pass); e != nil {
				t.Fatal(e)
			}
			dir := filepath.Join(home, ".sfc")
			original, _ := os.ReadFile(filepath.Join(dir, walletFile))
			if e = os.WriteFile(filepath.Join(dir, nextFile), original, 0o600); e != nil {
				t.Fatal(e)
			}
			if e = os.WriteFile(filepath.Join(dir, intentFile), intent, 0o600); e != nil {
				t.Fatal(e)
			}
			if _, e = d.Status(); !errors.Is(e, ErrIntentUnreadable) || !strings.Contains(e.Error(), "wallet recover --abort") {
				t.Fatal("status does not name the way out:", e)
			}
			if e = d.Unlock(pass); !errors.Is(e, ErrIntentUnreadable) {
				t.Fatal("unlock with an unreadable intent:", e)
			}
			if e = d.Recover(false); !errors.Is(e, ErrIntentUnreadable) {
				t.Fatal("recover without abort:", e)
			}
			if e = d.Recover(true); e != nil {
				t.Fatal("abort:", e)
			}
			for _, f := range []string{nextFile, intentFile} {
				if _, e = os.Stat(filepath.Join(dir, f)); !errors.Is(e, os.ErrNotExist) {
					t.Fatal(f, "stayed", e)
				}
			}
			after, _ := os.ReadFile(filepath.Join(dir, walletFile))
			if !bytes.Equal(after, original) {
				t.Fatal("the installed wallet changed")
			}
			if st, e := d.Status(); e != nil || st.Pending || st.UnpublishedCandidate {
				t.Fatal("not closed:", st, e)
			}
			if e = d.Unlock(pass); e != nil {
				t.Fatal("unlock after abort:", e)
			}
		})
	}
}

// With an unreadable intent, abort removes nothing when the installed wallet is
// missing or has no readable header; an intent that decodes but does not match
// the installed wallet keeps the old refusal and removes nothing either.
func TestU0WalletAbortRefusesWhenTheInstalledWalletCannotBeTrusted(t *testing.T) {
	setup := func(t *testing.T, intent []byte, mutate func(dir string)) (*Disk, string) {
		home := t.TempDir()
		d, e := OpenDisk(home, true)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { _ = d.Close() })
		if e = d.Init([]byte("native-file-password")); e != nil {
			t.Fatal(e)
		}
		dir := filepath.Join(home, ".sfc")
		original, _ := os.ReadFile(filepath.Join(dir, walletFile))
		_ = os.WriteFile(filepath.Join(dir, nextFile), original, 0o600)
		_ = os.WriteFile(filepath.Join(dir, intentFile), intent, 0o600)
		mutate(dir)
		return d, dir
	}
	stays := func(t *testing.T, dir string) {
		for _, f := range []string{nextFile, intentFile} {
			if _, e := os.Stat(filepath.Join(dir, f)); e != nil {
				t.Fatal(f, "was removed", e)
			}
		}
	}
	t.Run("wallet missing keeps the candidate", func(t *testing.T) {
		d, dir := setup(t, nil, func(dir string) { _ = os.Remove(filepath.Join(dir, walletFile)) })
		candidate, _ := os.ReadFile(filepath.Join(dir, nextFile))
		if e := d.Recover(true); e != nil {
			t.Fatal("abort with no installed wallet:", e)
		}
		if len(d.KeptCandidates()) != 1 || !strings.HasPrefix(d.KeptCandidates()[0], keptPrefix) {
			t.Fatal("no kept candidate named:", d.KeptCandidates())
		}
		kept := d.KeptCandidates()[0]
		got, e := os.ReadFile(filepath.Join(dir, kept))
		if e != nil || !bytes.Equal(got, candidate) {
			t.Fatal("the candidate was not kept as it was", e)
		}
		for _, f := range []string{nextFile, intentFile, walletFile} {
			if _, e = os.Stat(filepath.Join(dir, f)); !errors.Is(e, os.ErrNotExist) {
				t.Fatal(f, "exists after the abort", e)
			}
		}
		if e = d.Recover(true); e != nil || len(d.KeptCandidates()) != 0 {
			t.Fatal("a clean abort again:", e, d.KeptCandidates())
		}
	})
	t.Run("only the unreadable record is left", func(t *testing.T) {
		d, dir := setup(t, nil, func(dir string) {
			_ = os.Remove(filepath.Join(dir, walletFile))
			_ = os.Remove(filepath.Join(dir, nextFile))
		})
		if e := d.Recover(true); e != nil {
			t.Fatal("abort with no keys to lose:", e)
		}
		if _, e := os.Stat(filepath.Join(dir, intentFile)); !errors.Is(e, os.ErrNotExist) {
			t.Fatal("the record stayed", e)
		}
		if len(d.KeptCandidates()) != 0 {
			t.Fatal("a kept file named out of nothing:", d.KeptCandidates())
		}
	})
	t.Run("a run cut short after the move is finished by the next abort", func(t *testing.T) {
		d, dir := setup(t, nil, func(dir string) {
			_ = os.Remove(filepath.Join(dir, walletFile))
			// the move happened, the removal of the record did not
			_ = os.Rename(filepath.Join(dir, nextFile), filepath.Join(dir, keptPrefix+"abcdef012345"))
		})
		if e := d.Recover(true); e != nil {
			t.Fatal("abort after a cut-short abort:", e)
		}
		if !slices.Equal(d.KeptCandidates(), []string{keptPrefix + "abcdef012345"}) {
			t.Fatal("the kept file was not named:", d.KeptCandidates())
		}
		if _, e := os.Stat(filepath.Join(dir, intentFile)); !errors.Is(e, os.ErrNotExist) {
			t.Fatal("the record stayed", e)
		}
		if _, e := os.Stat(filepath.Join(dir, keptPrefix+"abcdef012345")); e != nil {
			t.Fatal("the kept file was touched", e)
		}
	})
	t.Run("a run that moved nothing names every kept file", func(t *testing.T) {
		d, _ := setup(t, nil, func(dir string) {
			_ = os.Remove(filepath.Join(dir, walletFile))
			_ = os.Remove(filepath.Join(dir, nextFile))
			_ = os.WriteFile(filepath.Join(dir, keptPrefix+"aaaaaaaaaaaa"), []byte("one"), 0o600)
			_ = os.WriteFile(filepath.Join(dir, keptPrefix+"bbbbbbbbbbbb"), []byte("two"), 0o600)
		})
		if e := d.Recover(true); e != nil {
			t.Fatal(e)
		}
		if !slices.Equal(d.KeptCandidates(), []string{keptPrefix + "aaaaaaaaaaaa", keptPrefix + "bbbbbbbbbbbb"}) {
			t.Fatal("not every kept file named:", d.KeptCandidates())
		}
	})
	t.Run("a candidate already kept with the same bytes is dropped", func(t *testing.T) {
		d, dir := setup(t, nil, func(dir string) { _ = os.Remove(filepath.Join(dir, walletFile)) })
		candidate, _ := os.ReadFile(filepath.Join(dir, nextFile))
		sum := sha256.Sum256(candidate)
		name := keptPrefix + hex.EncodeToString(sum[:6])
		if e := os.WriteFile(filepath.Join(dir, name), candidate, 0o600); e != nil {
			t.Fatal(e)
		}
		if e := d.Recover(true); e != nil {
			t.Fatal("same bytes kept already:", e)
		}
		if !slices.Equal(d.KeptCandidates(), []string{name}) {
			t.Fatal("the kept file was not named:", d.KeptCandidates())
		}
		for _, f := range []string{nextFile, intentFile} {
			if _, e := os.Stat(filepath.Join(dir, f)); !errors.Is(e, os.ErrNotExist) {
				t.Fatal(f, "stayed", e)
			}
		}
		if got, e := os.ReadFile(filepath.Join(dir, name)); e != nil || !bytes.Equal(got, candidate) {
			t.Fatal("the kept file changed", e)
		}
	})
	t.Run("the record cannot be removed", func(t *testing.T) {
		d, dir := setup(t, nil, func(dir string) { _ = os.Remove(filepath.Join(dir, walletFile)) })
		real := d.files
		d.files = &cutWalletFiles{diskFiles: real, at: "intent-remove"}
		if e := d.Recover(true); !errors.Is(e, ErrPending) {
			t.Fatal("a failed removal of the record:", e)
		}
		d.files = real
		if e := d.Recover(true); e != nil || len(d.KeptCandidates()) != 1 {
			t.Fatal("abort again after the failed removal:", e, d.KeptCandidates())
		}
		if _, e := os.Stat(filepath.Join(dir, intentFile)); !errors.Is(e, os.ErrNotExist) {
			t.Fatal("the record stayed", e)
		}
	})
	t.Run("wallet header unreadable", func(t *testing.T) {
		d, dir := setup(t, []byte("x"), func(dir string) { _ = os.WriteFile(filepath.Join(dir, walletFile), []byte("short"), 0o600) })
		if e := d.Recover(true); e == nil {
			t.Fatal("abort over an unreadable installed wallet")
		}
		stays(t, dir)
	})
	t.Run("intent decodes but does not match", func(t *testing.T) {
		other, _ := json.Marshal(commitIntent{Schema: 1, OldExists: true, Old: [32]byte{1}, New: [32]byte{2}})
		d, dir := setup(t, other, func(string) {})
		if e := d.Recover(true); !errors.Is(e, ErrWallet) {
			t.Fatal("a mismatching intent:", e)
		}
		stays(t, dir)
	})
}
