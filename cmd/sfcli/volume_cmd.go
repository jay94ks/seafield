// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// The volume group of devel/design/cli-and-formats.md. A volume is named
// APP/VOLUME; a volume registered on a node directory with `volume register`
// belongs to the tenant and is named VOLUME alone.

func volumeCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "volume",
		Short: "Volumes: list, create, back up, restore, move, archive and copy files",
		Long: `Volumes hold app data on one node. An app volume is named APP/VOLUME;
a volume registered on an existing node directory belongs to the tenant
and is named VOLUME.`,
		Sub: []*cli.Command{
			volumeListCommand(g),
			volumeShowCommand(g),
			volumeUsageCommand(g),
			volumeUsersCommand(g),
			volumeCreateCommand(g),
			volumeDeleteCommand(g),
			volumeResizeCommand(g),
			volumeRegisterCommand(g),
			volumeUnregisterCommand(g),
			volumeBackupCommand(g),
			volumeRestoreCommand(g),
			volumeMoveCommand(g),
			volumeArchiveCommand(g),
			volumeUnarchiveCommand(g),
			volumeFilesCommand(g),
		},
	}
}

// volumeRef is a volume name on the command line: APP/VOLUME, or VOLUME for
// a tenant volume.
type volumeRef struct{ App, ID string }

func (r volumeRef) String() string {
	if r.App == "" {
		return r.ID
	}
	return r.App + "/" + r.ID
}

func parseVolumeRef(s string, appRequired bool) (volumeRef, error) {
	app, id, found := strings.Cut(s, "/")
	if !found {
		app, id = "", s
	}
	if !lifecycle.ValidID(id) || found && !lifecycle.ValidID(app) {
		return volumeRef{}, cli.Usagef("%q is not a volume name; use APP/VOLUME or VOLUME (lower-case letters, digits and '-')", s)
	}
	if appRequired && app == "" {
		return volumeRef{}, cli.Usagef("%q needs its app: use APP/VOLUME", s)
	}
	return volumeRef{App: app, ID: id}, nil
}

func (r volumeRef) selector() control.VolumeSelector {
	return control.VolumeSelector{App: r.App, ID: r.ID}
}

func (r volumeRef) is(scope volumes.Scope) bool { return scope.App == r.App && scope.ID == r.ID }

func volumeName(scope volumes.Scope) string { return volumeRef{App: scope.App, ID: scope.ID}.String() }

// volumeArgs opens the session and reads the single volume argument.
func (g *globals) volumeSession(c *cli.Context, args []string, n int, usage string) (*session, string, error) {
	if len(args) != n {
		return nil, "", cli.Usagef("%s", usage)
	}
	s, err := g.open(c)
	if err != nil {
		return nil, "", err
	}
	tenant, err := g.Tenant(s, true)
	if err != nil {
		s.Close()
		return nil, "", err
	}
	return s, tenant, nil
}

// readVolumes reads every page of the tenant's volumes ("" with --all) from
// one catalog revision and returns them with the module epoch.
func readVolumes(ctx context.Context, s *session, tenant string) ([]control.VolumeView, uint64, error) {
	var out []control.VolumeView
	var root, epoch uint64
	after := ""
	for {
		reply, err := s.Client.VolumePage(ctx, s.Target, s.Stored.Session, tenant, after)
		if err != nil {
			return nil, 0, err
		}
		if root != 0 && reply.RootRevision != root {
			return nil, 0, errors.New("the volume list changed while it was read; try again")
		}
		root, epoch = reply.RootRevision, reply.ModuleEpoch
		last := after
		for _, v := range reply.Items {
			if v.Scope.Cluster != s.Client.Cluster || tenant != "" && v.Scope.Tenant != tenant || v.Key <= last || len(out) >= 4096 {
				return nil, 0, sfcp.ErrAdmission
			}
			out = append(out, v)
			last = v.Key
		}
		if reply.Next == "" {
			return out, max(1, epoch), nil
		}
		if last == after || reply.Next != last {
			return nil, 0, sfcp.ErrAdmission
		}
		after = last
	}
}

func findVolumeView(ctx context.Context, s *session, tenant string, ref volumeRef) (control.VolumeView, uint64, error) {
	all, epoch, err := readVolumes(ctx, s, tenant)
	if err != nil {
		return control.VolumeView{}, 0, err
	}
	for _, v := range all {
		if ref.is(v.Scope) {
			return v, epoch, nil
		}
	}
	return control.VolumeView{}, 0, fmt.Errorf("volume %s not found in tenant %s", ref, tenant)
}

// volumePhaseText is the phase as the list shows it.
func volumePhaseText(v control.VolumeView) string {
	switch {
	case v.KeptBackups == 1:
		return v.Phase + ", 1 backup kept"
	case v.KeptBackups > 1:
		return fmt.Sprintf("%s, %d backups kept", v.Phase, v.KeptBackups)
	}
	return v.Phase
}

// generationFor is the generation a create or register without --generation
// uses: the next one where the name was held before, else 1. Taking a deleted
// volume's name again needs every server to have deleted-name-reuse when the
// volume is node-bound storage made by sfc (always) or has backups.
func (g *globals) generationFor(c *cli.Context, s *session, tenant string, ref volumeRef, registering bool) (uint64, error) {
	ctx, cancel := g.Deadline(c)
	list, _, err := readVolumes(ctx, s, tenant)
	cancel()
	if err != nil {
		return 0, err
	}
	i := slices.IndexFunc(list, func(v control.VolumeView) bool { return ref.is(v.Scope) })
	if i < 0 {
		return 1, nil
	}
	old := list[i]
	switch old.Phase {
	case "Deleted", "Cancelled", "Unregistered":
	default:
		return 1, nil
	}
	if !registering || old.KeptBackups > 0 {
		has, err := g.clusterFeatures(c, s)
		if err != nil {
			return 0, err
		}
		if !has.Has(buildinfo.AppDeletedNameReuseV1) {
			return 0, fmt.Errorf("volume %s was deleted; its name can be taken again once every server has %s", ref, buildinfo.AppDeletedNameReuseV1)
		}
	}
	return old.Scope.Generation + 1, nil
}

// moduleEpoch reads the current management epoch for a new change.
func moduleEpoch(ctx context.Context, s *session) (uint64, error) {
	view, err := s.Client.Whoami(ctx, s.Target, s.Stored.Session)
	if err != nil {
		return 0, err
	}
	return max(1, view.ModuleEpoch), nil
}

// readPublicRows reads every page of one public resource read.
func readPublicRows(ctx context.Context, s *session, method, tenant string, q control.PublicReadQuery) ([]control.PublicReadRow, error) {
	var rows []control.PublicReadRow
	after := ""
	var root uint64
	for {
		page, err := s.Client.PublicRead(ctx, s.Target, s.Stored.Session, method, tenant, q, after)
		if err != nil {
			return nil, err
		}
		if root != 0 && page.RootRevision != root {
			return nil, errors.New("the list changed while it was read; try again")
		}
		root = page.RootRevision
		rows = append(rows, page.Rows...)
		if page.Next == "" {
			return rows, nil
		}
		if page.Next == after || len(rows) > 4096 {
			return nil, sfcp.ErrAdmission
		}
		after = page.Next
	}
}

func volumeSizeText(n uint64) string {
	if n == 0 {
		return ""
	}
	return cli.Size(n).String()
}

func volumeListCommand(g *globals) *cli.Command {
	var all bool
	return &cli.Command{
		Name:  "list",
		Short: "List the tenant's volumes",
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&all, "all", false, "every tenant's volumes (system administrator)")
		},
		Run: func(c *cli.Context, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("list takes no arguments")
			}
			s, err := g.open(c)
			if err != nil {
				return err
			}
			defer s.Close()
			tenant := ""
			if !all {
				if tenant, err = g.Tenant(s, true); err != nil {
					return err
				}
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			list, _, err := readVolumes(ctx, s, tenant)
			if err != nil {
				return err
			}
			if list == nil {
				list = []control.VolumeView{}
			}
			return cli.Print(c.Out, g.output.Format(), list, func() cli.Rows {
				t := cli.Rows{Header: []string{"name", "node", "phase", "size", "used", "users"}}
				if all {
					t.Header = append([]string{"tenant"}, t.Header...)
				}
				for _, v := range list {
					used := ""
					if v.UsedBytes != nil {
						used = cli.Size(*v.UsedBytes).String()
					}
					phase := volumePhaseText(v)
					if v.Waiting != "" {
						phase += ": " + v.Waiting
					}
					row := []any{volumeName(v.Scope), v.Owner.Node, phase, volumeSizeText(v.CapacityBytes), used, v.Consumers}
					if all {
						row = append([]any{v.Scope.Tenant}, row...)
					}
					t.Add(row...)
				}
				return t
			})
		},
	}
}

func volumeShowCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "show",
		Args:  "NAME",
		Short: "Show one volume",
		Run: func(c *cli.Context, args []string) error {
			ref, err := volumeArg(args, 1, "show needs one volume name", false)
			if err != nil {
				return err
			}
			s, tenant, err := g.volumeSession(c, args, 1, "show needs one volume name")
			if err != nil {
				return err
			}
			defer s.Close()
			ctx, cancel := g.Deadline(c)
			defer cancel()
			v, _, err := findVolumeView(ctx, s, tenant, ref)
			if err != nil {
				return err
			}
			return cli.Print(c.Out, g.output.Format(), v, nil)
		},
	}
}

func volumeUsageCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "usage",
		Args:  "APP/VOLUME|VOLUME",
		Short: "Measure how much space a volume uses now",
		Long:  "Asks the node that holds the volume to measure it. The result is a measurement, not a quota. A registered volume has no app: use its name alone.",
		Run: func(c *cli.Context, args []string) error {
			ref, err := volumeArg(args, 1, "usage needs one volume name", false)
			if err != nil {
				return err
			}
			s, tenant, err := g.volumeSession(c, args, 1, "usage needs one volume name")
			if err != nil {
				return err
			}
			defer s.Close()
			ctx, cancel := g.Deadline(c)
			defer cancel()
			reply, err := s.Client.VolumeUsage(ctx, s.Target, s.Stored.Session, tenant, ref.selector())
			if err != nil {
				return err
			}
			return cli.Print(c.Out, g.output.Format(), reply.Usage, nil)
		},
	}
}

func volumeUsersCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "users",
		Args:  "NAME",
		Short: "List the services and containers that use a volume",
		Run: func(c *cli.Context, args []string) error {
			ref, err := volumeArg(args, 1, "users needs one volume name", false)
			if err != nil {
				return err
			}
			s, tenant, err := g.volumeSession(c, args, 1, "users needs one volume name")
			if err != nil {
				return err
			}
			defer s.Close()
			ctx, cancel := g.Deadline(c)
			defer cancel()
			rows, err := readPublicRows(ctx, s, "volume-users", tenant, control.PublicReadQuery{Name: ref.ID, App: ref.App})
			if err != nil {
				return err
			}
			users := []control.PublicResourceUser{}
			for _, r := range rows {
				if r.User != nil {
					users = append(users, *r.User)
				}
			}
			return cli.Print(c.Out, g.output.Format(), users, func() cli.Rows {
				t := cli.Rows{Header: []string{"kind", "app", "service", "node", "desired", "observed"}}
				for _, u := range users {
					owner := u.Service
					if u.Standalone != "" {
						owner = u.Standalone
					}
					t.Add(u.Kind, u.App, owner, u.Node, u.Desired, u.Observed)
				}
				return t
			})
		},
	}
}

// confirm prints what will change and asks. With --dry-run it stops there.
func (g *globals) confirm(c *cli.Context, f *changeFlags, impact string) (bool, error) {
	fmt.Fprintln(c.Err, impact)
	if f.dryRun {
		return false, nil
	}
	return true, g.Prompter(c).Confirm("Go ahead?")
}

// volumeChange sends one volume change and, unless --no-wait, follows it
// until the server reports the volume, backup or restore finished. The
// server accepting a change and the change finishing are printed apart.
func (g *globals) volumeChange(c *cli.Context, s *session, f *changeFlags, summary, action string, expected, epoch uint64, payload any) error {
	id := f.id.Get()
	expected = f.expect(expected)
	if err := sendResult(g.send(c, s, change{Kind: "volume", Summary: summary, ID: id, Action: action, Expected: expected, Epoch: epoch, Payload: payload, Async: true})); err != nil {
		return err
	}
	fmt.Fprintf(c.Err, "Accepted as operation %s.\n", id)
	if f.noWait {
		fmt.Fprintf(c.Err, "Not waiting. Check it with 'sfcli op show %s'.\n", id)
		return nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	last := ""
	for {
		s.fresh(c.Ctx) // the wait can outlive the 30-minute CLI session
		ctx, cancel := g.Deadline(c)
		p, err := volumeProgress(ctx, s, action, raw)
		cancel()
		if err != nil {
			return cli.ExitError{Code: exitUnknown, Err: fmt.Errorf("%w; the change goes on, check it with 'sfcli op show %s'", err, id)}
		}
		if p.phase != last {
			fmt.Fprintf(c.Err, "  %s\n", p.phase)
			last = p.phase
		}
		if p.final {
			g.settle(id, p.state(), p.phase)
			if !p.ok {
				return cli.ExitError{Code: 3, Err: fmt.Errorf("finished as %s", p.phase)}
			}
			fmt.Fprintln(c.Err, "Done.")
			return nil
		}
		select {
		case <-c.Ctx.Done():
			return cli.ExitError{Code: exitUnknown, Err: fmt.Errorf("stopped waiting; the change goes on, check it with 'sfcli op show %s'", id)}
		case <-time.After(time.Second):
		}
	}
}

// progress is where an accepted volume change stands.
type progress struct {
	phase     string
	final, ok bool
}

func (p progress) state() cli.State {
	switch {
	case !p.final:
		return cli.Accepted
	case p.ok:
		return cli.Done
	}
	return cli.Failed
}

// volumeProgress reads the volume, backup or restore a change works on and
// says whether the change has finished. raw is the change's payload.
func volumeProgress(ctx context.Context, s *session, action string, raw []byte) (progress, error) {
	switch action {
	case "begin-volume-create", "register-fixed-volume", "delete-volume", "unregister-fixed-volume", "cancel-volume-create":
		var scope volumes.Scope
		switch action {
		case "begin-volume-create":
			var q control.VolumeCreate
			err := json.Unmarshal(raw, &q)
			scope = q.Scope
			if err != nil {
				return progress{}, err
			}
		case "register-fixed-volume":
			var q control.VolumeFixedRegister
			err := json.Unmarshal(raw, &q)
			scope = q.Scope
			if err != nil {
				return progress{}, err
			}
		default:
			if err := json.Unmarshal(raw, &scope); err != nil {
				return progress{}, err
			}
		}
		all, _, err := readVolumes(ctx, s, scope.Tenant)
		if err != nil {
			return progress{}, err
		}
		create := action == "begin-volume-create" || action == "register-fixed-volume"
		for _, v := range all {
			if v.Scope.App != scope.App || v.Scope.ID != scope.ID {
				continue
			}
			switch {
			case create && v.Phase == "Ready":
				return progress{v.Phase, true, true}, nil
			case !create && v.Phase == "Deleted":
				return progress{v.Phase, true, true}, nil
			case v.Phase == "Failed" || v.Phase == "Cancelled":
				return progress{v.Phase, true, action == "cancel-volume-create"}, nil
			}
			return progress{v.Phase, false, false}, nil
		}
		return progress{"gone", true, !create}, nil
	case "delete-retained-volume":
		var q control.VolumeMoveSelection
		if err := json.Unmarshal(raw, &q); err != nil {
			return progress{}, err
		}
		v, _, err := findVolumeView(ctx, s, q.Scope.Tenant, volumeRef{App: q.Scope.App, ID: q.Scope.ID})
		if err != nil {
			return progress{}, err
		}
		for _, r := range v.Retained {
			if r.Move == q.ID {
				return progress{"old copy " + r.State, r.State == "removed", true}, nil
			}
		}
		return progress{"old copy removed", true, true}, nil
	case "cancel-volume-move":
		var q control.VolumeMoveSelection
		if err := json.Unmarshal(raw, &q); err != nil {
			return progress{}, err
		}
		v, _, err := findVolumeView(ctx, s, q.Scope.Tenant, volumeRef{App: q.Scope.App, ID: q.Scope.ID})
		if err != nil {
			return progress{}, err
		}
		if v.Phase == "Moving" && v.MoveID == q.ID {
			return progress{fmt.Sprintf("cancelling (%s)", v.MovePhase), false, false}, nil
		}
		return progress{"move cancelled; volume is " + v.Phase, true, true}, nil
	case "begin-volume-backup", "cancel-volume-backup", "delete-volume-backup":
		var q control.VolumeBackupSelection
		if err := json.Unmarshal(raw, &q); err != nil {
			return progress{}, err
		}
		want := map[string]string{"begin-volume-backup": "Ready", "cancel-volume-backup": "Cancelled", "delete-volume-backup": "Deleted"}[action]
		b, err := findVolumeBackupView(ctx, s, q.Scope.Tenant, volumeRef{App: q.Scope.App, ID: q.Scope.ID}, q.ID)
		if err != nil {
			if want == "Deleted" {
				return progress{"gone", true, true}, nil
			}
			return progress{}, err
		}
		switch b.Phase {
		case want:
			return progress{b.Phase, true, true}, nil
		case "Failed", "Cancelled", "Deleted", "Ready":
			if b.Failure != "" {
				return progress{b.Phase + ": " + b.Failure, true, false}, nil
			}
			return progress{b.Phase, true, false}, nil
		}
		return progress{b.Phase, false, false}, nil
	case "begin-volume-restore", "cancel-volume-restore":
		var q control.VolumeRestoreSelection
		if err := json.Unmarshal(raw, &q); err != nil {
			return progress{}, err
		}
		want := "Restored"
		if action == "cancel-volume-restore" {
			want = "Cancelled"
		}
		all, err := readVolumeRestoreViews(ctx, s, q.Backup.Scope.Tenant)
		if err != nil {
			return progress{}, err
		}
		for _, j := range all {
			if j.ID != q.ID || j.Backup != q.Backup {
				continue
			}
			switch j.Phase {
			case want:
				return progress{j.Phase, true, true}, nil
			case "Restored", "Cancelled", "Failed":
				return progress{j.Phase, true, false}, nil
			}
			return progress{j.Phase, false, false}, nil
		}
		return progress{}, fmt.Errorf("restore %s not found", q.ID)
	case "archive-volume", "cancel-volume-archive", "unarchive-volume", "discard-volume-archive":
		return archiveProgress(ctx, s, action, raw)
	}
	return progress{}, fmt.Errorf("%s is not a volume change", action)
}

func init() {
	opKinds["volume"] = func(g *globals) cli.Handler {
		h := changeHandler(g, nil, true)
		follow := func(call func(*cli.Context, cli.Op) (cli.State, string, error)) func(*cli.Context, cli.Op) (cli.State, string, error) {
			return func(c *cli.Context, op cli.Op) (cli.State, string, error) {
				st, detail, err := call(c, op)
				if err != nil || st != cli.Accepted {
					return st, detail, err
				}
				s, err := g.opSession(c, op)
				if err != nil {
					return "", "", err
				}
				defer s.Close()
				record, err := userauth.LoadOperation(s.Home, s.Client, s.Stored.Session, op.ID)
				if err != nil {
					return "", "", err
				}
				ctx, cancel := g.Deadline(c)
				defer cancel()
				p, err := volumeProgress(ctx, s, record.Operation.Change.Action, record.Operation.Change.Payload)
				if err != nil {
					return "", "", err
				}
				return p.state(), p.phase, nil
			}
		}
		return cli.Handler{Show: follow(h.Show), Resume: follow(h.Resume)}
	}
}

type volumeCreateFlags struct {
	changeFlags
	node       string
	uid, gid   uint
	mode       string
	generation uint64
	size       cli.Size
}

func (f *volumeCreateFlags) creation(cluster [32]byte, tenant string, ref volumeRef) (control.VolumeCreate, error) {
	q := control.VolumeCreate{Scope: volumes.Scope{Cluster: cluster, Tenant: tenant, App: ref.App, ID: ref.ID, Generation: f.generation}, Node: f.node, UID: uint32(f.uid), GID: uint32(f.gid), CapacityBytes: uint64(f.size), QuotaMode: "observe"}
	if !lifecycle.ValidID(f.node) {
		return q, cli.Usagef("--node SERVER is required")
	}
	if f.uid == 0 || f.uid >= 1<<32-1 || f.gid == 0 || f.gid >= 1<<32-1 {
		return q, cli.Usagef("--uid and --gid are required and must not be 0 (root)")
	}
	mode, err := strconv.ParseUint(f.mode, 8, 32)
	if err != nil || mode&0700 != 0700 || mode&^uint64(0770) != 0 {
		return q, cli.Usagef("--mode must give the owner rwx and nothing to others, such as 0750")
	}
	q.Mode = uint32(mode)
	if f.size > 1<<40 {
		return q, cli.Usagef("--size is at most 1TiB")
	}
	return q, nil
}

func volumeCreateCommand(g *globals) *cli.Command {
	var f volumeCreateFlags
	return &cli.Command{
		Name:  "create",
		Args:  "APP/VOLUME",
		Short: "Create an empty volume on a node",
		Long: `Creates an empty volume for an app on one node. Data files belong to
--uid and --gid, which must not be root. --size reserves space in the
tenant's budget; it is not a filesystem quota.`,
		Flags: func(fs *flag.FlagSet) {
			f.register(fs, true, true)
			fs.StringVar(&f.node, "node", "", "`node` that holds the data")
			fs.UintVar(&f.uid, "uid", 0, "owner user ID of the data (not 0)")
			fs.UintVar(&f.gid, "gid", 0, "owner group ID of the data (not 0)")
			fs.StringVar(&f.mode, "mode", "0750", "permission `bits` of the data directory")
			fs.Uint64Var(&f.generation, "generation", 0, "generation `number` (default: 1, or the next one for a deleted volume's name)")
			fs.Var(&f.size, "size", "space to reserve, such as 2GiB")
		},
		Run: func(c *cli.Context, args []string) error {
			ref, err := volumeArg(args, 1, "create needs one volume name APP/VOLUME", true)
			if err != nil {
				return err
			}
			if _, err = f.creation([32]byte{}, "", ref); err != nil {
				return err
			}
			s, tenant, err := g.volumeSession(c, args, 1, "create needs one volume name APP/VOLUME")
			if err != nil {
				return err
			}
			defer s.Close()
			if f.generation == 0 {
				if f.generation, err = g.generationFor(c, s, tenant, ref, false); err != nil {
					return err
				}
			}
			q, err := f.creation(s.Client.Cluster, tenant, ref)
			if err != nil {
				return err
			}
			ok, err := g.confirm(c, &f.changeFlags, fmt.Sprintf("Create volume %s on %s in tenant %s (owner %d:%d, mode %04o, size %s).", ref, q.Node, tenant, q.UID, q.GID, q.Mode, orNone(volumeSizeText(q.CapacityBytes))))
			if !ok || err != nil {
				return err
			}
			ctx, cancel := g.Deadline(c)
			err = checkCreateBudget(ctx, s, tenant, q.Node, q.CapacityBytes)
			cancel()
			if err != nil {
				return err
			}
			ctx, cancel = g.Deadline(c)
			epoch, err := moduleEpoch(ctx, s)
			cancel()
			if err != nil {
				return err
			}
			return g.volumeChange(c, s, &f.changeFlags, "volume create "+ref.String(), "begin-volume-create", 0, epoch, q)
		},
	}
}

// checkCreateBudget says before sending what the server would only refuse:
// once a server has a volume budget (the node-wide one, or the tenant's own),
// every new volume there needs --size, and a --size needs the node-wide
// budget. A tenant without its own budget shares the node-wide one. The
// tenant read carries the node-wide state only on the tenant's own row; with
// no such row the cluster rows are read, and when this session cannot read
// them sfcd's typed refusal says it instead.
func checkCreateBudget(ctx context.Context, s *session, tenant, node string, size uint64) error {
	node, err := s.nodeID(ctx, node)
	if err != nil {
		return err
	}
	rows, err := readPublicRows(ctx, s, "volume-backup-limits", tenant, control.PublicReadQuery{Node: node})
	if err != nil {
		return err
	}
	var own *control.PublicBackupLimit
	for _, r := range rows {
		if r.BackupLimit != nil && r.BackupLimit.Tenant == tenant && r.BackupLimit.Node == node {
			own = r.BackupLimit
		}
	}
	tenantBudget := own != nil && own.Original != nil
	clusterBudget, known := own != nil && own.GlobalOriginal, own != nil
	if own == nil {
		// Any failure here (most often: not a system administrator) only
		// leaves the check to sfcd.
		if global, err := readPublicRows(ctx, s, "volume-backup-limits", "", control.PublicReadQuery{Node: node}); err == nil {
			known = true
			for _, r := range global {
				if r.BackupLimit != nil && r.BackupLimit.Tenant == "" && r.BackupLimit.Node == node && r.BackupLimit.Original != nil {
					clusterBudget = true
				}
			}
		}
	}
	switch {
	case size == 0 && (tenantBudget || clusterBudget):
		return fmt.Errorf("%s has a volume budget, so a new volume there needs --size", node)
	case size != 0 && known && !clusterBudget:
		return fmt.Errorf("%s has no node-wide volume budget; a system administrator sets one with 'sfcli volume backup limits set --all --node %s --volume-size SIZE --volumes N', or leave out --size", node, node)
	}
	return nil
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func creationPendingPhase(phase string) bool { return phase == "Reserved" || phase == "Creating" }

func volumeDeleteCommand(g *globals) *cli.Command {
	var f changeFlags
	var retained string
	return &cli.Command{
		Name:  "delete",
		Args:  "APP/VOLUME",
		Short: "Delete an app volume and its data",
		Long: `Deletes the volume and its data. A volume that is still being created is
cancelled instead. With --retained MOVE only the old copy that a finished
move left on the source node is deleted; the volume stays.`,
		Flags: func(fs *flag.FlagSet) {
			f.register(fs, true, true)
			fs.StringVar(&retained, "retained", "", "delete only the old source copy left by this `move`")
		},
		Run: func(c *cli.Context, args []string) error {
			ref, err := volumeArg(args, 1, "delete needs one volume name APP/VOLUME", true)
			if err != nil {
				return err
			}
			if retained != "" && !lifecycle.ValidID(retained) {
				return cli.Usagef("--retained needs a move ID")
			}
			s, tenant, err := g.volumeSession(c, args, 1, "delete needs one volume name APP/VOLUME")
			if err != nil {
				return err
			}
			defer s.Close()
			ctx, cancel := g.Deadline(c)
			v, epoch, err := findVolumeView(ctx, s, tenant, ref)
			cancel()
			if err != nil {
				return err
			}
			action, expected, impact := "delete-volume", v.Revision, fmt.Sprintf("Delete volume %s on %s and all its data.", ref, v.Owner.Node)
			var payload any = v.Scope
			switch {
			case retained != "":
				action, payload = "delete-retained-volume", control.VolumeMoveSelection{Scope: v.Scope, ID: retained}
				impact = fmt.Sprintf("Delete the old copy of %s left on the source node by move %s. The volume itself stays.", ref, retained)
			case creationPendingPhase(v.Phase):
				action, expected = "cancel-volume-create", v.CreateRevision
				impact = fmt.Sprintf("Cancel creating volume %s on %s.", ref, v.Owner.Node)
			case v.Consumers > 0:
				impact += fmt.Sprintf(" %d service(s) still use it; the server refuses while they do.", v.Consumers)
			}
			ok, err := g.confirm(c, &f, impact)
			if !ok || err != nil {
				return err
			}
			return g.volumeChange(c, s, &f, "volume delete "+ref.String(), action, expected, epoch, payload)
		},
	}
}

func volumeRegisterCommand(g *globals) *cli.Command {
	var f changeFlags
	var node, storage, path string
	var rootGeneration, generation uint64
	var size cli.Size
	return &cli.Command{
		Name:  "register",
		Args:  "VOLUME",
		Short: "Register an existing directory on a node as a tenant volume",
		Long: `Registers an existing directory under a storage root of a node (see
'sfcli node storage') as a volume of the tenant. The files stay where they
are; unregister keeps them too.

--path is either the directory's absolute path under the root, or a path
relative to the tenant's own directory on that root (<root>/tenants/<tenant>/);
the node creates a missing relative directory. Without --path the volume's
own name is used, so 'volume register data --node n --storage hdd' gives
<root>/tenants/<tenant>/data. A relative path needs a cluster whose members
all have the volume-register-paths feature. If the registration stays in Reserved or
Creating, 'sfcli volume unregister VOLUME' (or 'volume delete') cancels it.`,
		Flags: func(fs *flag.FlagSet) {
			f.register(fs, true, true)
			fs.StringVar(&node, "node", "", "`node` with the directory")
			fs.StringVar(&storage, "storage", "", "storage `root` ID on that node")
			fs.Uint64Var(&rootGeneration, "root-generation", 0, "generation `number` of that storage root registration (default: its current one)")
			fs.StringVar(&path, "path", "", "`directory` under the storage root: absolute, or relative to the tenant's directory (default: the volume name)")
			fs.Uint64Var(&generation, "generation", 0, "volume generation `number` (default: 1, or the next one for a deleted volume's name)")
			fs.Var(&size, "size", "space to reserve, such as 2GiB")
		},
		Run: func(c *cli.Context, args []string) error {
			ref, err := volumeArg(args, 1, "register needs one volume name", false)
			if err != nil {
				return err
			}
			if ref.App != "" {
				return cli.Usagef("a registered directory belongs to the tenant; give VOLUME without an app")
			}
			if path == "" {
				path = ref.ID
			}
			relative := nodestorage.RelativeRegisterPath(path)
			if !lifecycle.ValidID(node) || !lifecycle.ValidID(storage) || relative && !nodestorage.ValidRegisterRel(path) || !relative && nodestorage.ValidateRootPath(path) != nil {
				return cli.Usagef("register needs --node, --storage and a clean --path: absolute, or relative (letters, digits . _ - and / between at most 8 levels, no ..)")
			}
			if size > 1<<40 {
				return cli.Usagef("--size is at most 1TiB")
			}
			s, tenant, err := g.volumeSession(c, args, 1, "register needs one volume name")
			if err != nil {
				return err
			}
			defer s.Close()
			// Without --size the storage says whether a volume there needs one;
			// an older server leaves that out and refuses the change itself.
			if rootGeneration == 0 || size == 0 {
				ctx, cancel := g.Deadline(c)
				root, err := tenantRoot(ctx, s, tenant, node, storage)
				cancel()
				switch {
				case err != nil:
					if rootGeneration == 0 {
						return err
					}
				case size == 0 && root.SizeRequired:
					return cli.Usagef("storage %s on %s has a capacity, so a volume there needs --size", storage, node)
				case rootGeneration == 0:
					rootGeneration = root.Generation
				}
			}
			if generation == 0 {
				if generation, err = g.generationFor(c, s, tenant, ref, true); err != nil {
					return err
				}
			}
			ctx, cancel := g.Deadline(c)
			err = checkCreateBudget(ctx, s, tenant, node, uint64(size))
			cancel()
			if err != nil {
				return err
			}
			q := control.VolumeFixedRegister{Scope: volumes.Scope{Cluster: s.Client.Cluster, Tenant: tenant, ID: ref.ID, Generation: generation}, Node: node, Storage: storage, Path: path, RootGeneration: rootGeneration, CapacityBytes: uint64(size), QuotaMode: "observe"}
			ok, err := g.confirm(c, &f, fmt.Sprintf("Register %s on %s (storage %s) as volume %s of tenant %s.", path, node, storage, ref, tenant))
			if !ok || err != nil {
				return err
			}
			ctx, cancel = g.Deadline(c)
			epoch, err := moduleEpoch(ctx, s)
			cancel()
			if err != nil {
				return err
			}
			return g.volumeChange(c, s, &f, "volume register "+ref.String(), "register-fixed-volume", 0, epoch, q)
		},
	}
}

// tenantRoot reads storage root id on node from the tenant's storage list,
// for register.
func tenantRoot(ctx context.Context, s *session, tenant, node, id string) (control.TenantStorageRoot, error) {
	var none control.TenantStorageRoot
	node, err := s.nodeID(ctx, node)
	if err != nil {
		return none, err
	}
	after := ""
	for pages := 0; pages < 256; pages++ {
		reply, err := s.Client.TenantStoragePage(ctx, s.Target, s.Stored.Session, tenant, node, after)
		if err != nil {
			return none, err
		}
		for _, r := range reply.Items {
			if r.Node == node && r.ID == id && r.Generation != 0 {
				return r, nil
			}
		}
		if after = reply.Next; after == "" {
			return none, fmt.Errorf("no storage %s on %s for tenant %s (see 'sfcli node storage list')", id, node, tenant)
		}
	}
	return none, errors.New("too many storage pages")
}

func volumeUnregisterCommand(g *globals) *cli.Command {
	var f changeFlags
	return &cli.Command{
		Name:  "unregister",
		Args:  "VOLUME",
		Short: "Stop using a registered directory; its files stay",
		Run: func(c *cli.Context, args []string) error {
			ref, err := volumeArg(args, 1, "unregister needs one volume name", false)
			if err != nil {
				return err
			}
			if ref.App != "" {
				return cli.Usagef("%s is an app volume; use 'sfcli volume delete'", ref)
			}
			s, tenant, err := g.volumeSession(c, args, 1, "unregister needs one volume name")
			if err != nil {
				return err
			}
			defer s.Close()
			ctx, cancel := g.Deadline(c)
			v, epoch, err := findVolumeView(ctx, s, tenant, ref)
			cancel()
			if err != nil {
				return err
			}
			action, expected := "unregister-fixed-volume", v.Revision
			var payload any = v.Scope
			impact := fmt.Sprintf("Unregister volume %s on %s. The directory and its files stay on the node.", ref, v.Owner.Node)
			if creationPendingPhase(v.Phase) {
				action, expected = "cancel-volume-create", v.CreateRevision
				impact = fmt.Sprintf("Cancel registering volume %s.", ref)
			}
			ok, err := g.confirm(c, &f, impact)
			if !ok || err != nil {
				return err
			}
			return g.volumeChange(c, s, &f, "volume unregister "+ref.String(), action, expected, epoch, payload)
		},
	}
}

// volumeArg checks the argument count and reads the first argument as a
// volume name, before anything asks for the wallet password.
func volumeArg(args []string, n int, usage string, appRequired bool) (volumeRef, error) {
	if len(args) != n {
		return volumeRef{}, cli.Usagef("%s", usage)
	}
	return parseVolumeRef(args[0], appRequired)
}

// sendResult gives a rejected change exit code 3 and an unknown outcome
// exit code 4.
func sendResult(r *state.Result, err error) error {
	if err != nil && r != nil {
		return cli.ExitError{Code: 3, Err: err}
	}
	return unknown(err)
}
