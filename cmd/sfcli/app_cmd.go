// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cliprofile"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/refusal"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// The app commands run the app flows that the old compose command had
// (compose*.go: plan, upload, approvals, wait, container reads) with the
// session of the new command line. Each command builds the flow's argument
// list; the flows move into these commands in the final cleanup.

// composeFlow runs one compose flow in the session's tenant. Its JSON goes
// to out and its reasons to c.Err; a non-zero exit becomes cli.ExitError
// with the same code (4: the outcome is not known yet).
func (g *globals) composeFlow(ctx context.Context, c *cli.Context, s *session, out io.Writer, args ...string) error {
	tenant, err := g.Tenant(s, true)
	if err != nil {
		return err
	}
	args = append([]string{"--tenant", tenant}, args...)
	if code := runComposeDefaults(ctx, args, s.Client, s.Target, s.Stored, s.Home, cliprofile.Selection{}, out, c.Err); code != 0 {
		return cli.ExitError{Code: code}
	}
	return nil
}

// composeJSON runs a flow and decodes its JSON reply into v.
func (g *globals) composeJSON(ctx context.Context, c *cli.Context, s *session, v any, args ...string) error {
	var buf bytes.Buffer
	err := g.composeFlow(ctx, c, s, &buf, args...)
	if err != nil {
		// A failed flow still replies, so a caller can read the status.
		if v != nil {
			_ = json.Unmarshal(buf.Bytes(), v)
		}
		return err
	}
	if v != nil && json.Unmarshal(buf.Bytes(), v) != nil {
		return errors.New("unexpected reply from the app flow")
	}
	return nil
}

func appCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "app",
		Short: "Deploy apps from app.yaml and look after their containers",
		Long: `An app is one app.yaml (Compose file with x-sfc settings) deployed in a
tenant. FILE defaults to app.yaml (or compose.yaml) in this directory.`,
		Sub: []*cli.Command{
			appListCommand(g),
			appShowCommand(g),
			appCheckCommand(g),
			appDiffCommand(g),
			appDeployCommand(g),
			appDownCommand(g),
			appDeleteCommand(g),
			appArchiveCommand(g),
			appResendCommand(g),
			appHistoryCommand(g),
			appSourceCommand(g),
			appLogsCommand(g),
			appExecCommand(g),
			appRestartCommand(g),
			appClearLogsCommand(g),
			appSampleCommand(g, "top", "Show the processes of a service's container"),
			appSampleCommand(g, "stats", "Show a service's container resource use"),
			appInspectCommand(g),
		},
	}
}

type appInventory struct {
	Tenant string
	Apps   []control.AppView
}

func appStatus(v control.AppView) string {
	if replacingApp(v) {
		return "replacing"
	}
	if v.Retirement != nil {
		if v.Retirement.Status == "Retired" {
			return "down"
		}
		return "going down"
	}
	return strings.ToLower(v.Operation.Status)
}

func appListCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "list",
		Short: "List the apps of the tenant",
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("list takes no arguments")
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			var inv appInventory
			if err := g.composeJSON(ctx, c, s, &inv, "ps"); err != nil {
				return err
			}
			if inv.Apps == nil {
				inv.Apps = []control.AppView{}
			}
			return cli.Print(c.Out, g.output.Format(), inv.Apps, func() cli.Rows {
				t := cli.Rows{Header: []string{"app", "revision", "status", "health", "cd", "run"}}
				for _, v := range inv.Apps {
					cd := ""
					if v.CD != nil {
						cd = "on"
						if v.CD.Paused {
							cd = "paused"
						}
					}
					run := ""
					if v.OpenOldForm {
						run = "old"
					}
					t.Add(v.App, v.Revision, appStatus(v), strings.ToLower(v.Health), cd, run)
				}
				return t
			})
		}),
	}
}

func appShowCommand(g *globals) *cli.Command {
	var operation bool
	return &cli.Command{
		Name:  "show",
		Args:  "APP",
		Short: "Show one app's deployment, health and CD state",
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&operation, "operation", false, "also show why the current operation waits, failed or is unknown (steps and their results)")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("show needs one app name")
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			var inv appInventory
			if err := g.composeJSON(ctx, c, s, &inv, "status", "-p", args[0]); err != nil {
				return err
			}
			if len(inv.Apps) != 1 {
				return fmt.Errorf("no app named %s", args[0])
			}
			v := appShowView{AppView: inv.Apps[0]}
			v.RouteHosts = g.appRouteHosts(c, s, v.Tenant, v.App)
			// An app that is not healthy says why without --operation too.
			sick := v.Health != "" && !strings.EqualFold(v.Health, "Healthy")
			// A deploy that has not ended says what it waits for too.
			unfinished := v.Operation.Status != "Succeeded" && v.Operation.Status != "Failed"
			if (operation || sick || unfinished) && v.Operation.ID != "" {
				reply, err := s.Client.AppOperation(ctx, s.Target, s.Stored.Session, v.Tenant, control.AppOperationRequest{App: v.App, ID: v.Operation.ID})
				if err != nil && operation {
					return err
				} else if err != nil {
					fmt.Fprintln(c.Err, "note: could not read why the app is not healthy:", err)
				} else {
					v.Execution = &reply.Operation
				}
			}
			return cli.Print(c.Out, g.output.Format(), v, func() cli.Rows {
				t := cli.Rows{Header: []string{"field", "value"}}
				t.Add("app", v.App)
				t.Add("tenant", v.Tenant)
				t.Add("deployment", v.Deployment)
				t.Add("revision", v.Revision)
				t.Add("status", appStatus(v.AppView))
				t.Add("health", strings.ToLower(v.Health))
				t.Add("operation", v.Operation.ID)
				if v.Operation.CompletedAt > 0 {
					t.Add("completed", time.Unix(int64(v.Operation.CompletedAt), 0).Local().Format("2006-01-02 15:04"))
				}
				if replacingApp(v.AppView) {
					t.Add("replacing", replacementText(v.AppView))
				} else if v.Retirement != nil {
					t.Add("down operation", v.Retirement.ID)
					if v.Retirement.Waiting != "" {
						t.Add("retirement waiting", v.Retirement.Waiting)
					}
				}
				for _, l := range v.LostListeners {
					t.Add("gateway lost", fmt.Sprintf("server %s was removed; its listener %s is gone. Run 'sfcli node cleanup %s' and take that server out of the file", l.Node, l.Key, l.Node))
				}
				if v.CD != nil {
					cd := "on"
					if v.CD.Paused {
						cd = "paused"
					}
					t.Add("cd", cd)
				}
				for _, w := range v.VolumeWaits {
					t.Add("disk", w)
				}
				for _, r := range v.ErrorRules {
					t.Add("error rule "+r.Address, fileErrorRuleText(r.Match, r.To, r.Missing))
				}
				for _, h := range v.RouteHosts {
					t.Add("route host "+h.Host, routeHostText(h.State))
				}
				for _, f := range v.CannotStart {
					text := f.Task + " on " + f.Node + ": " + f.Reason
					if f.NextAt > 0 {
						text += ", next try at " + time.Unix(int64(f.NextAt), 0).Local().Format("15:04:05")
					}
					t.Add("cannot start", text)
				}
				for _, s := range v.StartTries {
					t.Add("after restart", startTryText(s))
				}
				for _, w := range v.Waits {
					text := w.Service + " waits for " + w.App + "/" + w.Target + " (" + w.Condition + ")"
					if w.Missing {
						text += ", which is not there"
					}
					t.Add("wait for", text)
				}
				if x := v.Execution; x != nil {
					for _, w := range x.Waiting {
						t.Add("waiting", w)
					}
				}
				if x := v.Execution; x != nil && (operation || sick) {
					for _, f := range x.Failures {
						t.Add("cannot start", f)
					}
					for _, st := range x.Stages {
						t.Add("step "+st.Key+" on "+st.Node, stageStatusText(st))
					}
				}
				return t
			})
		}),
	}
}

// startTryText is one container the engine stopped (`app show`).
func startTryText(s observability.StartTry) string {
	text := fmt.Sprintf("%s on %s: started %d of 3 times after the server restart or an abnormal end", s.Task, s.Node, s.Tries)
	switch {
	case s.Stopped:
		text += ", " + s.Why
	case s.WaitingSince > 0:
		waits := strings.Join(s.Waits, ", ")
		if waits == "" {
			waits = s.Why
		}
		text += ", waiting since " + time.Unix(int64(s.WaitingSince), 0).Local().Format("15:04") + ": " + waits
	case s.HandedOver:
		text += ", handed over to the automatic response"
		if s.Taken {
			text += " (the web took it over)"
		}
	case s.Next > 0:
		text += ", next at " + time.Unix(int64(s.Next), 0).Local().Format("15:04")
	}
	return text
}

// stageStatusText is one step of `app show --operation`.
func stageStatusText(st deployment.StageStatus) string {
	switch {
	case st.Failure != "":
		return "owner reports failure " + st.Failure
	case st.ResultCode != nil && *st.ResultCode != 0:
		text := fmt.Sprintf("result code %d", *st.ResultCode)
		if st.ResultReason != "" {
			if code, ok := refusal.Lookup(st.ResultReason); ok {
				text += " [" + code + "]"
			}
			text += ": " + st.ResultReason
		}
		return text
	}
	return "sent, no result yet"
}

// appShowView is `app show`: the app and the state of its route hosts
// that sit under cluster-level domains (devel/design/tenant-domains.md).
// Hosts under the tenant's own domains are open and not listed.
type appShowView struct {
	control.AppView
	RouteHosts []appRouteHost `json:"route_hosts,omitempty"`
	// Execution is the current operation's steps that explain its state
	// (`app show --operation`): failed or unfinished steps, what it waits on.
	Execution *control.AppOperationView `json:"execution,omitempty"`
}

type appRouteHost struct {
	Host  string `json:"host"`
	State string `json:"state"` // open (approved), pending or denied
}

// fileErrorRuleText is one `errors` rule of an app.yaml line, as printed.
func fileErrorRuleText(match []string, to string, missing bool) string {
	text := strings.Join(match, ",") + " -> " + to
	if missing {
		text += " (target not there)"
	}
	return text
}

// appRouteHosts reads the tenant's host requests and keeps the ones this
// app's routes use. A failed read leaves the list out with a note.
func (g *globals) appRouteHosts(c *cli.Context, s *session, tenant, app string) []appRouteHost {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	reply, err := s.Client.QueryHostRequests(ctx, s.Target, s.Stored.Session, tenant)
	if err != nil {
		fmt.Fprintln(c.Err, "note: could not read route host approvals:", err)
		return nil
	}
	return routeHostsOf(reply.Requests, tenant, app)
}

func routeHostsOf(requests []control.HostRequest, tenant, app string) []appRouteHost {
	var out []appRouteHost
	for _, r := range requests {
		if r.Tenant == tenant && slices.Contains(r.Apps, app) {
			out = append(out, appRouteHost{Host: r.Host, State: r.State})
		}
	}
	return out
}

func routeHostText(state string) string {
	switch state {
	case control.HostPending:
		return "waiting for approval (closed until a system administrator approves)"
	case control.HostDenied:
		return "denied (closed)"
	case control.HostOpen:
		return "approved (open)"
	}
	return state
}

// appCheckCommand reads app.yaml without the server.
func appCheckCommand(g *globals) *cli.Command {
	var file string
	return &cli.Command{
		Name:  "check",
		Short: "Check app.yaml without sending it",
		Long:  `Parses the file as the server would. With -o json or yaml it prints the normalized app.`,
		Flags: func(fs *flag.FlagSet) { fs.StringVar(&file, "f", "", "app `FILE`") },
		Run: func(c *cli.Context, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("check takes no arguments; give the file with -f")
			}
			raw, err := composeDocument(file)
			if err != nil {
				return err
			}
			app, err := deployment.ParseApp(raw)
			if err != nil {
				return err
			}
			normalized, err := app.Canonical()
			if err != nil {
				return err
			}
			var v any
			if err = json.Unmarshal(normalized, &v); err != nil {
				return err
			}
			if g.output.Format() != cli.Table {
				return cli.Print(c.Out, g.output.Format(), v, nil)
			}
			fmt.Fprintf(c.Out, "%s: %d service(s), %d volume(s), %d network(s), %d secret(s). OK.\n", app.Name, len(app.Services), len(app.Volumes), len(app.Networks), len(app.Secrets))
			return nil
		},
	}
}

func appDiffCommand(g *globals) *cli.Command {
	var file, save string
	var replaceAll, prune bool
	return &cli.Command{
		Name:  "diff",
		Short: "Show what deploying app.yaml would change",
		Long: `Asks the server to plan the file and lists the changes. --save PLAN also
keeps the frozen plan, which 'app deploy --plan PLAN' deploys exactly.`,
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&file, "f", "", "app `FILE`")
			fs.StringVar(&save, "save", "", "save the plan to `PLAN` for deploy --plan")
			fs.BoolVar(&replaceAll, "replace-all", false, replaceAllUsage)
			fs.BoolVar(&prune, "prune", false, pruneUsage)
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("diff takes no arguments; give the file with -f")
			}
			if ok, err := clusterAppRouteFile(file); ok || err != nil {
				return err
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			fileArgs := []string{}
			if file != "" {
				fileArgs = append(fileArgs, "-f", file)
			}
			if name, withCD, err := appDeployTarget(file, ""); err == nil {
				if _, err := g.cdNotice(c, s, name, withCD); err != nil {
					return err
				}
			}
			if replaceAll {
				fileArgs = append(fileArgs, "--replace-all")
			}
			// A saved plan holds the file's steps only; prune is asked again
			// by the deploy.
			saveArgs := slices.Clone(fileArgs)
			if prune {
				fileArgs = append(fileArgs, "--prune")
			}
			var d control.AppDiff
			if err := g.composeJSON(ctx, c, s, &d, append([]string{"diff"}, fileArgs...)...); err != nil {
				return err
			}
			warnAutomationRoutes(c, d.IgnoredAutomationRoutes)
			for _, service := range d.ExitChecksWithoutProbes {
				fmt.Fprintf(c.Err, "warning: the exit check of %s can ask about no other service: exit-resolve and exit-connect are both off in the tenant's lifecycle policy\n", service)
			}
			noteWaitingHosts(c, d.WaitingHosts)
			for _, w := range d.MissingWaitTargets {
				fmt.Fprintf(c.Err, "warning: %s waits for %s of the app %s, which is not there; after a reboot or an abnormal end it is not started until that service is\n", w.Service, w.Target, w.App)
			}
			noteReplacement(c, d.Replacement, replaceAll)
			noteKept(c, d.Changes)
			noteWaitingService(c, file, d)
			if save != "" {
				if err := g.composeJSON(ctx, c, s, nil, append([]string{"plan", "--out", save}, saveArgs...)...); err != nil {
					return err
				}
				fmt.Fprintf(c.Err, "Saved the plan to %s. Deploy it with 'sfcli app deploy --plan %s%s'.\n", save, save, pruneFlag(prune))
			}
			if err := cli.Print(c.Out, g.output.Format(), d, func() cli.Rows {
				t := cli.Rows{Header: []string{"object", "change", "reason", "interruption"}}
				for _, ch := range d.Changes {
					t.Add(ch.Key, strings.ToLower(ch.Action), ch.Reason, interruptionText(ch.Interruption))
				}
				return t
			}); err != nil || g.output.Format() != cli.Table {
				return err
			}
			printIngressSlotChanges(c, d.IngressSlots)
			return nil
		}),
	}
}

// printIngressSlotChanges is the diff's ingress tree section: + added,
// ~ changed and - removed slots with their entries.
func printIngressSlotChanges(c *cli.Context, slots []control.AppIngressSlotChange) {
	if len(slots) == 0 {
		return
	}
	fmt.Fprintln(c.Out, "\nIngress tree:")
	mark := map[string]string{"add": "+", "change": "~", "remove": "-"}
	for _, sl := range slots {
		entries := sl.Entries
		if sl.Change == "remove" {
			entries = sl.Before
		}
		line := mark[sl.Change] + " " + sl.Address.String()
		if parts := ingressEntryTexts(entries); len(parts) != 0 {
			line += "  " + strings.Join(parts, ", ")
		}
		if sl.Manual {
			line += "  (a hand-made slot is here: the deploy stops with INGRESS_MANUAL_CONFLICT)"
		}
		fmt.Fprintln(c.Out, line)
	}
}

// ingressEntryTexts are entries as SERVICE:PORT [WEIGHT].
func ingressEntryTexts(entries []tree.Entry) []string {
	var out []string
	for _, e := range entries {
		name := e.Target.Service
		if name == "" {
			name = e.Target.Name
		}
		text := name
		if e.Target.Port != 0 {
			text += ":" + strconv.Itoa(int(e.Target.Port))
		}
		if e.Weight != 0 {
			text += " " + strconv.FormatUint(uint64(e.Weight), 10)
		}
		out = append(out, text)
	}
	return out
}

// interruptionText says why replacing a Task stops its service for a
// while (deployment.Change.Interruption). Empty: other replicas serve.
func interruptionText(code string) string {
	switch code {
	case "":
		return ""
	case deployment.InterruptVolumeWriter:
		return "stops: writable Volume (" + code + ")"
	case deployment.InterruptHostPort:
		return "stops: node port (" + code + ")"
	case deployment.InterruptStaticAddress:
		return "stops: fixed address (" + code + ")"
	case deployment.InterruptVolumeMove:
		return "stops: Volume moves to another node (" + code + ")"
	case deployment.InterruptSingleInstance:
		return "stops: no replica on another node (" + code + ")"
	}
	return "stops (" + code + ")"
}

const forceCDUsage = "without a terminal, turn CD off when the file has no x-sfc.cd"

// cdNotice says, before the changes, what deploying the file does to an app
// that follows Git (app diff and app deploy).
func (g *globals) cdNotice(c *cli.Context, s *session, app string, withCD bool) (bool, error) {
	tenant, err := g.Tenant(s, true)
	if err != nil {
		return false, err
	}
	row, rowErr := cdAppRow(c, g, s, tenant, app)
	if rowErr != nil || row.CD == nil {
		return false, nil
	}
	if withCD {
		fmt.Fprintf(c.Err, "App %s follows Git: this changes only its CD policy (x-sfc.cd). Services come from Git; the services in this file are not used.\n", app)
	} else {
		fmt.Fprintf(c.Err, "WARNING: CD off. This file has no x-sfc.cd, so deploying it turns CD off for %s and deploys this file instead of Git.\n", app)
	}
	return true, nil
}

// deployCDCheck: deploying an app that follows Git. A file with x-sfc.cd
// changes only the CD policy (services keep coming from Git); one without it
// turns CD off, which the person confirms (or gives --force without a
// terminal). It reports whether CD is on and whether to turn it off.
func (g *globals) deployCDCheck(c *cli.Context, s *session, app string, withCD, force bool) (cdOn, disable bool, err error) {
	cdOn, err = g.cdNotice(c, s, app, withCD)
	if err != nil || !cdOn || withCD {
		return cdOn, false, err
	}
	if !force {
		if err := g.Prompter(c).Confirm("Turn CD off and deploy this file?"); err != nil {
			return true, false, fmt.Errorf("%w (without a terminal, pass --force to turn CD off)", err)
		}
	}
	return true, true, nil
}

// appWait is --no-wait (follow.go) plus how long deploy and down wait.
type appWait struct {
	waitFlags
	limit time.Duration
}

func (w *appWait) register(fs *flag.FlagSet) {
	w.waitFlags.register(fs)
	fs.DurationVar(&w.limit, "wait-timeout", 15*time.Minute, "stop waiting after this long (the change goes on)")
}

func (w *appWait) context(c *cli.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(c.Ctx, w.limit)
}

// appName reads the app name from FILE or a saved plan.
func appName(file, plan string) (string, error) {
	name, _, err := appDeployTarget(file, plan)
	return name, err
}

// appDeployTarget reads the app name from FILE or a saved plan, and whether it
// carries x-sfc.cd.
func appDeployTarget(file, plan string) (string, bool, error) {
	if plan != "" {
		raw, err := composeDocument(plan)
		if err != nil {
			return "", false, err
		}
		p, err := deployment.DecodeBlueprint(bytes.TrimSpace(raw))
		if err != nil {
			return "", false, fmt.Errorf("%s: %w", plan, err)
		}
		_, cd := p.DeliveryPolicy()
		return p.Scope().App, cd, nil
	}
	raw, err := composeDocument(file)
	if err != nil {
		return "", false, err
	}
	app, err := deployment.ParseApp(raw)
	if err != nil {
		return "", false, err
	}
	return app.Name, app.Sfc.Delivery != nil, nil
}

func appDeployCommand(g *globals) *cli.Command {
	var file, plan string
	var id cli.IDFlag
	var wait appWait
	var passwords groupPasswordFDs
	var force, replaceAll, prune bool
	return &cli.Command{
		Name:  "deploy",
		Short: "Deploy app.yaml (create or update the app) and wait until it is healthy",
		Long: `Plans the file on the server, uploads it and starts the deployment, then
waits until every service is healthy. --plan PLAN deploys a plan saved by
'app diff --save'. Groups that must approve are asked for their password on
the terminal, or read from --group-password-fd in scripts. If the command
stops part way, 'sfcli op resume ID' continues the same deployment.`,
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&file, "f", "", "app `FILE`")
			fs.Var(&passwords, "group-password-fd", "for scripts: read the password of `REALM/GROUP=FD` (cluster: /GROUP) from that open file descriptor (repeat)")
			fs.StringVar(&plan, "plan", "", "deploy this saved `PLAN` instead of a file")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			fs.BoolVar(&force, "force", false, forceCDUsage)
			fs.BoolVar(&replaceAll, "replace-all", false, replaceAllUsage)
			fs.BoolVar(&prune, "prune", false, pruneUsage)
			wait.register(fs)
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 0 || file != "" && plan != "" {
				return cli.Usagef("deploy takes -f FILE or --plan PLAN and no arguments")
			}
			if replaceAll && plan != "" {
				return cli.Usagef("--replace-all cannot be combined with --plan: save the plan with 'app diff --replace-all --save PLAN'")
			}
			if plan == "" {
				if ok, err := clusterAppRouteFile(file); ok || err != nil {
					return err
				}
			}
			name, withCD, err := appDeployTarget(file, plan)
			if err != nil {
				return err
			}
			cdOn, disableCD, err := g.deployCDCheck(c, s, name, withCD, force)
			if err != nil {
				return err
			}
			op := id.Get()
			if err = g.Record(s, "app-deploy", "app deploy "+name, op); err != nil {
				return err
			}
			fmt.Fprintf(c.Err, "Operation %s\n", op)
			flow := []string{"up", "--operation", op}
			if plan != "" {
				flow = append(flow, "--plan", plan)
			} else if file != "" {
				flow = append(flow, "-f", file)
			}
			if disableCD {
				flow = append(flow, "--disable-cd")
			}
			if replaceAll {
				flow = append(flow, "--replace-all")
			}
			if prune {
				flow = append(flow, "--prune")
			}
			for _, name := range slices.Sorted(maps.Keys(passwords.values)) {
				flow = append(flow, "--group-password-fd", fmt.Sprintf("%s=%d", name, passwords.values[name]))
			}
			if g.noInput {
				flow = append(flow, "--no-input")
			}
			warnAutomationRoutes(c, automationRoutes(file, plan))
			ctx, cancel := g.Deadline(c)
			var reply struct {
				Status string        `json:"status"`
				App    string        `json:"app"`
				Phase  string        `json:"phase"`
				Result *state.Result `json:"result"`
			}
			err = g.composeJSON(ctx, c, s, &reply, flow...)
			cancel()
			if err != nil && reply.Status == "rejected" && reply.Result != nil {
				// The flow's reply goes to a buffer; say which step the server refused.
				_, detail := changeState(*reply.Result, false)
				fmt.Fprintf(c.Err, "the server refused the %s step: %s\n", reply.Phase, detail)
			}
			if err == nil && cdOn && withCD {
				fmt.Fprintf(c.Err, "Changed the CD policy of %s; 'sfcli cd show %s' shows it.\n", name, name)
				return g.finishAppOp(c, s, cli.Op{ID: op, Kind: "app-deploy"}, nil)
			}
			if err == nil && reply.Status == "accepted" && !wait.noWait {
				fmt.Fprintf(c.Err, "Deploying %s. Waiting until it is healthy (Ctrl-C stops waiting, not the deployment).\n", reply.App)
				wctx, wcancel := wait.context(c)
				err = g.composeJSON(wctx, c, s, nil, "wait", "--operation", op, "-p", reply.App)
				wcancel()
			}
			return g.finishAppOp(c, s, cli.Op{ID: op, Kind: "app-deploy"}, err)
		}),
	}
}

func appDownCommand(g *globals) *cli.Command {
	var id cli.IDFlag
	var wait appWait
	return &cli.Command{
		Name:  "down",
		Args:  "APP",
		Short: "Take an app down: stop and remove its containers",
		Long: `Volumes and secrets stay as their own settings say. The app's history is
kept until the node rotates it. Waits until every container is removed.`,
		Flags: func(fs *flag.FlagSet) {
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
			wait.register(fs)
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("down needs one app name")
			}
			if strings.HasPrefix(args[0], deployment.ClusterAppPrefix) {
				return errClusterAppRoutes()
			}
			tenant, err := g.Tenant(s, true)
			if err != nil {
				return err
			}
			fmt.Fprintf(c.Err, "This stops and removes every container of %s in %s.\n", args[0], tenant)
			if err = g.Prompter(c).Confirm("Take it down?"); err != nil {
				return err
			}
			op := id.Get()
			if err = g.Record(s, "app-down", "app down "+args[0], op); err != nil {
				return err
			}
			fmt.Fprintf(c.Err, "Operation %s\n", op)
			ctx, cancel := g.Deadline(c)
			err = g.composeJSON(ctx, c, s, nil, "down", "--operation", op, "-p", args[0])
			cancel()
			if err == nil && !wait.noWait {
				fmt.Fprintf(c.Err, "Taking %s down. Waiting until its containers are removed.\n", args[0])
				wctx, wcancel := wait.context(c)
				err = g.composeJSON(wctx, c, s, nil, "wait", "--operation", op, "-p", args[0], "--condition", "retired")
				wcancel()
			}
			return g.finishAppOp(c, s, cli.Op{ID: op, Kind: "app-down"}, err)
		}),
	}
}

// finishAppOp settles a deploy or down in the op index from what the server
// says now, prints it, and returns the flow's error (or a failed result).
func (g *globals) finishAppOp(c *cli.Context, s *session, op cli.Op, flowErr error) error {
	ctx, cancel := g.Deadline(c)
	defer cancel()
	st, detail, err := appOpState(ctx, g, s, op)
	if err != nil {
		if flowErr != nil {
			return flowErr
		}
		return err
	}
	g.settle(op.ID, st, detail)
	if perr := cli.Print(c.Out, g.output.Format(), map[string]any{"id": op.ID, "state": st, "detail": detail}, func() cli.Rows {
		t := cli.Rows{Header: []string{"id", "state", "detail"}}
		t.Add(op.ID, st, detail)
		return t
	}); perr != nil {
		return perr
	}
	switch {
	case flowErr != nil:
		var exit cli.ExitError
		if errors.As(flowErr, &exit) && exit.Code == exitUnknown && st != cli.Failed {
			return cli.ExitError{Code: exitUnknown, Err: fmt.Errorf("not finished yet; 'sfcli op show %s' checks it and 'sfcli op resume %s' continues it", op.ID, op.ID)}
		}
		return flowErr
	case st == cli.Failed:
		return cli.ExitError{Code: 1}
	}
	return nil
}

// appOpState reads what became of an app deploy or down with its ID.
func appOpState(ctx context.Context, g *globals, s *session, op cli.Op) (cli.State, string, error) {
	tenant, err := g.Tenant(s, true)
	if err != nil {
		return "", "", err
	}
	if op.Kind == "app-down" {
		return appDownState(ctx, s, tenant, op.ID)
	}
	intent, err := userauth.LoadCompose(s.Home, s.Client, s.Stored.Session, op.ID)
	if errors.Is(err, userauth.ErrOperationMissing) {
		if _, serr := userauth.LoadComposeSources(s.Home, s.Client, s.Stored.Session, op.ID); serr == nil {
			return cli.Sending, "waiting for its sources; 'sfcli op resume' continues it", nil
		}
		return cli.Failed, "not sent", nil
	}
	if err != nil {
		return "", "", err
	}
	reply, err := s.Client.AppOperation(ctx, s.Target, s.Stored.Session, tenant, control.AppOperationRequest{App: intent.Scope.App, ID: op.ID})
	if err != nil {
		return "", "", err
	}
	view := &reply.Operation
	if view == nil || !view.Found || view.Operation == nil {
		if phase, result := composeRejectedPhase(s, intent); result != nil {
			st, detail := changeState(*result, false)
			detail = intent.Scope.App + " " + phase + " " + detail
			if hint := deployBlockedHint(ctx, s, tenant, intent, phase, *result); hint != "" {
				detail += "; " + hint
			}
			return st, detail, nil
		}
		// A deploy the app no longer holds (taken down, or rotated out
		// by later ones) is still in the app's history.
		if r, ok := appRevisionOf(ctx, s, tenant, intent.Scope.App, op.ID); ok {
			if r.Status == "Failed" {
				return cli.Failed, fmt.Sprintf("%s failed (revision %d)", intent.Scope.App, r.Revision), nil
			}
			return cli.Done, fmt.Sprintf("%s %s (revision %d, no longer current)", intent.Scope.App, strings.ToLower(r.Status), r.Revision), nil
		}
		return cli.Sending, "the server has not started it; 'sfcli op resume' continues it", nil
	}
	status := strings.ToLower(view.Operation.Status)
	switch {
	case view.Operation.Failed || view.Operation.Status == "Failed":
		detail := intent.Scope.App + " " + status
		if len(view.Failures) > 0 {
			detail += ": " + strings.Join(view.Failures, "; ")
		}
		return cli.Failed, detail + finishedText(view.Operation.CompletedAt), nil
	case view.Operation.Status == "Succeeded":
		return cli.Done, intent.Scope.App + " deployed" + finishedText(view.Operation.CompletedAt), nil
	case !view.Current:
		return cli.Done, intent.Scope.App + " " + status + " (replaced by a later deployment)" + finishedText(view.Operation.CompletedAt), nil
	}
	detail := intent.Scope.App + " " + status
	if moved := tagMovedText(view.TagMoved); moved != "" {
		detail += "; " + moved
	}
	if len(view.Waiting) > 0 {
		detail += "; waiting: " + strings.Join(view.Waiting, "; ")
	}
	// The server names a full connection limit itself.
	if view.Operation.Status == "Planned" && !slices.ContainsFunc(view.Waiting, func(w string) bool { return strings.HasPrefix(w, "network connections on ") }) {
		detail += plannedHint(ctx, s, tenant)
	}
	if len(view.Unknown) > 0 {
		detail += "; sent but unknown: " + unknownKeys(view.Unknown) + "; 'sfcli app resend " + intent.Scope.App + "' sends it again"
	}
	return cli.Accepted, detail, nil
}

// finishedText is when the server finished the operation, in this computer's
// own zone as the list's created column is; "" while it has no end time.
func finishedText(at uint64) string {
	if at == 0 {
		return ""
	}
	return " (finished " + time.Unix(int64(at), 0).Local().Format("15:04:05") + ")"
}

// tagMovedText names the services a deploy re-creates because their image
// tag moved, and the ones it could not.
func tagMovedText(moves []deployment.TagMove) string {
	var out []string
	for _, m := range moves {
		key := m.Key[strings.LastIndex(m.Key, "/")+1:]
		if m.Refused != "" {
			out = append(out, fmt.Sprintf("image tag of %s moved but it is kept running (%s)", key, m.Refused))
			continue
		}
		out = append(out, fmt.Sprintf("re-creating %s: image tag moved (%s)", key, deployment.TagMoveReason))
	}
	return strings.Join(out, "; ")
}

// appRevisionOf finds the app history row of deploy id, reading at most
// 20 pages.
func appRevisionOf(ctx context.Context, s *session, tenant, app, id string) (control.AppRevisionView, bool) {
	after := ""
	for range 20 {
		reply, err := s.Client.AppRevisions(ctx, s.Target, s.Stored.Session, tenant, control.AppSourceSelection{App: app}, after)
		if err != nil {
			return control.AppRevisionView{}, false
		}
		for _, r := range reply.Versions {
			if r.Operation == id {
				return r, true
			}
		}
		if reply.Next == "" {
			break
		}
		after = reply.Next
	}
	return control.AppRevisionView{}, false
}

// plannedHint says why a deploy may still be planned. A server starts no
// container for a tenant whose limit there allows no connections
// (MaxConsumers 0, for example a node-wide limit set without it).
func plannedHint(ctx context.Context, s *session, tenant string) string {
	var consumers, packets []string
	after := ""
	for {
		reply, err := s.Client.Resources(ctx, s.Target, s.Stored.Session, api.ResourcesQuery{Tenant: tenant, After: after})
		if err != nil {
			return ""
		}
		for _, e := range reply.Items {
			l := e.Limit
			if l == nil || l.Tenant != tenant {
				continue
			}
			if l.MaxConsumers < 1 {
				consumers = append(consumers, l.Node)
			}
			// The leader prepares a TUN step only with room for one packet
			// of the smallest MTU plus its frame (applications.go advanceApps).
			if l.PacketQueuePackets < 1 || l.PacketQueueBytes < 1280+120 {
				packets = append(packets, l.Node)
			}
		}
		if reply.Next == "" {
			break
		}
		after = reply.Next
	}
	hint := ""
	if len(consumers) > 0 {
		hint += fmt.Sprintf("; waiting: the limit of %s on %s allows no connections (max consumers 0); a system administrator raises it with 'sfcli node quota set NODE --consumers N' and 'sfcli tenant quota set %s NODE --cpu C --memory M --consumers N'", tenant, strings.Join(consumers, ","), tenant)
	}
	if len(packets) > 0 {
		hint += fmt.Sprintf("; waiting if the app uses a TUN network: the limit of %s on %s has no packet queue; a system administrator sets it with 'sfcli tenant quota set %s NODE --cpu C --memory M --packet-queue N --packet-queue-bytes SIZE'", tenant, strings.Join(packets, ","), tenant)
	}
	return hint
}

func appDownState(ctx context.Context, s *session, tenant, id string) (cli.State, string, error) {
	record, err := userauth.LoadOperation(s.Home, s.Client, s.Stored.Session, "compose-down/"+id)
	if errors.Is(err, userauth.ErrOperationMissing) {
		return cli.Failed, "not sent", nil
	}
	if err != nil {
		return "", "", err
	}
	var payload control.AppDown
	if json.Unmarshal(record.Operation.Change.Payload, &payload) != nil {
		return "", "", errors.New("the saved down request is damaged")
	}
	result := record.Result
	if result == nil {
		reply, err := s.Client.Result(ctx, s.Target, s.Stored.Session, record.Operation)
		if err != nil {
			return "", "", err
		}
		if !reply.Found || reply.Result == nil {
			return cli.Sending, "the server has no result for this ID yet; 'sfcli op resume' sends it again", nil
		}
		result = reply.Result
	}
	if result.Code != state.Applied {
		st, detail := operationState(record.Operation, *result, false)
		return st, detail, nil
	}
	current, found, err := composeInventory(ctx, s.Client, s.Target, s.Stored, tenant, payload.App)
	if err != nil {
		return "", "", err
	}
	if !found {
		return cli.Done, payload.App + " is down", nil
	}
	took := ""
	if current.Retirement == nil || current.Retirement.ID != id {
		earlier, ok := takenUpDown(payload, current)
		if !ok {
			return cli.Done, payload.App + " was redeployed after this down", nil
		}
		took = " (takes up the earlier down " + earlier + ")"
	}
	if current.Retirement.Status == "Retired" {
		return cli.Done, payload.App + " is down" + took, nil
	}
	detail := payload.App + " going down" + took
	if current.Retirement.Waiting != "" {
		detail += "; waiting: " + current.Retirement.Waiting
	}
	return cli.Accepted, detail, nil
}

func appOpHandler(g *globals) cli.Handler {
	settle := func(c *cli.Context, op cli.Op, resume bool) (cli.State, string, error) {
		s, err := g.opSession(c, op)
		if err != nil {
			return "", "", err
		}
		defer s.Close()
		ctx, cancel := g.Deadline(c)
		defer cancel()
		if resume {
			flow := []string{"resume", "--operation", op.ID}
			if g.noInput {
				flow = append(flow, "--no-input")
			}
			// The flow prints its reasons; the state below says where it is.
			_ = g.composeFlow(ctx, c, s, io.Discard, flow...)
		}
		return appOpState(ctx, g, s, op)
	}
	return cli.Handler{
		Show:   func(c *cli.Context, op cli.Op) (cli.State, string, error) { return settle(c, op, false) },
		Resume: func(c *cli.Context, op cli.Op) (cli.State, string, error) { return settle(c, op, true) },
	}
}

func appHistoryCommand(g *globals) *cli.Command {
	var after string
	return &cli.Command{
		Name:  "history",
		Args:  "APP",
		Short: "List the app's deployed versions, newest first",
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&after, "after", "", "continue after this `CURSOR` from the last page")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("history needs one app name")
			}
			tenant, err := g.Tenant(s, true)
			if err != nil {
				return err
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			reply, err := s.Client.AppRevisions(ctx, s.Target, s.Stored.Session, tenant, control.AppSourceSelection{App: args[0]}, after)
			if err != nil {
				return err
			}
			rows := reply.Versions
			if rows == nil {
				rows = []control.AppRevisionView{}
			}
			if reply.Next != "" {
				fmt.Fprintf(c.Err, "More versions: --after %s\n", reply.Next)
			}
			since := g.tenantSince(c, s)
			return cli.Print(c.Out, g.output.Format(), rows, func() cli.Rows {
				t := cli.Rows{Header: []string{"revision", "status", "operation", "by", "source", "completed"}}
				for _, r := range rows {
					done := ""
					if r.CompletedAt > 0 {
						done = time.Unix(int64(r.CompletedAt), 0).Local().Format("2006-01-02 15:04")
					}
					source := r.Source
					if r.Automatic {
						source += " (cd)"
					}
					t.Add(r.Revision, strings.ToLower(r.Status)+earlierMark(since, tenant, int64(r.AcceptedAt)), r.Operation, r.SubmittedBy, source, done)
				}
				return t
			})
		}),
	}
}

func appSourceCommand(g *globals) *cli.Command {
	var revision uint64
	var section string
	return &cli.Command{
		Name:  "source",
		Args:  "APP",
		Short: "Print the app.yaml the server keeps for a version",
		Long:  `Prints the exact file of the latest version, or of --revision N (see 'app history').`,
		Flags: func(fs *flag.FlagSet) {
			fs.Uint64Var(&revision, "revision", 0, "version `N` (default: the latest)")
			fs.StringVar(&section, "section", "", "source (default), local-services, overlays, or pending-local (local services waiting for the next sync)")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("source needs one app name")
			}
			tenant, err := g.Tenant(s, true)
			if err != nil {
				return err
			}
			q := control.AppSourceSelection{App: args[0], Revision: revision, Section: section}
			if !q.Valid(false) {
				return cli.Usagef("invalid app name, --revision or --section")
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			raw, _, err := s.Client.ReadAppSource(ctx, s.Target, s.Stored.Session, tenant, q)
			if err != nil {
				return err
			}
			_, err = c.Out.Write(raw)
			return err
		}),
	}
}

// forward returns --name=value for each of names given on the command line.
func forward(c *cli.Context, names ...string) []string {
	var out []string
	for _, n := range names {
		if f := c.Flags.Lookup(n); f != nil && c.Set(n) {
			out = append(out, "--"+n+"="+f.Value.String())
		}
	}
	return out
}

func appTarget(args []string, what string) (app, service string, err error) {
	if len(args) != 2 {
		return "", "", cli.Usagef("%s needs APP SERVICE", what)
	}
	return args[0], args[1], nil
}

// streamContext is for a command that runs until the person stops it.
func (g *globals) streamContext() (context.Context, context.CancelFunc) {
	return containerStreamContext(g.timeout)
}

// appLogsCommand is `sfcli app logs APP CONTAINER`, an alias of
// `sfcli logs --app APP --container CONTAINER`.
func appLogsCommand(g *globals) *cli.Command {
	var follow bool
	var instance string
	return &cli.Command{
		Name:  "logs",
		Args:  "APP CONTAINER",
		Short: "Print a container's logs (same as sfcli logs --app --container)",
		Long:  `Same as sfcli logs --app APP --container CONTAINER. Prints the last 200 lines. -f keeps printing new lines until Ctrl-C.`,
		Flags: func(fs *flag.FlagSet) {
			logsFlags(fs, &follow)
			fs.StringVar(&instance, "instance", "", "one `TASK` of a container with several")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			if len(args) != 2 {
				return cli.Usagef("logs needs APP CONTAINER")
			}
			return g.runLogs(c, s, logsTarget{App: args[0], Container: args[1], Instance: instance}, follow)
		}),
	}
}

func appSampleCommand(g *globals, name, short string) *cli.Command {
	var watch bool
	return &cli.Command{
		Name:  name,
		Args:  "APP SERVICE",
		Short: short,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&watch, "watch", false, "repeat until Ctrl-C")
			fs.String("interval", "", "with --watch, sample every `DURATION` (default 2s)")
			fs.String("instance", "", "one `TASK` of a service with several")
			fs.String("max-bytes", "", "print at most `N` bytes")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			app, service, err := appTarget(args, name)
			if err != nil {
				return err
			}
			flow := append([]string{name, "-p", app, service}, forward(c, "interval", "instance", "max-bytes")...)
			if watch {
				flow = append(flow, "--watch")
			}
			return g.containerRead(c, s, watch, flow)
		}),
	}
}

// containerRead runs logs, top or stats. Table output is the container's
// own text; -o json or yaml asks the flow for its structured result.
func (g *globals) containerRead(c *cli.Context, s *session, stream bool, flow []string) error {
	return g.containerReadWith(c, s, stream, g.composeFlow, g.composeJSON, flow)
}

// containerReadWith is containerRead over another flow runner (standalone).
func (g *globals) containerReadWith(c *cli.Context, s *session, stream bool, run func(context.Context, *cli.Context, *session, io.Writer, ...string) error, runJSON func(context.Context, *cli.Context, *session, any, ...string) error, flow []string) error {
	var ctx context.Context
	var cancel context.CancelFunc
	if stream {
		ctx, cancel = g.streamContext()
	} else {
		ctx, cancel = g.Deadline(c)
	}
	defer cancel()
	switch g.output.Format() {
	case cli.JSON:
		return run(ctx, c, s, c.Out, append(flow, "--json")...)
	case cli.YAML:
		if stream {
			return cli.Usagef("-o yaml cannot follow; use -o json")
		}
		var v any
		if err := runJSON(ctx, c, s, &v, append(flow, "--json")...); err != nil {
			return err
		}
		return cli.Print(c.Out, cli.YAML, v, nil)
	}
	return run(ctx, c, s, c.Out, flow...)
}

func appInspectCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "inspect",
		Args:  "APP SERVICE",
		Short: "Show a service's container details and recent lifecycle events",
		Flags: func(fs *flag.FlagSet) {
			fs.String("history", "", "last `N` lifecycle events (default 20, at most 100)")
			fs.String("instance", "", "one `TASK` of a service with several")
			fs.String("max-bytes", "", "print at most `N` bytes")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			app, service, err := appTarget(args, "inspect")
			if err != nil {
				return err
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			var v any
			if err = g.composeJSON(ctx, c, s, &v, append([]string{"inspect", "-p", app, service}, forward(c, "history", "instance", "max-bytes")...)...); err != nil {
				return err
			}
			return cli.Print(c.Out, g.output.Format(), v, nil)
		}),
	}
}

func appExecCommand(g *globals) *cli.Command {
	var interactive, tty bool
	var instance string
	var id cli.IDFlag
	return &cli.Command{
		Name:  "exec",
		Args:  "APP SERVICE -- COMMAND [ARG...]",
		Short: "Run a command in a service's container",
		Long: `Runs COMMAND once in the running container. -i passes standard input and
-t gives it a terminal. If the connection drops, the command is not started
again; run exec with the same --id to see what became of it.`,
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&interactive, "i", false, "pass standard input")
			fs.BoolVar(&tty, "t", false, "allocate a terminal")
			fs.StringVar(&instance, "instance", "", "one `TASK` of a service with several")
			fs.Var(&id, "id", "exec `ID` (default: a new one)")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			app, service, err := appTarget(args, "exec")
			if err != nil {
				return err
			}
			if len(c.Rest) == 0 {
				return cli.Usagef("exec needs a command after --")
			}
			op := id.Get()
			flow := []string{"exec", "-p", app, "--operation", op}
			if interactive {
				flow = append(flow, "-i")
			}
			if tty {
				flow = append(flow, "-t")
			}
			if instance != "" {
				flow = append(flow, "--instance", instance)
			}
			flow = append(append(flow, service, "--"), c.Rest...)
			ctx, cancel := g.streamContext()
			defer cancel()
			return g.composeFlow(ctx, c, s, c.Out, flow...)
		}),
	}
}

// restartLike is restart: it acts on one service's
// containers, are confirmed first and are settled with 'sfcli op'.
type restartLike struct {
	name, short, long, kind, warning string
	flow                             func(app, service, op string) []string
	status                           func(app, op string) []string
}

var appRestart = restartLike{
	name:    "restart",
	short:   "Restart a service's containers",
	long:    `Restarts the running containers of SERVICE in place. Logs and the writable layer are kept.`,
	kind:    "app-restart",
	warning: "This restarts the containers of %s in %s; they stop serving while they restart.",
	flow: func(app, service, op string) []string {
		return []string{"restart", "-p", app, "--operation", op, service}
	},
	status: func(app, op string) []string { return []string{"restart-status", "-p", app, "--operation", op} },
}

func appRestartCommand(g *globals) *cli.Command { return appRestartLike(g, appRestart) }

func appRestartLike(g *globals, r restartLike) *cli.Command {
	var instance string
	var id cli.IDFlag
	return &cli.Command{
		Name:  r.name,
		Args:  "APP SERVICE",
		Short: r.short,
		Long:  r.long,
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&instance, "instance", "", "only this `TASK` of the service")
			fs.Var(&id, "id", "operation `ID` (default: a new one)")
		},
		Run: g.withSession(func(c *cli.Context, s *session, args []string) error {
			app, service, err := appTarget(args, r.name)
			if err != nil {
				return err
			}
			target := service
			if instance != "" {
				target += " (" + instance + ")"
			}
			fmt.Fprintf(c.Err, r.warning+"\n", target, app)
			if err = g.Prompter(c).Confirm("Go ahead?"); err != nil {
				return err
			}
			op := id.Get()
			summary := "app " + r.name + " " + app + " " + service
			if instance != "" {
				summary += " --instance " + instance
			}
			if err = g.Record(s, r.kind, summary, op); err != nil {
				return err
			}
			fmt.Fprintf(c.Err, "Operation %s\n", op)
			flow := r.flow(app, service, op)
			if instance != "" {
				flow = append(flow[:len(flow)-1], "--instance", instance, service)
			}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			var reply struct {
				Status    string `json:"status"`
				Execution struct{ Status string }
			}
			flowErr := g.composeJSON(ctx, c, s, &reply, flow...)
			st, detail := restartState(reply.Status, reply.Execution.Status)
			if flowErr != nil {
				var exit cli.ExitError
				if errors.As(flowErr, &exit) && exit.Code == exitUnknown {
					st, detail = cli.Sending, "unknown; 'sfcli op show' checks it"
				} else if reply.Status == "" {
					st, detail = cli.Failed, "not sent"
				}
			}
			g.settle(op, st, detail)
			if err := cli.Print(c.Out, g.output.Format(), map[string]any{"id": op, "state": st, "detail": detail}, func() cli.Rows {
				t := cli.Rows{Header: []string{"id", "state", "detail"}}
				t.Add(op, st, detail)
				return t
			}); err != nil {
				return err
			}
			return flowErr
		}),
	}
}

// restartState maps a restart reply and execution status to
// the op index.
func restartState(reply, execution string) (cli.State, string) {
	switch reply {
	case "Rejected":
		return cli.Failed, "rejected"
	case "Unknown", "":
		return cli.Sending, "unknown; 'sfcli op show' checks it"
	}
	e := strings.ToLower(execution)
	switch {
	case e == "succeeded" || e == "completed" || e == "done":
		return cli.Done, e
	case strings.Contains(e, "fail"):
		return cli.Failed, e
	case e == "":
		return cli.Accepted, "accepted"
	}
	return cli.Accepted, e
}

// restartOpHandler settles restart. The app, service and
// task come from the op's summary, which this file wrote.
func restartOpHandler(g *globals, r restartLike) cli.Handler {
	settle := func(c *cli.Context, op cli.Op, resume bool) (cli.State, string, error) {
		words := strings.Fields(op.Summary)
		if len(words) < 4 || words[0] != "app" || words[1] != r.name {
			return "", "", fmt.Errorf("operation %s is not an app %s", op.ID, r.name)
		}
		app, service := words[2], words[3]
		s, err := g.opSession(c, op)
		if err != nil {
			return "", "", err
		}
		defer s.Close()
		ctx, cancel := g.Deadline(c)
		defer cancel()
		if resume {
			flow := r.flow(app, service, op.ID)
			if len(words) == 6 && words[4] == "--instance" {
				flow = append(flow[:len(flow)-1], "--instance", words[5], service)
			}
			var reply struct {
				Status    string `json:"status"`
				Execution struct{ Status string }
			}
			if err := g.composeJSON(ctx, c, s, &reply, flow...); err != nil {
				return cli.Sending, "unknown; 'sfcli op show' checks it", nil
			}
			st, detail := restartState(reply.Status, reply.Execution.Status)
			return st, detail, nil
		}
		var status struct{ Status, Waiting string }
		var buf bytes.Buffer
		if err := g.composeFlow(ctx, c, s, &buf, r.status(app, op.ID)...); err != nil {
			return "", "", err
		}
		if strings.TrimSpace(buf.String()) == "null" {
			return cli.Sending, "the server has no record of it; 'sfcli op resume' sends it again", nil
		}
		if json.Unmarshal(buf.Bytes(), &status) != nil {
			return "", "", errors.New("unexpected status reply")
		}
		st, detail := restartState("Accepted", status.Status)
		if status.Waiting != "" {
			detail += ": " + status.Waiting
		}
		return st, detail, nil
	}
	return cli.Handler{
		Show:   func(c *cli.Context, op cli.Op) (cli.State, string, error) { return settle(c, op, false) },
		Resume: func(c *cli.Context, op cli.Op) (cli.State, string, error) { return settle(c, op, true) },
	}
}

func init() {
	opKinds["app-deploy"] = appOpHandler
	opKinds["app-down"] = appOpHandler
	opKinds["app-restart"] = func(g *globals) cli.Handler { return restartOpHandler(g, appRestart) }
}

// warnAutomationRoutes says which ingress routes certificate automation
// overrides. Deploy goes on: the path keeps working for hosts outside
// registered domains and for HTTPS.
func warnAutomationRoutes(c *cli.Context, routes []string) {
	for _, r := range routes {
		fmt.Fprintf(c.Err, "warning: ingress route %s is ignored for plain HTTP on registered-domain hosts: certificate automation uses %s\n", r, ingress.ACMEChallengePath)
	}
}

// noteWaitingService words the refusal of a change that a new service waits
// on: the producer it names is changed by this file, so the person deploys in
// two steps. It reads the local file and says nothing when it cannot.
func noteWaitingService(c *cli.Context, file string, d control.AppDiff) {
	r := d.Replacement
	if r == nil || r.BlockedCode != "ROLLING_DEPENDENCY_CONFLICT" {
		return
	}
	raw, err := composeDocument(file)
	if err != nil {
		return
	}
	app, err := deployment.ParseApp(raw)
	if err != nil {
		return
	}
	service := func(key string) string {
		if parts := strings.Split(key, "/"); len(parts) > 4 && parts[0] == "workload" && parts[1] == "task" {
			return parts[4]
		}
		return ""
	}
	producer := service(r.Blocker)
	added, replaced := map[string]bool{}, map[string]bool{}
	for _, change := range d.Changes {
		switch change.Action {
		case "Create":
			added[service(change.Key)] = true
		case "Replace":
			replaced[service(change.Key)] = true
		}
	}
	for _, name := range slices.Sorted(maps.Keys(app.Services)) {
		depends := app.Services[name].DependsOn
		if _, waits := depends[producer]; !waits || !added[name] || !replaced[producer] {
			continue
		}
		var others []string
		for _, other := range slices.Sorted(maps.Keys(depends)) {
			if other != producer && replaced[other] {
				others = append(others, other)
			}
		}
		if len(others) == 0 {
			continue
		}
		fmt.Fprintf(c.Err, "note: %s (new) waits for %s, which this file also changes. Deploy the file with only %s corrected and the others as they were; when it is healthy, deploy the rest.\n", name, producer, strings.Join(others, ", "))
		return
	}
}

// noteReplacement says what the diff's replacement plan means for the deploy:
// a blocked plan is refused at deploy (ROLLING_DEPENDENCY_CONFLICT: a change
// whose stop set spans nodes is not a rolling update), and a rolling one lists
// its waves. AppDiff.Replacement carries it; a table of changes alone hid it.
func noteReplacement(c *cli.Context, r *deployment.ReplacementPlan, requested bool) {
	if r == nil || !r.Required {
		return
	}
	if r.All {
		fmt.Fprintf(c.Err, "note: replace-all: %s stop together, then the new tasks start in depends_on order. The app is DOWN meanwhile; its routes answer 503 until it is healthy again.\n", replaceAllTasks(r))
		return
	}
	switch r.BlockedCode {
	case "":
		nodes := make([]string, 0, len(r.Waves))
		for _, w := range r.Waves {
			nodes = append(nodes, w.Node)
		}
		fmt.Fprintf(c.Err, "note: the changed tasks are replaced node by node (%d waves: %s)\n", len(r.Waves), strings.Join(nodes, ", "))
		if requested {
			fmt.Fprintln(c.Err, "note: --replace-all was given but this change rolls node by node; it is planned as a rolling update.")
		}
	case "ROLLING_DEPENDENCY_CONFLICT":
		fmt.Fprintf(c.Err, "note: this change cannot be rolled one node at a time: ROLLING_DEPENDENCY_CONFLICT (%s). 'app deploy' refuses it. To replace everything at once (the app is down meanwhile), use 'app deploy --replace-all'; check it first with 'app diff --replace-all'.\n", r.Blocker)
	case "ORIGINAL_OPERATION_PENDING":
		fmt.Fprintf(c.Err, "note: an earlier operation of this app is not settled yet (ORIGINAL_OPERATION_PENDING %s): the replacement is refused until it is.\n", r.Blocker)
	default:
		fmt.Fprintf(c.Err, "note: the replacement is blocked: %s %s\n", r.BlockedCode, r.Blocker)
	}
}

const pruneUsage = "also remove the services that are no longer in the file; volumes and their data stay"

func pruneFlag(prune bool) string {
	if prune {
		return " --prune"
	}
	return ""
}

// noteKept names the services that left the file and keep running.
func noteKept(c *cli.Context, changes []deployment.Change) {
	var kept []string
	for _, ch := range changes {
		if ch.Action == "KeepOrphan" && strings.HasPrefix(ch.Key, "task/") {
			kept = append(kept, ch.Key)
		}
	}
	if len(kept) != 0 {
		fmt.Fprintf(c.Err, "note: %s left the file and keep running. 'app diff --prune' and 'app deploy --prune' remove them.\n", strings.Join(kept, ", "))
	}
}

const replaceAllUsage = "when the change cannot be rolled node by node, stop every affected task at once and start the new ones (the app is down meanwhile)"

// replaceAllTasks lists the tasks of an All wave per node.
func replaceAllTasks(r *deployment.ReplacementPlan) string {
	var parts []string
	for _, w := range r.Waves {
		parts = append(parts, w.Tasks...)
	}
	if len(parts) == 0 {
		return "all affected tasks"
	}
	return strings.Join(parts, ", ")
}

// noteWaitingHosts: route hosts under a cluster-level domain that wait for
// a system admin's approval (AppDiff.WaitingHosts). The deploy goes ahead;
// those hosts get no traffic until approved.
func noteWaitingHosts(c *cli.Context, hosts []string) {
	for _, h := range hosts {
		fmt.Fprintf(c.Err, "note: route host %s is under a cluster domain and gets no traffic until a system admin approves it (sfcli domain requests)\n", h)
	}
}

// automationRoutes reads AutomationPathRoutes from FILE or a saved plan; a
// file that does not parse is left for the server to report.
func automationRoutes(file, plan string) []string {
	path := file
	if plan != "" {
		path = plan
	}
	raw, err := composeDocument(path)
	if err != nil {
		return nil
	}
	if plan != "" {
		p, err := deployment.DecodeBlueprint(bytes.TrimSpace(raw))
		if err != nil {
			return nil
		}
		return p.AutomationPathRoutes()
	}
	app, err := deployment.ParseApp(raw)
	if err != nil || app.Sfc.Ingress == nil {
		return nil
	}
	return deployment.AutomationPathRoutes(*app.Sfc.Ingress)
}

// composeRejectedPhase is the first step of a deploy (upload, parts,
// accept) whose saved server result is a final refusal. Such a deploy never
// started, and resuming it only returns the same result again.
func composeRejectedPhase(s *session, intent userauth.ComposeIntent) (string, *state.Result) {
	names := []string{"upload"}
	for i := range (intent.Length + deployment.ArtifactPartBytes - 1) / deployment.ArtifactPartBytes {
		names = append(names, fmt.Sprintf("part-%03d", i))
	}
	for _, name := range append(names, "accept") {
		record, err := userauth.LoadOperation(s.Home, s.Client, s.Stored.Session, "compose/"+intent.ID+"/"+name)
		if err != nil || record.Result == nil {
			continue
		}
		if r := *record.Result; r.Code != state.Applied && !retryable(r) {
			return name, &r
		}
	}
	return "", nil
}

// deployBlockedHint says why a deploy's accept was refused when the app
// still has an earlier deployment that did not finish. A failed one whose
// steps have all settled is replaced by a new deploy; one with steps still
// in flight is waited for, or the person takes the app down.
func deployBlockedHint(ctx context.Context, s *session, tenant string, intent userauth.ComposeIntent, phase string, r state.Result) string {
	if phase != "accept" || r.Code != state.ConditionFailed {
		return ""
	}
	current, found, err := composeInventory(ctx, s.Client, s.Target, s.Stored, tenant, intent.Scope.App)
	if err != nil || !found || current.Operation.ID == "" || current.Operation.ID == intent.ID {
		return ""
	}
	status := current.Operation.Status
	if status == "Succeeded" || status == "Closed" {
		return ""
	}
	return fmt.Sprintf("its earlier deployment %s is %s and still has steps in flight; wait for it to settle ('sfcli app show %s'), or run 'sfcli app down %s', then deploy again with a new ID", current.Operation.ID, strings.ToLower(status), intent.Scope.App, intent.Scope.App)
}
