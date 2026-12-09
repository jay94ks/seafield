// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cliprofile"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/recoverycard"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/wallet"
)

// Recovery cards (devel/design/credential-recovery-cards.md): the card
// files, `sfcli recover` and `sfcli recovery approve`.

const defaultManagementSocket = "/run/sfcdp.sock"

// writeCardFiles writes a card's sheet before anything that depends on it
// is committed: out is a .png or .md file, or "" for both kinds as
// recovery-card-SERIAL.png and .md in the current directory. Files are new
// (never overwritten) and 0600. It returns the paths written.
func writeCardFiles(sheet api.RecoveryCardSheet, out string) ([]string, error) {
	s := recoverycard.Sheet{Serial: sheet.Serial, Issued: time.Unix(sheet.IssuedAt, 0).Format("2006-01-02"), Values: sheet.Values}
	defer s.Destroy()
	var paths []string
	switch ext := strings.ToLower(filepath.Ext(out)); {
	case out == "":
		base := "recovery-card-" + recoverycard.PrintedSerial(sheet.Serial)
		paths = []string{base + ".png", base + ".md"}
	case ext == ".png" || ext == ".md":
		paths = []string{out}
	default:
		return nil, cli.Usagef("--card-out must name a .png or .md file")
	}
	var written []string
	for _, path := range paths {
		var raw []byte
		var err error
		if strings.EqualFold(filepath.Ext(path), ".png") {
			raw, err = s.PNG()
		} else {
			raw, err = s.Markdown()
		}
		if err == nil {
			// Never remove a file that was already there.
			if err = writeNewFile(path, raw); err != nil && !errors.Is(err, fs.ErrExist) {
				os.Remove(path)
			}
		}
		clear(raw)
		if err != nil {
			return written, fmt.Errorf("could not write the recovery card to %s: %w", path, err)
		}
		written = append(written, path)
	}
	return written, nil
}

// cardNotice tells where the card went and what to do with it.
func cardNotice(c *cli.Context, paths []string, handOver bool) {
	fmt.Fprintf(c.Err, "Recovery card written to %s.\n", strings.Join(paths, " and "))
	if handOver {
		fmt.Fprintln(c.Err, "Hand it to the user, then delete the file: it is not shown again.")
		return
	}
	fmt.Fprintln(c.Err, "Print it or keep it offline, then delete the file: it is not shown again.")
}

func recoveryCommand(g *globals) *cli.Command {
	return &cli.Command{
		Name:  "recovery",
		Short: "Approve a new recovery card as root on a voter",
		Sub:   []*cli.Command{recoveryApproveCommand(g)},
	}
}

func recoveryApproveCommand(g *globals) *cli.Command {
	var request, socket, cardOut string
	var username string
	return &cli.Command{
		Name:  "approve",
		Args:  "USER | --request-id ID",
		Short: "Add this voter's root approval for a new recovery card",
		Long: `Run as root on a voter, through its management socket. USER starts a
request (or joins the one in progress) and prints its ID; run
'sfcli recovery approve --request-id ID' as root on other voters. The
approval that reaches a majority of the voters makes the new card on this
node and writes it here (--card-out, default recovery-card-SERIAL.png and
.md); the old card stops working. Each approval asks for confirmation; -y
does not skip it.`,
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&request, "request-id", "", "join the request with this `ID`")
			fs.StringVar(&socket, "socket", defaultManagementSocket, "this node's management `socket`")
			fs.StringVar(&cardOut, "card-out", "", "write the new card to this `file` (.png or .md)")
		},
		Run: func(c *cli.Context, args []string) error {
			if len(args) == 1 {
				username = args[0]
			}
			if len(args) > 1 || (username == "") == (request == "") {
				return cli.Usagef("approve takes USER or --request-id ID")
			}
			if username != "" && !cliprofile.ValidUsername(username) || request != "" && !validRecoveryRequestID(request) {
				return cli.Usagef("invalid --user or --request-id")
			}
			if cardOut != "" {
				if ext := strings.ToLower(filepath.Ext(cardOut)); ext != ".png" && ext != ".md" {
					return cli.Usagef("--card-out must name a .png or .md file")
				}
			}
			if os.Geteuid() != 0 {
				return errors.New("run this as root on a voter: the node takes the approval only from root on its own socket")
			}
			p := g.Prompter(c)
			p.Yes = false
			if !p.Interactive || p.NoInput {
				return errors.New("recovery approve asks for confirmation on a terminal and -y does not skip it: run it in an interactive root shell (for example sudo -i, or ssh -t)")
			}
			client, target, closeClient, err := localRootClient(g, c, socket)
			if err != nil {
				return err
			}
			defer closeClient()
			q := api.RecoveryApproveQuery{Username: username, Request: request, DryRun: true}
			ctx, cancel := g.Deadline(c)
			preview, code, err := client.RecoveryApprove(ctx, target, q)
			cancel()
			if err != nil {
				return err
			}
			switch code {
			case "ok":
			case "already-approved":
				printApproveState(c, preview)
				return errors.New("this voter already approved this request; run the command on another voter")
			default:
				return recoveryApproveRefused(code)
			}
			printApproveState(c, preview)
			if err = p.Confirm("Approve a new recovery card for " + preview.Username + "?"); err != nil {
				return err
			}
			// USER keeps its name and sends the previewed ID, which the node
			// opens; --request-id joins that ID.
			q.DryRun, q.Request = false, preview.Request
			ctx, cancel = g.Deadline(c)
			reply, code, err := client.RecoveryApprove(ctx, target, q)
			cancel()
			if err != nil {
				return err
			}
			if code != "ok" {
				return recoveryApproveRefused(code)
			}
			if reply.Card != nil {
				defer clear(reply.Card.Values[:])
				paths, err := writeCardFiles(*reply.Card, cardOut)
				if err != nil {
					return fmt.Errorf("%w; the new card is active and cannot be shown again: start a new request", err)
				}
				fmt.Fprintf(c.Out, "new recovery card for %s issued (%d of %d approvals)\n", reply.Username, reply.Approvals, reply.Needed)
				cardNotice(c, paths, true)
				return nil
			}
			fmt.Fprintf(c.Out, "approved %s for %s: %d of %d approvals\n", reply.Request, reply.Username, reply.Approvals, reply.Needed)
			fmt.Fprintf(c.Err, "Run as root on another voter: sfcli recovery approve --request-id %s\n", reply.Request)
			return nil
		},
	}
}

func validRecoveryRequestID(id string) bool {
	if len(id) != 17 || id[0] != 'r' {
		return false
	}
	for _, r := range id[1:] {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return false
		}
	}
	return true
}

func printApproveState(c *cli.Context, r api.RecoveryApproveReply) {
	card := r.CardState
	if r.CardSerial != "" {
		card += " (serial " + r.CardSerial + "…)"
	}
	fmt.Fprintf(c.Err, "User:       %s\nCard:       %s\nRequest:    %s (since %s)\nApprovals:  %d of %d needed\n", r.Username, card, r.Request, time.Unix(r.RequestAt, 0).Format("2006-01-02 15:04 MST"), r.Approvals, r.Needed)
}

func recoveryApproveRefused(code string) error {
	switch code {
	case "conflict":
		return errors.New("another approval landed at the same time; run the command again")
	case "unavailable":
		return errors.New("the node cannot take approvals now (no quorum or its credential store is not ready); try again")
	}
	return errors.New("refused: run this as root on a voter, for an existing account that is not automation-only; an expired request ID needs a new request: sfcli recovery approve USER")
}

// localRootClient is a client of this node's own management socket with a
// throwaway key: root on the socket is the authority, not a login.
func localRootClient(g *globals, c *cli.Context, socket string) (userauth.Client, sfcp.Peer, func(), error) {
	ctx, cancel := g.Deadline(c)
	public, err := discoverNode(ctx, "unix", socket)
	cancel()
	if err != nil {
		return userauth.Client{}, sfcp.Peer{}, nil, fmt.Errorf("cannot reach this node's socket %s: %w", socket, err)
	}
	self, err := identity.Ephemeral()
	if err != nil {
		return userauth.Client{}, sfcp.Peer{}, nil, err
	}
	target := sfcp.Peer{ID: public.Node, Endpoint: "unix://" + socket, Policy: sfcp.Policy{Key: sfcp.Identity(public.Key), Respond: true}}
	mesh, err := sfcp.NewTransport(self, public.Cluster, func(key sfcp.Identity) (sfcp.Peer, bool) { return target, key == target.Key })
	if err != nil {
		clear(self.Private)
		return userauth.Client{}, sfcp.Peer{}, nil, err
	}
	closeAll := func() {
		mesh.Close()
		clear(self.Private)
	}
	return userauth.Client{Mesh: mesh, Self: self, Cluster: public.Cluster, Peers: []sfcp.Peer{target}}, target, closeAll, nil
}

func checkCardOut(out string) error {
	if ext := strings.ToLower(filepath.Ext(out)); out != "" && ext != ".png" && ext != ".md" {
		return cli.Usagef("--card-out must name a .png or .md file")
	}
	return nil
}

// firstCard asks a voter for u's first recovery card when u never had a
// key, a password or a card, and writes it before anything commits it. It
// is nil when the account gets none; then it says so and how to get one.
func firstCard(c *cli.Context, g *globals, s *session, u access.User, out string) (*access.Credential, error) {
	if u.AutomationOnly || u.PrimarySeen || slices.ContainsFunc(u.Credentials, func(v access.Credential) bool {
		return v.Method == access.PrivateKey || v.Method == access.Password || v.Method == access.RecoveryCard
	}) {
		return nil, nil
	}
	peers := append([]sfcp.Peer{s.Target}, s.Client.Peers...)
	var reply api.RecoveryCardNewReply
	var err error
	for i, p := range peers {
		if i > 0 && p.Key == s.Target.Key {
			continue
		}
		ctx, cancel := g.Deadline(c)
		reply, err = s.Client.RecoveryCardNew(ctx, p, s.Stored.Session, u.ID)
		cancel()
		var refused *userauth.Error
		if err == nil || !errors.As(err, &refused) || refused.Code != "not-session-issuer" {
			break
		}
	}
	defer clear(reply.Card.Values[:])
	var refused *userauth.Error
	if errors.As(err, &refused) && (refused.Code == "denied" || refused.Code == "not-session-issuer") {
		fmt.Fprintf(c.Err, "No recovery card for %s: the cluster does not issue one now (recovery cards not on yet, or the account had a key or password before). Root on a majority of voters can issue one later: sfcli recovery approve %s\n", u.Username, u.Username)
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("could not get a recovery card for %s: %w", u.Username, err)
	}
	paths, err := writeCardFiles(reply.Card, out)
	if err != nil {
		return nil, err
	}
	cardNotice(c, paths, s.Stored.Session.User != u.ID)
	return &reply.Credential, nil
}

func recoverCommand(g *globals) *cli.Command {
	var cardOut, newKey string
	var newPassword bool
	return &cli.Command{
		Name:  "recover",
		Args:  "USER",
		Short: "Recover an account with its recovery card when every login method is lost",
		Long: `Asks for the card's serial and ten of its cells, on the terminal (never
with SFC_NONINTERACTIVE=1). A right answer replaces the card: the new one
is written first (--card-out, default recovery-card-SERIAL.png and .md),
then a new wallet key (--new-key NAME) or password (--new-password) goes on
the account, and each old login method can be turned off. More than three
wrong answers lock the card for good; then root on a majority of voters
issues a new one ('sfcli recovery approve USER').`,
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&cardOut, "card-out", "", "write the new card to this `file` (.png or .md)")
			fs.StringVar(&newKey, "new-key", "", "make this wallet `key` and add it to the account")
			fs.BoolVar(&newPassword, "new-password", false, "set a new password instead of a key")
		},
		Run: func(c *cli.Context, args []string) error {
			if len(args) != 1 || !cliprofile.ValidUsername(args[0]) {
				return cli.Usagef("recover takes one USER")
			}
			username := args[0]
			if err := checkCardOut(cardOut); err != nil {
				return err
			}
			if (newKey == "") == !newPassword {
				return cli.Usagef("give --new-key NAME or --new-password")
			}
			if newKey != "" && !cliprofile.ValidKeyName(newKey) {
				return cli.Usagef("--new-key %q is not a valid key name", newKey)
			}
			in, ok := c.In.(*os.File)
			if g.noInput || !ok || !term.IsTerminal(int(in.Fd())) {
				return errors.New("recovery reads the card on a terminal; it does not run without one or with SFC_NONINTERACTIVE=1")
			}
			client, peers, closeClient, err := recoveryClient(g)
			if err != nil {
				return err
			}
			defer closeClient()
			// Any voter answers; the others say so and are skipped.
			var ticket api.RecoveryTicket
			var voter sfcp.Peer
			for _, p := range peers {
				ctx, cancel := g.Deadline(c)
				ticket, voter, err = client.RecoveryChallenge(ctx, p, username)
				cancel()
				var refused *userauth.Error
				if err == nil || !errors.As(err, &refused) || refused.Code != "not-session-issuer" {
					break
				}
			}
			if err != nil {
				return recoverRefused(err)
			}
			serial, answers, err := readCard(c, in, ticket.Question)
			if err != nil {
				return err
			}
			ctx, cancel := g.Deadline(c)
			result, err := client.RecoveryAnswer(ctx, voter, ticket, serial, answers)
			cancel()
			clear(answers[:])
			if err != nil {
				if refused := recoverRefused(err); refused != err {
					return refused
				}
				// The answer may have been counted, or a right one committed
				// with its new card lost on the way back.
				return fmt.Errorf("%w; the answer may already have counted. If this card no longer works, a right answer replaced it and the new card was lost: root on a majority of voters issues another (sfcli recovery approve %s)", err, username)
			}
			if !result.Matched {
				if result.Left == 0 {
					return errors.New("wrong answer; the card is now locked for good: root on a majority of voters issues a new one (sfcli recovery approve " + username + ")")
				}
				return fmt.Errorf("wrong answer; %d more wrong answer(s) lock the card for good", result.Left)
			}
			defer clear(result.Card.Values[:])
			paths, err := writeCardFiles(*result.Card, cardOut)
			if err != nil {
				return fmt.Errorf("%w; the old card no longer works and the new one could not be saved: root on a majority of voters can issue another (sfcli recovery approve %s)", err, username)
			}
			cardNotice(c, paths, false)
			s := &session{Client: client, Target: voter, Stored: userauth.Stored{Session: *result.Session}}
			kept, err := setRecoveredCredential(c, g, s, newKey)
			if err != nil {
				return fmt.Errorf("%w; your new card works: run 'sfcli recover %s' again with it", err, username)
			}
			return turnOffLostCredentials(c, g, s, kept)
		},
	}
}

func recoverRefused(err error) error {
	if errors.Is(err, userauth.ErrRecoveryRefused) {
		return errors.New("복구할 수 없습니다 (cannot recover this account with this card)")
	}
	var refused *userauth.Error
	if errors.As(err, &refused) && refused.Code == "denied" {
		return errors.New("복구할 수 없습니다 (cannot recover this account with this card)")
	}
	return err
}

// recoveryClient is a client of the current context's nodes with a new,
// throwaway session key: there is no login to start from.
func recoveryClient(g *globals) (userauth.Client, []sfcp.Peer, func(), error) {
	if g.context != "" && !cliprofile.ValidName(g.context) {
		return userauth.Client{}, nil, nil, cli.Usagef("--context %q is not a valid context name", g.context)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return userauth.Client{}, nil, nil, err
	}
	selected, err := resolveCommandProfile(home, g.context, "", "")
	if err != nil {
		return userauth.Client{}, nil, nil, err
	}
	clusterID, _ := config.ClusterKey(selected.Client.Cluster)
	var peers []sfcp.Peer
	known := map[sfcp.Identity]sfcp.Peer{}
	for _, p := range selected.Client.Peers {
		key, _ := identity.ParseKey(p.Key)
		peer := sfcp.Peer{ID: p.ID, Endpoint: p.Endpoint, Policy: sfcp.Policy{Key: sfcp.Identity(key), Respond: true}}
		known[peer.Key] = peer
		if p.ID == selected.Target.Peer {
			peers = append([]sfcp.Peer{peer}, peers...)
		} else {
			peers = append(peers, peer)
		}
	}
	if len(peers) == 0 {
		return userauth.Client{}, nil, nil, errors.New("the context names no reachable server")
	}
	self, err := identity.Ephemeral()
	if err != nil {
		return userauth.Client{}, nil, nil, err
	}
	mesh, err := sfcp.NewTransport(self, clusterID, func(key sfcp.Identity) (sfcp.Peer, bool) { p, ok := known[key]; return p, ok })
	if err != nil {
		clear(self.Private)
		return userauth.Client{}, nil, nil, err
	}
	return userauth.Client{Mesh: mesh, Self: self, Cluster: clusterID, Peers: peers}, peers, func() { mesh.Close(); clear(self.Private) }, nil
}

// readCard asks for the serial and each asked cell, hidden like a password.
func readCard(c *cli.Context, in *os.File, q recoverycard.Question) (string, recoverycard.Answer, error) {
	var a recoverycard.Answer
	fmt.Fprint(c.Err, "Card serial (8 characters, as printed): ")
	raw, err := identity.ReadPassword(int(in.Fd()))
	fmt.Fprintln(c.Err)
	if err != nil {
		return "", a, err
	}
	serial := recoverycard.NormalizeSerial(string(raw))
	clear(raw)
	if !recoverycard.ValidSerial(serial) {
		return "", a, errors.New("that is not a card serial; nothing was sent")
	}
	fmt.Fprintln(c.Err, "Type the two characters (00-FF) in each cell (cell 37 is row 3_, column 7):")
	for i, cell := range q {
		fmt.Fprintf(c.Err, "  cell %02d (%d of %d): ", cell, i+1, len(q))
		raw, err := identity.ReadPassword(int(in.Fd()))
		fmt.Fprintln(c.Err)
		if err != nil {
			return "", a, err
		}
		v, ok := cellValue(strings.TrimSpace(string(raw)))
		clear(raw)
		if !ok {
			clear(a[:])
			return "", a, errors.New("each cell is two hex characters, 00 to FF; nothing was sent")
		}
		a[i] = v
	}
	return serial, a, nil
}

// setRecoveredCredential puts the new key (a new wallet key, with its
// proof) or password on the account with the recovery session, and returns
// its ID. An account has one enabled password: the lost one is turned off
// first.
func setRecoveredCredential(c *cli.Context, g *globals, s *session, newKey string) (string, error) {
	ctx, cancel := g.Deadline(c)
	u, err := s.Client.MyCredentials(ctx, s.Target, s.Stored.Session)
	cancel()
	if err != nil {
		return "", err
	}
	if newKey == "" {
		password, err := readNewPassword(c, g)
		if err != nil {
			return "", err
		}
		defer clear(password)
		r := credentials.InitialRequest{Schema: 1, Cluster: s.Client.Cluster, Owner: [32]byte(s.Target.Key), User: u.ID, Username: u.Username, Credential: "password-" + time.Now().UTC().Format("20060102150405"), Profile: credentials.BuiltinProfile, Method: access.Password, ExpectedUserRevision: u.Revision, At: time.Now().Unix()}
		if _, err = rand.Read(r.Operation[:]); err != nil {
			return "", err
		}
		ctx, cancel := g.Deadline(c)
		reply, err := s.Client.StageInitialCredential(ctx, s.Target, s.Stored.Session, r, password)
		cancel()
		if err != nil {
			return "", fmt.Errorf("could not set the password: %w", err)
		}
		if err = submitRecovered(c, g, s, "issue-initial-credential", u.Revision, reply.Fact); err != nil {
			return "", err
		}
		fmt.Fprintf(c.Out, "password of %s set\n", u.Username)
		return r.Credential, nil
	}
	var private ed25519.PrivateKey
	err = withWallet(g, c, true, func(d *wallet.Disk, password []byte) error {
		if _, err := d.Generate(newKey); err != nil {
			return err
		}
		if err := d.Save(password); err != nil {
			return err
		}
		entry, err := d.Get(newKey)
		if err != nil {
			return err
		}
		private = ed25519.NewKeyFromSeed(entry.Seed[:])
		clear(entry.Seed[:])
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("could not make wallet key %s: %w", newKey, err)
	}
	defer clear(private)
	change := access.CredentialAddition{User: u.ID, Credential: access.CredentialKey{ID: newKey, Method: access.PrivateKey, PublicKey: [32]byte(private.Public().(ed25519.PublicKey))}}
	if _, err = rand.Read(change.Challenge[:]); err != nil {
		return "", err
	}
	change.Proof = ed25519.Sign(private, access.CredentialAdditionBytes(s.Client.Cluster, u.Revision, change))
	if err = submitRecovered(c, g, s, "add-credential", u.Revision, change); err != nil {
		return "", err
	}
	fmt.Fprintf(c.Out, "key %s added to %s; log in with: sfcli login %s --key %s\n", newKey, u.Username, u.Username, newKey)
	return newKey, nil
}

// submitRecovered sends one change with the recovery session. It is not
// journaled: the session lives only in this process. If its outcome is
// unknown, the new card recovers the account again.
func submitRecovered(c *cli.Context, g *globals, s *session, action string, expected uint64, payload any) error {
	raw, err := control.ChangeBytes(action, s.Stored.Session.User, expected, payload)
	if err != nil {
		return err
	}
	var want control.Change
	if err = json.Unmarshal(raw, &want); err != nil {
		return err
	}
	var id [8]byte
	if _, err = rand.Read(id[:]); err != nil {
		return err
	}
	ctx, cancel := g.Deadline(c)
	defer cancel()
	op, err := s.Client.Prepare(ctx, s.Target, s.Stored.Session, "recover-"+hex.EncodeToString(id[:]), want)
	if err != nil {
		return err
	}
	reply, err := s.Client.Operation(ctx, s.Target, op, false)
	if err != nil {
		return err
	}
	if reply.Result == nil || reply.Result.Code != state.Applied {
		code := "no result"
		if reply.Result != nil {
			code = string(reply.Result.Code)
		}
		return fmt.Errorf("the cluster did not apply %s (%s)", action, code)
	}
	return nil
}

// turnOffLostCredentials offers to turn off each other login method.
func turnOffLostCredentials(c *cli.Context, g *globals, s *session, kept string) error {
	ctx, cancel := g.Deadline(c)
	u, err := s.Client.MyCredentials(ctx, s.Target, s.Stored.Session)
	cancel()
	if err != nil {
		return err
	}
	p := g.Prompter(c)
	p.Yes = false
	for _, v := range u.Credentials {
		if !v.Enabled || v.Method == access.RecoveryCard || v.ID == kept {
			continue
		}
		if err := p.Confirm(fmt.Sprintf("Turn off %s %s (lost)?", v.Method, v.ID)); err != nil {
			if errors.Is(err, cli.ErrDeclined) {
				continue
			}
			return err
		}
		ctx, cancel := g.Deadline(c)
		u, err = s.Client.MyCredentials(ctx, s.Target, s.Stored.Session)
		cancel()
		if err != nil {
			return err
		}
		if err = submitRecovered(c, g, s, "disable-credential", u.Revision, access.CredentialDisable{User: u.ID, Credential: v.ID}); err != nil {
			return err
		}
		fmt.Fprintf(c.Out, "%s turned off\n", v.ID)
	}
	return nil
}

// cellValue reads one cell as printed: two hex characters, either case.
func cellValue(text string) (byte, bool) {
	if len(text) != 2 {
		return 0, false
	}
	var v byte
	for _, r := range strings.ToUpper(text) {
		switch {
		case r >= '0' && r <= '9':
			v = v<<4 | byte(r-'0')
		case r >= 'A' && r <= 'F':
			v = v<<4 | byte(r-'A'+10)
		default:
			return 0, false
		}
	}
	return v, true
}
