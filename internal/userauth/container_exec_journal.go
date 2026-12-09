// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/containerops"
)

type ContainerExecRecord struct {
	Schema   uint8
	Profile  [32]byte
	Original access.Session
	Intent   containerops.SessionIntent
}
type containerExecRecord ContainerExecRecord

func (ContainerExecRecord) MarshalJSON() ([]byte, error) { return nil, ErrPrivateState }
func (ContainerExecRecord) Format(s fmt.State, _ rune) {
	_, _ = io.WriteString(s, "[redacted container exec intent]")
}

func containerExecRoot(home string, c Client, user string, create bool) (*os.Root, error) {
	if !safeID(user) {
		return nil, ErrPrivateState
	}
	r, err := profileRootID(home, c.Cluster, c.JournalProfile(), create)
	if err != nil {
		if !create && errors.Is(err, os.ErrNotExist) {
			return nil, ErrOperationMissing
		}
		return nil, err
	}
	for _, name := range []string{"container-execs", user} {
		if !create {
			if _, err = r.Lstat(name); os.IsNotExist(err) {
				_ = r.Close()
				return nil, ErrOperationMissing
			}
		}
		next, err := descend(r, name, create)
		_ = r.Close()
		if err != nil {
			return nil, err
		}
		r = next
	}
	return r, nil
}

func containerExecName(tenant, app, operation string) string {
	return operationName(tenant + "/" + app + "/" + operation)
}

func readContainerExec(root *os.Root, c Client, current access.Session, tenant, app, operation string) (ContainerExecRecord, error) {
	var row containerExecRecord
	if !safeID(tenant) || !safeID(app) || !safeID(operation) {
		return ContainerExecRecord{}, ErrPrivateState
	}
	name := containerExecName(tenant, app, operation)
	if _, err := root.Lstat(name); os.IsNotExist(err) {
		return ContainerExecRecord{}, ErrOperationMissing
	}
	if readPrivateLimit(root, name, &row, 128<<10) != nil || row.Schema != 1 || row.Profile != c.JournalProfile() || row.Intent.User != current.User || row.Original.User != current.User || row.Intent.Request != operation || row.Intent.Target.Cluster != c.Cluster || row.Intent.Target.Tenant != tenant || row.Intent.Target.App != app || row.Intent.Spec.Kind != "exec" || row.Intent.Verify(row.Original.Key) != nil || access.VerifyOriginalSession(row.Original, c.Cluster, row.Intent.At) != nil || access.ExactSessionDigest(row.Original) != row.Intent.Session {
		return ContainerExecRecord{}, ErrPrivateState
	}
	return ContainerExecRecord(row), nil
}

func LoadContainerExec(home string, c Client, current access.Session, tenant, app, operation string) (ContainerExecRecord, error) {
	if c.Verify(current) != nil {
		return ContainerExecRecord{}, ErrPrivateState
	}
	r, err := containerExecRoot(home, c, current.User, false)
	if err != nil {
		return ContainerExecRecord{}, err
	}
	defer r.Close()
	return readContainerExec(r, c, current, tenant, app, operation)
}

func StageContainerExec(home string, c Client, current access.Session, intent containerops.SessionIntent) (ContainerExecRecord, error) {
	if c.Verify(current) != nil || intent.Verify(current.Key) != nil || intent.User != current.User || intent.Session != access.ExactSessionDigest(current) || intent.Target.Cluster != c.Cluster || intent.Spec.Kind != "exec" {
		return ContainerExecRecord{}, ErrPrivateState
	}
	r, err := containerExecRoot(home, c, current.User, true)
	if err != nil {
		return ContainerExecRecord{}, err
	}
	defer r.Close()
	unlock, err := lockProfile(r)
	if err != nil {
		return ContainerExecRecord{}, err
	}
	defer unlock()
	old, err := readContainerExec(r, c, current, intent.Target.Tenant, intent.Target.App, intent.Request)
	if err == nil {
		if old.Intent.Digest() != intent.Digest() {
			return ContainerExecRecord{}, ErrPrivateState
		}
		return old, nil
	}
	if !errors.Is(err, ErrOperationMissing) {
		return ContainerExecRecord{}, err
	}
	dir, err := r.Open(".")
	if err != nil {
		return ContainerExecRecord{}, err
	}
	entries, err := dir.ReadDir(-1)
	_ = dir.Close()
	if err != nil {
		return ContainerExecRecord{}, err
	}
	count := 0
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json") {
			count++
		}
	}
	if count >= operationLimit {
		return ContainerExecRecord{}, ErrExecJournalFull
	}
	row := ContainerExecRecord{Schema: 1, Profile: c.JournalProfile(), Original: current, Intent: intent}
	if err = writePrivateLimit(r, containerExecName(intent.Target.Tenant, intent.Target.App, intent.Request), containerExecRecord(row), 128<<10); err != nil {
		return ContainerExecRecord{}, err
	}
	return row, nil
}

// ErrExecJournalFull: this computer already holds operationLimit exec
// records for the user whose result it has not seen. A new exec is refused
// rather than dropping one whose outcome is still unknown.
var ErrExecJournalFull = fmt.Errorf("this computer already keeps %d exec records whose result it has not seen; run 'sfcli manage prune' to drop the finished ones, or check one with exec-status", operationLimit)

func containerExecDone(intent containerops.SessionIntent, receipt containerops.ExecReceipt) bool {
	return receipt.Intent == intent.Digest() && receipt.Phase == containerops.ExecFinished && receipt.ExitCode != nil && receipt.Validate() == nil
}

// SettleContainerExec drops the local record of an exec whose exit this
// computer has seen: its result was already shown, so nothing is left to
// recover. Any other receipt keeps the record. A missing record is fine.
func SettleContainerExec(home string, c Client, current access.Session, intent containerops.SessionIntent, receipt containerops.ExecReceipt) error {
	if !containerExecDone(intent, receipt) {
		return ErrPrivateState
	}
	r, err := containerExecRoot(home, c, current.User, false)
	if errors.Is(err, ErrOperationMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	defer r.Close()
	unlock, err := lockProfile(r)
	if err != nil {
		return err
	}
	defer unlock()
	return settleContainerExec(r, c, current, intent)
}

// ContainerExecExpired reports a status answer saying the exec finished on
// its node and the node has since dropped its record.
func ContainerExecExpired(err error) bool {
	var refused *Error
	return errors.As(err, &refused) && refused.Refusal != nil && refused.Refusal.Code == containerops.ExecRecordExpired
}

// ForgetContainerExec drops the local record of an exec whose node
// answered ContainerExecExpired for it. A missing record is fine.
func ForgetContainerExec(home string, c Client, current access.Session, intent containerops.SessionIntent) error {
	r, err := containerExecRoot(home, c, current.User, false)
	if errors.Is(err, ErrOperationMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	defer r.Close()
	unlock, err := lockProfile(r)
	if err != nil {
		return err
	}
	defer unlock()
	return settleContainerExec(r, c, current, intent)
}

// Caller holds the profile lock.
func settleContainerExec(r *os.Root, c Client, current access.Session, intent containerops.SessionIntent) error {
	old, err := readContainerExec(r, c, current, intent.Target.Tenant, intent.Target.App, intent.Request)
	if errors.Is(err, ErrOperationMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	if old.Intent.Digest() != intent.Digest() {
		return ErrPrivateState
	}
	if err = r.Remove(containerExecName(intent.Target.Tenant, intent.Target.App, intent.Request)); err != nil {
		return ErrPrivateState
	}
	dir, err := r.Open(".")
	if err != nil {
		return ErrPrivateState
	}
	defer dir.Close()
	if dir.Sync() != nil {
		return ErrPrivateState
	}
	return nil
}

// PruneContainerExecs asks status for each local exec record of the user
// and drops those the owner node reports finished with an exit code.
// Records it cannot ask about (node away, error) stay. It stops when ctx
// ends and returns how many it removed and kept.
func PruneContainerExecs(ctx context.Context, home string, c Client, current access.Session, status func(context.Context, containerops.SessionIntent) (containerops.ExecStatus, error)) (removed, kept int, err error) {
	if c.Verify(current) != nil {
		return 0, 0, ErrPrivateState
	}
	r, err := containerExecRoot(home, c, current.User, false)
	if errors.Is(err, ErrOperationMissing) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	defer r.Close()
	unlock, err := lockProfile(r)
	if err != nil {
		return 0, 0, err
	}
	defer unlock()
	dir, err := r.Open(".")
	if err != nil {
		return 0, 0, ErrPrivateState
	}
	names, err := dir.Readdirnames(-1)
	_ = dir.Close()
	if err != nil {
		return 0, 0, ErrPrivateState
	}
	for _, name := range names {
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		var row containerExecRecord
		if readPrivateLimit(r, name, &row, 128<<10) != nil {
			return removed, kept, ErrPrivateState
		}
		i := row.Intent
		verified, err := readContainerExec(r, c, current, i.Target.Tenant, i.Target.App, i.Request)
		if err != nil || containerExecName(i.Target.Tenant, i.Target.App, i.Request) != name {
			return removed, kept, ErrPrivateState
		}
		if ctx.Err() != nil {
			kept++
			continue
		}
		got, err := status(ctx, verified.Intent)
		if ContainerExecExpired(err) {
			// The node dropped it after it finished: nothing to recover.
			if err = settleContainerExec(r, c, current, verified.Intent); err != nil {
				return removed, kept, err
			}
			removed++
			continue
		}
		if err != nil || !containerExecDone(verified.Intent, got.Receipt) {
			kept++
			continue
		}
		if err = settleContainerExec(r, c, current, verified.Intent); err != nil {
			return removed, kept, err
		}
		removed++
	}
	return removed, kept, nil
}
