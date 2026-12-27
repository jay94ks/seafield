// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/userauth"
)

func buildUploadFileDigest(ctx context.Context, file *os.File, length int64) ([32]byte, error) {
	var digest [32]byte
	hash := sha256.New()
	n, err := io.Copy(hash, io.NewSectionReader(file, 0, length))
	if err != nil {
		return digest, err
	}
	if err := ctx.Err(); err != nil {
		return digest, err
	}
	if n != length {
		return digest, errors.New("context file changed or truncated")
	}
	copy(digest[:], hash.Sum(nil))
	return digest, nil
}

// zipRefusal words a builder node's refusal for a context ZIP.
func zipRefusal(err error) error {
	var refused *userauth.FolderBuildError
	if !errors.As(err, &refused) {
		return err
	}
	switch refused.Code {
	case "id-used":
		return fmt.Errorf("%w: this --id already names another file or a published version; use a new --id", err)
	case "context-changed":
		return fmt.Errorf("%w: the builder node has no upload context for this ZIP, or the context or build policy changed while it was sent", err)
	case "stale-id":
		return fmt.Errorf("%w: the context or build policy changed, or the upload expired, since this --id sent the file; run it with a new --id", err)
	case "bad-zip":
		return fmt.Errorf("%w: not a ZIP with the context's Dockerfile and safe paths", err)
	case "too-large":
		return fmt.Errorf("%w: the ZIP does not fit the tenant's build cache size, or unpacks to more than the build workspace", err)
	}
	return err
}

// sendContextZIP sends the ZIP at path to the context's builder node and
// returns the change that publishes it as a new version. Sending it again with
// the same ID moves only what the node does not hold.
func sendContextZIP(ctx context.Context, s *session, tenant string, x *control.ImageBuildContextView, path, id string, progress func(userauth.FolderSent, int64)) (change, error) {
	folder, err := imagebuild.ZIPFolder(path)
	if err != nil {
		return change{}, err
	}
	defer folder.Close()
	name := x.Spec.ID
	sent, err := s.Client.SendFolder(ctx, s.Target, s.Stored.Session, userauth.FolderBuildBegin{Tenant: tenant, ID: id, Context: name, Node: x.Spec.Root.Node}, folder, progress)
	if err != nil {
		return change{}, zipRefusal(err)
	}
	saved := *sent.Saved
	return change{Action: "publish-build-zip", Expected: saved.Plan.ContextRevision, Payload: control.ImageBuildZIPPublish{Tenant: tenant, Context: name, Saved: saved}}, nil
}

// zipFinal reports a refusal that the same command would get again.
func zipFinal(err error) bool {
	var refused *userauth.FolderBuildError
	if !errors.As(err, &refused) {
		return false
	}
	switch refused.Code {
	case "id-used", "stale-id", "bad-zip", "too-large":
		return true
	}
	return false
}

// zipVersion is the version a saved publish change makes.
func zipVersion(payload any) string {
	q, ok := payload.(control.ImageBuildZIPPublish)
	if !ok {
		return ""
	}
	id := imagebuild.VersionID(q.Saved.Fact)
	return fmt.Sprintf("%x", id[:6])
}
