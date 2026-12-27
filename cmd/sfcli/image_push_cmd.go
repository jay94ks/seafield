// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/moby/moby/client"
	"golang.org/x/sys/unix"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/registryarchive"
	"github.com/jay94ks/seafield/internal/registryclient"
	"github.com/jay94ks/seafield/internal/userauth"
)

// sfcli image push: one image of this computer's container engine into a
// built-in registry, through sfcd. This computer needs no DNS name or
// certificate of the registry.

// localImage splits IMAGE[:TAG] into the name the engine knows, and the
// repository and tag the push takes from it: the path without a registry
// host, as "nginx" for docker.io/library/nginx.
func localImage(image string) (ref, repository, tag string, err error) {
	if image == "" || strings.Contains(image, "@") || strings.HasPrefix(image, "sha256:") {
		return "", "", "", cli.Usagef("%q: name the image by NAME[:TAG], not by digest or ID", image)
	}
	name := image
	tag = "latest"
	if i := strings.LastIndexByte(image, ':'); i > strings.LastIndexByte(image, '/') {
		name, tag = image[:i], image[i+1:]
	}
	repository = name
	if host, rest, ok := strings.Cut(name, "/"); ok && (strings.ContainsAny(host, ".:") || host == "localhost") {
		repository = rest
		if host == "docker.io" || host == "index.docker.io" {
			repository = strings.TrimPrefix(rest, "library/")
		}
	}
	if !registryarchive.ValidTag(tag) {
		return "", "", "", cli.Usagef("%q is not a valid tag", tag)
	}
	return name + ":" + tag, repository, tag, nil
}

// sfcliCache is this command's folder in the user's cache folder.
func sfcliCache() (string, error) {
	cache, err := os.UserCacheDir()
	return filepath.Join(cache, "sfcli"), err
}

// spoolImage saves ref from the container engine into a file of the user's
// cache folder. The file is unlinked as soon as it exists, so its space is
// freed however this process ends; closing it frees it too.
func spoolImage(ctx context.Context, ref string) (*os.File, int64, error) {
	engine, err := client.New(client.FromEnv)
	if err != nil {
		return nil, 0, fmt.Errorf("container engine: %w", err)
	}
	defer engine.Close()
	info, err := engine.ImageInspect(ctx, ref)
	if err != nil {
		return nil, 0, fmt.Errorf("container engine: %s: %w", ref, err)
	}
	dir, err := sfcliCache()
	if err != nil {
		return nil, 0, err
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return nil, 0, err
	}
	// The archive holds the layers and a little tar and JSON around them.
	need := info.Size + info.Size/10 + 16<<20
	var fs unix.Statfs_t
	if err = unix.Statfs(dir, &fs); err != nil {
		return nil, 0, fmt.Errorf("%s: %w", dir, err)
	}
	if free := int64(fs.Bavail) * int64(fs.Bsize); free < need {
		return nil, 0, fmt.Errorf("%s needs %s for a temporary copy of %s and has %s free (XDG_CACHE_HOME picks another place)", dir, cli.Size(need), ref, cli.Size(free))
	}
	file, err := os.CreateTemp(dir, "image-push-*.tar")
	if err != nil {
		return nil, 0, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = file.Close()
		}
	}()
	if err = os.Remove(file.Name()); err != nil {
		return nil, 0, err
	}
	stream, err := engine.ImageSave(ctx, []string{ref})
	if err != nil {
		return nil, 0, fmt.Errorf("container engine: save %s: %w", ref, err)
	}
	defer stream.Close()
	size, err := io.Copy(file, stream)
	if err != nil {
		return nil, 0, fmt.Errorf("save %s to %s: %w", ref, dir, err)
	}
	ok = true
	return file, size, nil
}

// imagePusher is one push stream; userauth.RegistryPushClient is the real one.
type imagePusher interface {
	Have(digest string) (bool, error)
	PutBlob(digest string, size int64, body io.Reader) error
	Resumable() bool
	OpenUpload(digest string, size int64, id string) (string, int64, error)
	FinishUpload(id, digest string, offset, size int64, body io.Reader) error
	PutManifest(ref, mediaType string, raw []byte) (string, error)
	Close() error
}

// sendImage sends the blobs the registry lacks, then the manifest under tag.
func sendImage(p imagePusher, image *registryarchive.SaveImage, tag string, uploads uploadNotes, progress io.Writer) error {
	for _, blob := range image.Blobs {
		have, err := p.Have(blob.Digest)
		if err != nil {
			return err
		}
		if have {
			fmt.Fprintf(progress, "%s  %s  already there\n", blob.Digest[:19], cli.Size(blob.Size))
			continue
		}
		body := blob.Open()
		err = sendBlob(p, blob, body, uploads, progress)
		_ = body.Close()
		if err != nil {
			return fmt.Errorf("blob %s: %w", blob.Digest, err)
		}
	}
	stored, err := p.PutManifest(tag, string(image.MediaType), image.Manifest)
	if err != nil {
		return fmt.Errorf("manifest: %w", err)
	}
	if stored != image.Digest {
		return fmt.Errorf("the registry stored %s for a manifest of %s", stored, image.Digest)
	}
	return p.Close()
}

// sendBlob sends one blob. One larger than a piece goes resumably when the
// node can: its upload is noted before the first byte, and a later run
// continues where the registry stopped.
func sendBlob(p imagePusher, blob registryarchive.SaveBlob, body io.Reader, uploads uploadNotes, progress io.Writer) error {
	if !p.Resumable() || blob.Size <= registryclient.UploadPiece {
		fmt.Fprintf(progress, "%s  %s  sending\n", blob.Digest[:19], cli.Size(blob.Size))
		return p.PutBlob(blob.Digest, blob.Size, body)
	}
	id, offset, err := p.OpenUpload(blob.Digest, blob.Size, uploads.read(blob.Digest))
	if err != nil {
		return err
	}
	uploads.write(blob.Digest, id)
	if offset > 0 {
		fmt.Fprintf(progress, "%s  %s  sending from %s\n", blob.Digest[:19], cli.Size(blob.Size), cli.Size(offset))
		// The same content compresses to the same bytes, so what is there
		// is read past.
		if _, err = io.CopyN(io.Discard, body, offset); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(progress, "%s  %s  sending\n", blob.Digest[:19], cli.Size(blob.Size))
	}
	if err = p.FinishUpload(id, blob.Digest, offset, blob.Size, body); err != nil {
		return err
	}
	uploads.remove(blob.Digest)
	return nil
}

// uploadNotes keeps the upload ID of each blob that is on its way, in dir,
// for one registry repository. Losing a note only sends that blob again.
type uploadNotes struct{ dir, scope string }

func (n uploadNotes) path(digest string) string {
	sum := sha256.Sum256([]byte(n.scope + "\x00" + digest))
	return filepath.Join(n.dir, "upload-"+hex.EncodeToString(sum[:]))
}

func (n uploadNotes) read(digest string) string {
	raw, err := os.ReadFile(n.path(digest))
	if err != nil || !registryclient.ValidUploadID(string(raw)) {
		return ""
	}
	return string(raw)
}

func (n uploadNotes) write(digest, id string) {
	if os.MkdirAll(n.dir, 0o700) == nil {
		_ = os.WriteFile(n.path(digest), []byte(id), 0o600)
	}
}

func (n uploadNotes) remove(digest string) { _ = os.Remove(n.path(digest)) }

func imagePushCommand(g *globals) *cli.Command {
	var registry, repository string
	var dryRun bool
	return &cli.Command{
		Name:  "push",
		Args:  "IMAGE[:TAG] --registry NAME",
		Short: "Send an image of this computer's Docker into a built-in registry",
		Long: `Reads IMAGE from the container engine on this computer (DOCKER_HOST picks
another one) and sends it into the registry through sfcd, so this computer
needs no DNS name or certificate of the registry. The repository is IMAGE's
path without a registry host unless --repository says otherwise, and the tag
is IMAGE's (latest when it has none). A temporary copy of the image is kept
in the user's cache folder while the command runs. Layers the registry
already has are not sent again, so running the same command after an
interruption continues it. A tag that already points at another image is
shown, with the apps that use it, and moves only after you confirm.
--dry-run shows the plan only.`,
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&registry, "registry", "", "built-in registry `NAME` (required)")
			fs.StringVar(&repository, "repository", "", "`repository` in the registry")
			fs.BoolVar(&dryRun, "dry-run", false, "show what would change and send nothing")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			arg, err := oneArgument(args, "IMAGE[:TAG]")
			if err != nil {
				return err
			}
			if registry == "" {
				return cli.Usagef("--registry NAME is required")
			}
			id, err := oneName([]string{registry}, "registry name")
			if err != nil {
				return err
			}
			ref, repo, tag, err := localImage(arg)
			if err != nil {
				return err
			}
			if repository != "" {
				repo = repository
			}
			if !registryarchive.ValidRepository(repo) {
				return cli.Usagef("%q is not a valid repository; name one with --repository", repo)
			}
			tenant, err := g.Tenant(s, true)
			if err != nil {
				return err
			}
			lookup, cancel := g.Deadline(c)
			row, err := findRegistryRow(lookup, s, tenant, id)
			cancel()
			if err != nil {
				return err
			}
			file, size, err := spoolImage(c.Ctx, ref)
			if err != nil {
				return err
			}
			defer file.Close()
			image, err := registryarchive.ReadSave(file, size)
			if err != nil {
				return err
			}
			if err = imageFits(row, image); err != nil {
				return err
			}
			current, err := currentTag(c, g, s, tenant, id, repo, tag)
			if err != nil {
				return err
			}
			change := registryarchive.Change{Entry: registryarchive.Entry{Repository: repo, Tag: tag, Digest: image.Digest, MediaType: image.MediaType}, Current: current}
			plan := []registryarchive.Change{change}
			used, err := importUsages(c, g, s, tenant, row.Spec.Authority, plan)
			if err != nil {
				return err
			}
			if err = cli.Print(c.Out, g.output.Format(), plan, func() cli.Rows {
				t := cli.Rows{Header: []string{"image", "action", "digest", "now", "used by"}}
				t.Add(change.String(), change.Action(), change.Digest, change.Current, strings.Join(used[change.String()], ", "))
				return t
			}); err != nil {
				return err
			}
			var total int64
			for _, b := range image.Blobs {
				total += b.Size
			}
			fmt.Fprintf(c.Err, "%s is %s: %d blobs, %s; the temporary copy takes %s.\n", ref, image.Platform, len(image.Blobs), cli.Size(total), cli.Size(size))
			if change.Action() == "same" {
				fmt.Fprintln(c.Err, "The tag already points at this image; nothing to send.")
				return nil
			}
			if dryRun {
				return nil
			}
			if change.Action() == "move" {
				fmt.Fprintln(c.Err, "The tag moves to another image. Apps that use it get the new image on their next deploy or restart.")
				if err = g.Prompter(c).Confirm("Move it?"); err != nil {
					return err
				}
			}
			stored := s.fresh(c.Ctx)
			p, err := s.Client.OpenRegistryPush(c.Ctx, s.Target, stored.Session, userauth.RegistryPushTarget{Tenant: tenant, Registry: id, Repository: repo})
			if err != nil {
				return err
			}
			cache, err := sfcliCache()
			if err != nil {
				_ = p.Close()
				return err
			}
			if err = sendImage(p, image, tag, uploadNotes{dir: cache, scope: row.Spec.Authority + "/" + repo}, c.Err); err != nil {
				_ = p.Close()
				return pushFailed(err, id)
			}
			fmt.Fprintf(c.Out, "pushed %s/%s:%s %s\n", row.Spec.Authority, repo, tag, image.Digest)
			return nil
		}),
	}
}

// pushFailed words a push that stopped: running it again continues it, except
// when the registry has no room for more records.
func pushFailed(err error, registry string) error {
	if remote := (*userauth.Error)(nil); errors.As(err, &remote) && remote.Cause != nil && remote.Cause.Error() == "registry RECORDS_FULL" {
		return fmt.Errorf("registry %s is at its limit of upload and blob records (two per blob, about 8000 blobs): delete the tags that are not needed, run 'sfcli registry gc %s', then push again: %w", registry, registry, err)
	}
	return fmt.Errorf("%w (run the same command again to continue)", err)
}

func oneArgument(args []string, what string) (string, error) {
	if len(args) != 1 {
		return "", cli.Usagef("needs one %s", what)
	}
	return args[0], nil
}

// imageFits refuses an image larger than the registry before anything is
// sent. The registry still refuses a push that does not fit what it holds.
func imageFits(row control.RegistryView, image *registryarchive.SaveImage) error {
	var total int64
	for _, b := range image.Blobs {
		total += b.Size
	}
	limits := row.Spec.Blobs
	if total > limits.TotalBytes || len(image.Blobs) > limits.Records {
		return fmt.Errorf("the image holds %s in %d blobs; registry %s holds at most %s in %d", cli.Size(total), len(image.Blobs), row.Spec.ID, cli.Size(limits.TotalBytes), limits.Records)
	}
	return nil
}

// currentTag is the digest the tag points at now, "" when there is none.
func currentTag(c *cli.Context, g *globals, s *session, tenant, id, repository, tag string) (string, error) {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	page, err := readCatalogue(ctx, s, tenant, control.RegistryCatalogueQuery{Kind: "managed", ID: id, Repository: repository})
	if errors.Is(err, catalogueCode("NOT_FOUND")) {
		return "", nil // no image was ever pushed to this repository
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w", repository, err)
	}
	for _, m := range page.Images {
		if m.Reference == tag {
			return m.Digest, nil
		}
	}
	return "", nil
}
