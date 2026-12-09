// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/credentials"
)

// user compat refresh: a pair compat token's exchange at an access point's
// token endpoint (user account contract (1) "refresh 회전"). This computer
// makes the next refresh and sends only its SHA-256 with the current one;
// the answer is an access token. The next refresh is kept in FILE.next
// before it is sent, so an exchange whose answer was lost is sent again
// with the same next refresh (the cluster answers that retry as before),
// and it replaces FILE only once the exchange succeeded.

type refreshAnswer struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int64  `json:"expires_in"`
	Error       string `json:"error"`
	Description string `json:"error_description"`
}

func readRefreshFile(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	token := bytes.TrimSpace(raw)
	if _, ok := credentials.CompatTokenDigest(token); !ok {
		clear(raw)
		return nil, fmt.Errorf("%s does not hold a compat token refresh", path)
	}
	return token, nil
}

// pendingRefresh is FILE.next: the refresh an earlier unanswered exchange
// sent, or a new one written (and synced) before anything is sent.
func pendingRefresh(path string) ([]byte, error) {
	next := path + ".next"
	if token, err := readRefreshFile(next); err == nil {
		return token, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	token, _, err := credentials.NewCompatToken()
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(next, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err = f.Write(append(bytes.Clone(token), '\n')); err == nil {
		err = f.Sync()
	}
	if err != nil {
		_ = os.Remove(next)
		return nil, err
	}
	return token, nil
}

func refreshClient(caFile string) (*http.Client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%s holds no PEM certificate", caFile)
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	return &http.Client{Transport: transport}, nil
}

func userCompatRefreshCommand(g *globals) *cli.Command {
	var registry, refreshFile, caFile string
	return &cli.Command{
		Name:  "refresh",
		Args:  "--registry HOST[:PORT] --refresh-file FILE",
		Short: "Exchange a pair compat token's refresh for an access token",
		Long: `Exchange the refresh in --refresh-file (from user compat create --kind
token --format pair) at a registry's token endpoint for an access token,
printed on standard output: use it as the password with your user name
(docker login -u NAME --password-stdin). It lasts the cluster's access
token lifetime (cluster access-policy).

Every exchange replaces the refresh: this computer makes the next one, keeps
it in FILE.next until the exchange succeeds, then moves it over FILE. If an
exchange gets no answer, run the command again: it sends the same next
refresh. A refresh used again after it was replaced turns the token off
(COMPAT_REFRESH_REUSED); add a new one then.`,
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&registry, "registry", "", "registry `authority` (HOST[:PORT]) whose token endpoint takes it")
			fs.StringVar(&refreshFile, "refresh-file", "", "`file` holding the refresh")
			fs.StringVar(&caFile, "ca-file", "", "PEM `file` with the registry's CA certificate (default: the system's)")
		},
		Run: guard(func(c *cli.Context, args []string) error {
			if len(args) != 0 {
				return cli.Usagef("expected no arguments")
			}
			if registry == "" || refreshFile == "" || strings.ContainsAny(registry, "/?#@ ") {
				return cli.Usagef("give --registry HOST[:PORT] and --refresh-file FILE")
			}
			current, err := readRefreshFile(refreshFile)
			if err != nil {
				return err
			}
			defer clear(current)
			next, err := pendingRefresh(refreshFile)
			if err != nil {
				return err
			}
			defer clear(next)
			digest, _ := credentials.CompatTokenDigest(next)
			client, err := refreshClient(caFile)
			if err != nil {
				return err
			}
			form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {string(current)}, "sfc_new_refresh_sha256": {digest}, "service": {registry}}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+registry+"/token", strings.NewReader(form.Encode()))
			if err != nil {
				return err
			}
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			resp, err := client.Do(req)
			if err != nil {
				return fmt.Errorf("no answer from %s; run the command again to send the same exchange: %w", registry, err)
			}
			defer resp.Body.Close()
			var answer refreshAnswer
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
			_ = json.Unmarshal(raw, &answer)
			switch {
			case resp.StatusCode == http.StatusOK && answer.AccessToken != "":
			case answer.Error == "invalid_grant" || answer.Error == "invalid_request" || answer.Error == "unsupported_grant_type":
				// Refused for good: this next refresh will not be used.
				_ = os.Remove(refreshFile + ".next")
				return fmt.Errorf("the registry refused the refresh: %s %s", answer.Error, answer.Description)
			default:
				return fmt.Errorf("the registry could not exchange it now (%s); run the command again to send the same exchange", resp.Status)
			}
			if err = os.Rename(refreshFile+".next", refreshFile); err != nil {
				return fmt.Errorf("the exchange succeeded but %s.next could not replace %s; move it yourself: %w", refreshFile, refreshFile, err)
			}
			fmt.Fprintln(c.Out, answer.AccessToken)
			fmt.Fprintf(c.Err, "access token for %d seconds; the new refresh is in %s\n", answer.ExpiresIn, refreshFile)
			return nil
		}),
	}
}
