// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"flag"
	"fmt"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cliprofile"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/userauth"
	"io"
	"os"
	"strings"
	"time"
)

type onceString struct {
	value string
	set   bool
}

func (v *onceString) String() string { return v.value }
func (v *onceString) Set(s string) error {
	if v.set || s == "" {
		return errors.New("option must have a value and occur once")
	}
	v.value = s
	v.set = true
	return nil
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }
func run(args []string, out, diagnostic io.Writer) int {
	if newCommand(args) {
		return runNew(args, out, diagnostic)
	}
	if message, ok := removedInputOption(args); ok {
		return failure(diagnostic, errors.New(message), 2)
	}
	return runLegacy(args, out, diagnostic)
}

// runLegacy is the old command path. New commands that still use its flows
// call it directly (see account_cmd.go); it goes in the final cleanup.
func runLegacy(args []string, out, diagnostic io.Writer) int {
	flags := flag.NewFlagSet("sfcli", flag.ContinueOnError)
	flags.SetOutput(diagnostic)
	var file, clusterName, tenantName, userName onceString
	var reasonText, incidentID, approvedBy onceString
	var version bool
	var peerID string
	var timeout time.Duration
	var accountPassword walletFD
	var noInput bool
	flags.Var(&reasonText, "reason", "signed operation display reason, maximum 512 characters")
	flags.Var(&incidentID, "incident-id", "signed operation incident label; no additional authority")
	flags.Var(&approvedBy, "approved-by", "claimed approval label only; never substitutes for an approval signature")
	flags.Var(&userName, "user", "saved username; required when multiple accounts coexist")
	flags.Var(&accountPassword, "wallet-password-fd", "protected wallet password descriptor for account commands")
	flags.BoolVar(&noInput, "no-input", false, "never prompt for wallet/login input")
	// The old commands never ask for confirmation; -y is accepted so the
	// global options stay the same as the new commands'.
	flags.Bool("y", false, "do not ask for confirmation (the old commands never ask)")
	flags.Var(&clusterName, "context", "context name (default: the current context)")
	flags.Var(&clusterName, "cluster", "same as --context")
	flags.Var(&tenantName, "tenant", "tenant ID (default: the context's tenant)")
	flags.Var(&file, "config", "client configuration file instead of a context")
	flags.BoolVar(&version, "version", false, "print version")
	flags.StringVar(&peerID, "peer", "", "configured target peer ID (default first)")
	flags.DurationVar(&timeout, "timeout", 15*time.Second, "request deadline")
	flags.Usage = func() {
		commandHelp(diagnostic)
		fmt.Fprint(diagnostic, globalDefaults(flags))
		fmt.Fprintln(diagnostic, "\nTo never prompt, set SFC_NONINTERACTIVE=1. A script gives the wallet password in a mode 0600 file named by SFC_WALLET_PASSWORD_FILE.")
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	args = flags.Args()
	var operationReason *control.OperationReason
	if reasonText.set || incidentID.set || approvedBy.set {
		reason := control.OperationReason{Text: reasonText.value, IncidentID: incidentID.value, ApprovedBy: approvedBy.value}
		allowed := len(args) > 0 && (args[0] == "manage" || args[0] == "compose" || args[0] == "registry")
		if !allowed || !reason.Valid() {
			return failure(diagnostic, errors.New("invalid operation reason or unsupported command"), 2)
		}
		operationReason = &reason
	}

	if userName.set && !cliprofile.ValidUsername(userName.value) {
		return failure(diagnostic, cliprofile.ErrInput, 2)
	}
	if clusterName.set && (file.set || !cliprofile.ValidName(clusterName.value)) || tenantName.set && !cliprofile.ValidKeyName(tenantName.value) {
		return failure(diagnostic, cliprofile.ErrSelection, 2)
	}
	if version || len(args) == 1 && args[0] == "version" {
		fmt.Fprintln(out, buildinfo.Line("sfcli"))
		return 0
	}
	if len(args) == 3 && args[0] == "identity" && args[1] == "create" {
		if strings.HasPrefix(args[2], "-") {
			return failure(diagnostic, errors.New("identity create needs a directory, not an option (usage: sfcli identity create DIR)"), 2)
		}
		if clusterName.set || tenantName.set || userName.set || accountPassword.set || noInput {
			return failure(diagnostic, cliprofile.ErrSelection, 2)
		}
		self, err := identity.Create(args[2])
		if err != nil {
			return failure(diagnostic, err, 1)
		}
		fmt.Fprintln(out, self.Actor())
		return 0
	}
	if len(args) == 0 {
		flags.Usage()
		return 2
	}
	if args[0] == "wallet" {
		if clusterName.set || tenantName.set || userName.set || accountPassword.set || noInput {
			return failure(diagnostic, errors.New("wallet options belong after the wallet subcommand"), 2)
		}
		return runWallet(args[1:], out, diagnostic)
	}
	if args[0] == "compose" {
		// Kept only for the flow tests and tests/kvm until the final
		// cleanup ports them; people use 'sfcli app', which runs the same flows.
		fmt.Fprintln(diagnostic, "'sfcli compose' is going away; use 'sfcli app' (sfcli app --help).")
	}
	if userHelp(args, diagnostic) {
		return 0
	}
	if timeout <= 0 || timeout > 5*time.Minute {
		return failure(diagnostic, errors.New("timeout must be in (0,5m]"), 2)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return failure(diagnostic, err, 2)
	}
	selected, err := resolveCommandProfile(home, clusterName.value, file.value, tenantName.value)
	if err != nil {
		return failure(diagnostic, err, 2)
	}
	c := selected.Client
	explicitTimeout := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "timeout" {
			explicitTimeout = true
		}
	})
	if !explicitTimeout && selected.Target.Timeout != 0 {
		timeout = selected.Target.Timeout
	}
	if peerID == "" {
		peerID = selected.Target.Peer
	}
	return runUserWithAccount(args, c, home, peerID, timeout, accountOptions{OperationReason: operationReason, User: userName.value, Password: accountPassword, NoInput: noInput, Target: selected.Target, TenantName: tenantName.value}, out, diagnostic)
}
func failure(out io.Writer, err error, code int) int {
	fmt.Fprintln(out, err)
	// A document refusal found by the local parse says the line and what to
	// write instead (Detail is not part of the error text).
	var input *deployment.InputError
	if errors.As(err, &input) && input.Detail != "" {
		fmt.Fprintf(out, "  %s\n", input.Detail)
	}
	// The input-conflict refusal names no cause in its text; say which check
	// refused (symbolic, safe to print).
	if reason, ok := deployment.InputsRefusalCode(err); ok {
		fmt.Fprintf(out, "reason: %s\n", reason)
	}
	// A bare refusal says nothing about the check on purpose (it must not
	// tell a stranger more than "no"). The node that refused it keeps the
	// specific reason: say where an administrator reads it.
	var remote *userauth.Error
	if errors.As(err, &remote) && remote.Refusal == nil && (remote.Code == "denied" || remote.Code == "invalid") {
		fmt.Fprintln(out, "no reason came with this refusal; the node that refused it records the check at diagnostics debug (sfcli node inspect NODE refusals, with the diagnostics-read grant)")
	}
	return code
}

// hiddenGlobalOptions are accepted for the commands that still read them but
// are not offered: the new commands refuse both, and the way to the same end
// is SFC_NONINTERACTIVE=1 and SFC_WALLET_PASSWORD_FILE.
var hiddenGlobalOptions = map[string]bool{"no-input": true, "wallet-password-fd": true}

// globalDefaults is flag.PrintDefaults without the hidden options.
func globalDefaults(flags *flag.FlagSet) string {
	var b strings.Builder
	old := flags.Output()
	flags.SetOutput(&b)
	flags.PrintDefaults()
	flags.SetOutput(old)
	var out []string
	lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		name := strings.Fields(lines[i])
		if len(name) > 0 && strings.HasPrefix(name[0], "-") && hiddenGlobalOptions[strings.TrimLeft(name[0], "-")] {
			for i+1 < len(lines) && strings.HasPrefix(lines[i+1], "    \t") {
				i++
			}
			continue
		}
		out = append(out, lines[i])
	}
	return strings.Join(out, "\n") + "\n"
}
