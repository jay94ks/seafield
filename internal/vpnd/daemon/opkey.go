// SPDX-License-Identifier: Apache-2.0

package daemon

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/crypto/curve25519"

	"github.com/jay94ks/seafield/internal/vpnd"
)

// KeyClient is what the key manager asks sfcd (vpnd.Client has it).
type KeyClient interface {
	Command(ctx context.Context, after uint64) (vpnd.CommandAnswer, error)
	Report(ctx context.Context, r vpnd.Request) error
}

const (
	currentName   = "operating.key"
	destroyedName = "operating.destroyed"
)

// KeyManager owns the server key file (next-version/sfvd-key-rotation.md).
// Only sfvd holds the key: sfcd and Raft learn the public half from a report,
// when sfvd connects and after each change, and the private half never leaves
// this file and this process. It only asks sfcd for commands and never needs
// the answer to serve: sfvd serves with its key whether sfcd answers or not.
//
// A change is made durable first (temporary file, fsync, rename over the key,
// fsync of the directory), then put on every device, and only then reported,
// so a command is reported done only for a key that is in use. A crash between
// the file and the report leaves the file as the truth: the next start reports
// the key it holds, and a command that was never reported is handed again.
type KeyManager struct {
	Dir    string
	Client KeyClient
	// Apply puts a new server key on every open device; Drop takes the key
	// away (every device closes and no seat opens until Apply).
	Apply func(key [32]byte) error
	Drop  func() error
	// Version is sfvd's own version, reported next to the protocols it serves.
	Version string
	Logf    func(format string, args ...any)
	// Retry is the wait after a failed ask (default 1s).
	Retry time.Duration
	// Crash is a test hook called at each step boundary of a command; an error
	// stops the step there, as a crash would, with nothing cleaned up.
	Crash func(point string) error
}

// Step boundaries of a command, in order, for Crash.
const (
	PointWritten = "written" // the file holds the new state, devices not told
	PointApplied = "applied" // devices hold it, sfcd not told
)

func (k *KeyManager) at(point string) error {
	if k.Crash != nil {
		return k.Crash(point)
	}
	return nil
}

func (k *KeyManager) logf(f string, a ...any) {
	if k.Logf != nil {
		k.Logf(f, a...)
	}
}

func (k *KeyManager) retry() time.Duration {
	if k.Retry > 0 {
		return k.Retry
	}
	return time.Second
}

func publicOf(priv [32]byte) [32]byte {
	var pub [32]byte
	b, _ := curve25519.X25519(priv[:], curve25519.Basepoint)
	copy(pub[:], b)
	return pub
}

func b64(k [32]byte) string { return base64.StdEncoding.EncodeToString(k[:]) }

func (k *KeyManager) read() (key [32]byte, ok bool, err error) {
	path := filepath.Join(k.Dir, currentName)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return key, false, nil
	}
	if err != nil {
		return key, false, err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return key, false, err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return key, false, fmt.Errorf("%s is readable by others (mode %o); it must be 0600", path, fi.Mode().Perm())
	}
	b, derr := base64.StdEncoding.DecodeString(string(raw))
	if derr != nil || len(b) != 32 {
		return key, false, fmt.Errorf("%s is not a 32 byte key in base64", path)
	}
	copy(key[:], b)
	return key, true, nil
}

// write puts the key in the key file by a temporary file, fsync and rename, so
// a reader sees the old content or the whole new one.
func (k *KeyManager) write(key [32]byte) error {
	tmp := filepath.Join(k.Dir, currentName+".tmp")
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.WriteString(b64(key)); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err = os.Rename(tmp, filepath.Join(k.Dir, currentName)); err != nil {
		return err
	}
	// A key made after a destroy ends the destroyed state.
	if err = os.Remove(filepath.Join(k.Dir, destroyedName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return k.syncDir()
}

func (k *KeyManager) syncDir() error {
	d, err := os.Open(k.Dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// remove destroys the key: the marker is made durable before the key goes, so
// a crash between them never lets the next start make a new key.
func (k *KeyManager) remove() error {
	marker := filepath.Join(k.Dir, destroyedName)
	f, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	err = f.Sync()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err = k.syncDir(); err != nil {
		return err
	}
	if err = os.Remove(filepath.Join(k.Dir, currentName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return k.syncDir()
}

// Load reads the server key, making it on the very first start (no key file
// and no destroyed marker). has is false after a destroy: sfvd then serves
// nothing until a create command. Nothing here asks sfcd.
func (k *KeyManager) Load() (key [32]byte, has bool, err error) {
	if err = os.MkdirAll(k.Dir, 0o700); err != nil {
		return key, false, err
	}
	key, ok, err := k.read()
	if err != nil || ok {
		return key, ok, err
	}
	if _, err = os.Stat(filepath.Join(k.Dir, destroyedName)); err == nil {
		return key, false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return key, false, err
	}
	if _, err = rand.Read(key[:]); err != nil {
		return key, false, err
	}
	return key, true, k.write(key)
}

// report tells sfcd what this sfvd holds, with the command it answers. It
// asks again until sfcd answers: the report is how an administrator's tool
// learns a command is done, and how sfcd learns the key at all.
func (k *KeyManager) report(ctx context.Context, request, failed string) {
	r := vpnd.Request{Request: request, Failed: failed, SFVD: k.Version, Protocols: vpnd.Protocols}
	if key, ok, err := k.read(); err == nil && ok {
		pub := publicOf(key)
		r.KeyID, r.Key = vpnd.KeyIDOf(pub), b64(pub)
	}
	var last string
	for ctx.Err() == nil {
		err := k.Client.Report(ctx, r)
		if err == nil {
			return
		}
		if err.Error() != last { // once per distinct reason
			last = err.Error()
			k.logf("the report of the server key was not accepted: %v; asking again", err)
		}
		sleepCtx(ctx, k.retry())
	}
}

// Do runs one command and reports the result. A command that cannot be done is
// reported failed with its reason (the key file is as it was); the error is
// only what a crash hook returns.
func (k *KeyManager) Do(ctx context.Context, request, command string) error {
	err := k.change(command)
	if cerr := k.crashed(err); cerr != nil {
		return cerr
	}
	if err != nil {
		k.logf("command %s (%s): %v", request, command, err)
		k.report(ctx, request, err.Error())
		return nil
	}
	k.report(ctx, request, "")
	return nil
}

type crashError struct{ error }

func (k *KeyManager) crashed(err error) error {
	var c crashError
	if errors.As(err, &c) {
		return c.error
	}
	return nil
}

func (k *KeyManager) change(command string) error {
	switch command {
	case vpnd.CmdCreate:
		if _, ok, err := k.read(); err != nil || ok {
			return err // there is one: nothing to make
		}
		return k.install()
	case vpnd.CmdRecreate:
		return k.install()
	case vpnd.CmdDestroy:
		if err := k.remove(); err != nil {
			return err
		}
		if err := k.at(PointWritten); err != nil {
			return crashError{err}
		}
		var dropErr error
		if k.Drop != nil {
			if err := k.Drop(); err != nil {
				k.logf("the server key is destroyed but a device did not close: %v", err)
				dropErr = fmt.Errorf("the key is removed but not every seat is closed: %w", err)
			}
		}
		if err := k.at(PointApplied); err != nil {
			return crashError{err}
		}
		return dropErr
	}
	return fmt.Errorf("the command %q is not known to this sfvd", command)
}

// install makes a new key durable, then puts it on every device.
func (k *KeyManager) install() error {
	var next [32]byte
	if _, err := rand.Read(next[:]); err != nil {
		return err
	}
	if err := k.write(next); err != nil {
		return err
	}
	if err := k.at(PointWritten); err != nil {
		return crashError{err}
	}
	var applyErr error
	if k.Apply != nil {
		if err := k.Apply(next); err != nil {
			// The file is the truth now, and a device that kept the old key is
			// fixed by the next start; but "done" is for a key that is in use.
			k.logf("the new server key %s is in the file but a device did not take it: %v", vpnd.KeyIDOf(publicOf(next)), err)
			applyErr = fmt.Errorf("the new key is saved but not in use everywhere: %w", err)
		}
	}
	if err := k.at(PointApplied); err != nil {
		return crashError{err}
	}
	return applyErr
}

// Run reports what sfvd holds, then serves commands until ctx ends. It only
// asks.
func (k *KeyManager) Run(ctx context.Context) {
	k.report(ctx, "", "")
	var after uint64
	var handled string
	for ctx.Err() == nil {
		a, err := k.Client.Command(ctx, after)
		if err != nil {
			if ctx.Err() == nil {
				sleepCtx(ctx, k.retry())
			}
			continue
		}
		after = a.Seq
		if a.Report && a.Request == "" {
			// This sfcd run has no report of ours (it restarted): say what we hold.
			k.report(ctx, "", "")
			continue
		}
		if a.Request == "" || a.Request == handled {
			continue
		}
		handled = a.Request
		if err := k.Do(ctx, a.Request, a.Command); err != nil {
			k.logf("command %s: %v", a.Request, err)
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}
