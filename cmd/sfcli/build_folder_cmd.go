// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/userauth"
)

const buildFolderHelp = `'sfcli build FOLDER -t shop/web:1.2' sends the folder to a builder node,
builds its Dockerfile there and pushes the image to the registry of the
tenant's build policy. The build output goes to standard error and the built
image's reference to standard output.

The files that <Dockerfile>.dockerignore, or else .dockerignore, excludes are
not sent, and the builder node asks only for content it does not hold from
this repository's last build. A send that stops part way is continued by
running the same command again. Stopping the command cancels the build,
unless its image is already being pushed. The build is not listed by
'sfcli build list'.

A folder with the name of a command below is given as ./NAME.`

// buildFolderOptions are the options of 'sfcli build FOLDER'.
type buildFolderOptions struct {
	tags, arguments, platforms repeated
	dockerfile, node           string
}

func (o *buildFolderOptions) register(fs *flag.FlagSet) {
	// The flags are registered again for help; the values given start empty.
	*o = buildFolderOptions{}
	fs.Var(&o.tags, "t", "name the image `REPOSITORY[:TAG]` (repeat for more tags of the same repository; TAG default latest)")
	fs.StringVar(&o.dockerfile, "dockerfile", "Dockerfile", "`path` of the Dockerfile inside the folder")
	fs.Var(&o.arguments, "build-arg", "set the build argument `NAME=VALUE` (repeat); it is not a place for secrets")
	fs.Var(&o.platforms, "platform", "build for `OS/ARCH` (repeat; default: every platform of the build policy)")
	fs.StringVar(&o.node, "node", "", "builder `node`, when the build policy has several")
}

// imageName splits the -t values into one repository and its tags.
func imageName(values []string) (string, []string, error) {
	repository := ""
	var tags []string
	for _, value := range values {
		name, tag := value, "latest"
		if i := strings.LastIndexByte(value, ':'); i > strings.LastIndexByte(value, '/') {
			name, tag = value[:i], value[i+1:]
		}
		if repository != "" && name != repository {
			return "", nil, cli.Usagef("one build pushes one repository: -t %s and %s differ", repository, name)
		}
		repository = name
		if !slices.Contains(tags, tag) {
			tags = append(tags, tag)
		}
	}
	if !(imagebuild.ContextSpec{Repository: repository, Tags: tags, Dockerfile: "Dockerfile"}).ValidImage() || strings.ContainsAny(strings.Join(tags, ""), "{}") {
		return "", nil, cli.Usagef("-t %s is not REPOSITORY[:TAG] without a registry host", strings.Join(values, " -t "))
	}
	return repository, tags, nil
}

func (g *globals) buildFolder(c *cli.Context, s *session, o buildFolderOptions, args []string) error {
	if len(args) == 0 {
		return cli.Usagef("needs FOLDER, or one of the commands of 'sfcli build --help'")
	}
	if len(args) != 1 {
		return cli.Usagef("takes one FOLDER")
	}
	dir := args[0]
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return cli.Usagef("%q is neither a command nor a folder", dir)
	}
	if len(o.tags) == 0 {
		return cli.Usagef("needs -t REPOSITORY[:TAG]")
	}
	repository, tags, err := imageName(o.tags)
	if err != nil {
		return err
	}
	arguments := map[string]string{}
	for _, a := range o.arguments {
		name, value, ok := strings.Cut(a, "=")
		if !ok || name == "" {
			return cli.Usagef("--build-arg takes NAME=VALUE")
		}
		arguments[name] = value
	}
	tenant, err := g.Tenant(s, true)
	if err != nil {
		return err
	}
	ctx, cancel := g.Deadline(c)
	ready, err := folderBuildReady(ctx, s)
	if err == nil && !ready {
		err = folderBuildMissing(ctx, s)
	}
	cancel()
	if err != nil {
		return err
	}
	ctx, cancel = g.Deadline(c)
	policy, err := currentPolicy(ctx, s, tenant)
	cancel()
	if err != nil {
		return err
	}
	if policy == nil {
		return fmt.Errorf("tenant %s has no build policy; set one with 'sfcli build policy set -f build-policy.yaml'", tenant)
	}
	var nodes []string
	for _, n := range policy.Spec.Nodes {
		nodes = append(nodes, n.Node)
	}
	node := o.node
	switch {
	case node == "" && len(nodes) == 1:
		node = nodes[0]
	case node == "":
		return cli.Usagef("the build policy has several builder nodes; choose one with --node: %s", strings.Join(nodes, ", "))
	case !slices.Contains(nodes, node):
		return fmt.Errorf("node %s is not a builder of tenant %s; its build policy names %s", node, tenant, strings.Join(nodes, ", "))
	}
	folder, err := imagebuild.ScanFolder(c.Ctx, dir, o.dockerfile, policy.Spec.WorkspaceBytes)
	if err != nil {
		if errors.Is(err, imagebuild.ErrTooLarge) {
			return fmt.Errorf("the folder is larger than the build workspace of the tenant's policy (%s); exclude files with .dockerignore: %w", cli.Size(policy.Spec.WorkspaceBytes), err)
		}
		return err
	}
	defer folder.Close()
	id := new(cli.IDFlag).Get()
	ctx, stop := context.WithCancel(c.Ctx)
	defer stop()
	sent := false
	progress := func(p userauth.FolderSent, total int64) {
		if !sent && p.Bytes >= total {
			sent = true
			fmt.Fprintf(c.Err, "sent %d files, %s (%s compressed)\n", p.Files, cli.Size(p.Bytes), cli.Size(p.Wire))
		}
	}
	output := &lineEnd{w: c.Err}
	event := func(r userauth.FolderBuildReply) {
		switch r.Code {
		case "waiting":
			output.finish()
			fmt.Fprintf(c.Err, "waiting (at most %s): %s\n", time.Duration(r.Limit)*time.Second, r.Reason)
		case "log":
			if r.Dropped != 0 {
				output.finish()
				fmt.Fprintf(c.Err, "[%s of output dropped]\n", cli.Size(int64(r.Dropped)))
			}
			output.Write(r.Data)
		}
	}
	fmt.Fprintf(c.Err, "build %s: %s on node %s\n", id, dir, node)
	_, result, err := s.Client.BuildFolder(ctx, s.Target, s.fresh(ctx).Session, userauth.FolderBuildBegin{Tenant: tenant, ID: id, Node: node, Repository: repository, Tags: tags, Dockerfile: o.dockerfile, Platforms: o.platforms, Arguments: arguments}, folder, progress, event)
	output.finish()
	if err != nil {
		return folderRefusal(err)
	}
	if result.Code != "OK" {
		if result.Reason != "" {
			return fmt.Errorf("build %s failed: %s (%s)", id, result.Code, result.Reason)
		}
		return fmt.Errorf("build %s failed: %s", id, result.Code)
	}
	fmt.Fprintf(c.Err, "pushed %s:%s\n", repository, strings.Join(tags, ", "))
	fmt.Fprintln(c.Out, result.Image)
	return nil
}

// folderRefusal words a builder node's refusal of a folder build.
func folderRefusal(err error) error {
	var refused *userauth.FolderBuildError
	if !errors.As(err, &refused) {
		return err
	}
	why := ""
	switch refused.Code {
	case "unsupported":
		why = "not every node of the cluster runs a version that builds a local folder"
	case "denied":
		why = "this account may not build for the tenant (it needs registry management), or what was sent does not match what was signed"
	case "no-policy":
		why = "the tenant has no build policy; set one with 'sfcli build policy set -f build-policy.yaml'"
	case "not-builder":
		why = "that node is not a builder of the tenant's build policy"
	case "busy":
		why = "another build of this repository is being sent or built on the node"
	case "too-large":
		why = "the folder does not fit the build workspace or cache size of the tenant's policy"
	case "digest":
		why = "content the builder node held was damaged and has been removed; run the command again"
	case "invalid":
		why = "the builder node does not accept the folder: the Dockerfile must be a regular file, and an ignore file reached by a link must stay inside the folder"
	case "unavailable":
		why = "the builder node cannot be reached or does not run builds; 'sfcli node list' shows each node's build column"
	case "no-state":
		why = "run the command again in a moment; the server's sfcd log has the cause"
	case "storage":
		why = "the builder node could not keep the folder; its sfcd log has the cause"
	default:
		return err
	}
	return fmt.Errorf("%w: %s", err, why)
}

// lineEnd writes build output and ends its last line before other text.
type lineEnd struct {
	w    interface{ Write([]byte) (int, error) }
	open bool
}

func (l *lineEnd) Write(p []byte) (int, error) {
	if len(p) != 0 {
		l.open = p[len(p)-1] != '\n'
	}
	return l.w.Write(p)
}

func (l *lineEnd) finish() {
	if l.open {
		_, _ = l.w.Write([]byte("\n"))
		l.open = false
	}
}
