// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cliprofile"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/federation"
	"github.com/jay94ks/seafield/internal/registry"
)

// Compat-federation credentials (external JWT exchange): a trust rule for
// an outside issuer's JWTs (a CI's OIDC tokens). Public keys are
// registered here beforehand; the cluster never fetches them.

// jwkMembers is a key's public members, all a stored key keeps.
type jwkMembers struct {
	Kty string `json:"kty"`
	Crv string `json:"crv,omitempty"`
	X   string `json:"x,omitempty"`
	Y   string `json:"y,omitempty"`
	N   string `json:"n,omitempty"`
	E   string `json:"e,omitempty"`
	Kid string `json:"kid,omitempty"`
	Alg string `json:"alg,omitempty"`
	D   string `json:"d,omitempty"`
}

func jwkAlg(k jwkMembers) string {
	if k.Alg != "" {
		return k.Alg
	}
	switch {
	case k.Kty == "OKP" && k.Crv == "Ed25519":
		return federation.AlgEdDSA
	case k.Kty == "EC" && k.Crv == "P-256":
		return federation.AlgES256
	case k.Kty == "RSA":
		return federation.AlgRS256
	}
	return ""
}

// federationKeys reads a JWK or a JWKS document ({"keys":[…]}); kid names
// a single JWK that has none. Only public members are kept.
func federationKeys(raw []byte, kid string) ([]access.FederationKey, error) {
	var doc struct {
		Keys []jwkMembers `json:"keys"`
	}
	var list []jwkMembers
	if json.Unmarshal(raw, &doc) == nil && doc.Keys != nil {
		list = doc.Keys
		if kid != "" {
			return nil, cli.Usagef("--kid is for a single JWK; a JWKS names each key's kid")
		}
	} else {
		var one jwkMembers
		if err := json.Unmarshal(raw, &one); err != nil {
			return nil, errors.New("the key file is neither a JWK nor a JWKS document")
		}
		if kid != "" {
			one.Kid = kid
		}
		list = []jwkMembers{one}
	}
	var out []access.FederationKey
	for _, k := range list {
		if k.D != "" {
			return nil, errors.New("the key file holds a private key; give the public key only")
		}
		alg := jwkAlg(k)
		if k.Kid == "" {
			return nil, cli.Usagef("a key has no kid; give --kid")
		}
		public := k
		public.Kid, public.Alg = "", ""
		jwk, _ := json.Marshal(public)
		if _, err := federation.PublicKey(alg, jwk); err != nil {
			return nil, fmt.Errorf("key %s: not a usable EdDSA, ES256 or RS256 (2048–4096 bit) public key", k.Kid)
		}
		out = append(out, access.FederationKey{Kid: k.Kid, Alg: alg, JWK: string(jwk)})
	}
	return out, nil
}

// federationClaims reads --claim NAME=VALUE; a value ending in * is a
// prefix.
func federationClaims(list []string) ([]access.FederationClaim, error) {
	var out []access.FederationClaim
	for _, item := range list {
		name, value, ok := strings.Cut(item, "=")
		if !ok || name == "" || value == "" {
			return nil, cli.Usagef("--claim %q: give NAME=VALUE (VALUE* for a prefix)", item)
		}
		c := access.FederationClaim{Name: name, Value: value}
		if strings.HasSuffix(value, "*") {
			c.Value, c.Prefix = strings.TrimSuffix(value, "*"), true
			// A shared issuer's subjects share their kind ("repo:"); a
			// prefix that stops right after it takes every subject of
			// the issuer, other owners' too.
			if c.Value == "" || name == "sub" && strings.Index(c.Value, ":") == len(c.Value)-1 {
				return nil, cli.Usagef("--claim %q: a sub prefix must name the subject past its kind (repo:OWNER/NAME:…), not every subject of the issuer", item)
			}
		}
		out = append(out, c)
	}
	if !slices.ContainsFunc(out, func(c access.FederationClaim) bool { return c.Name == "sub" }) {
		return nil, cli.Usagef("give a --claim sub=… rule")
	}
	return out, nil
}

type compatFederationRequest struct {
	name, account, expires, issuer, audience, keyFile, kid, maxLifetime string
	claims, purposes, tenants                                           []string
	cluster, readOnly                                                   bool
}

func createCompatFederation(c *cli.Context, g *globals, r compatFederationRequest) error {
	if !lifecycle.ValidID(r.name) {
		return cli.Usagef("--name: a rule name of lowercase letters, digits and dashes")
	}
	if r.account != "" && !cliprofile.ValidUsername(r.account) {
		return cli.Usagef("--account %q is not a user name", r.account)
	}
	if r.issuer == "" || r.audience == "" || r.keyFile == "" {
		return cli.Usagef("give --issuer, --audience and --key-file")
	}
	claims, err := federationClaims(r.claims)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(r.keyFile)
	if err != nil {
		return err
	}
	keys, err := federationKeys(raw, r.kid)
	if err != nil {
		return err
	}
	rule := &access.FederationRule{Issuer: r.issuer, Audience: r.audience, Claims: claims, Keys: keys}
	if r.maxLifetime != "" {
		if rule.MaxAccessSeconds, err = parseExpires(r.maxLifetime); err != nil {
			return err
		}
	}
	var expiresIn int64
	if r.expires != "" {
		if expiresIn, err = parseExpires(r.expires); err != nil {
			return err
		}
	}
	s, err := openSession(g, c)
	if err != nil {
		return err
	}
	defer s.Close()
	target, err := compatTarget(c, g, s, r.account)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(target.Credentials, func(v access.PublicCredential) bool { return v.ID == r.name }) {
		return fmt.Errorf("%s already has a credential named %s", target.Username, r.name)
	}
	if r.account != "" && !r.cluster && len(r.tenants) == 0 {
		return cli.Usagef("for another account, give --scope-tenant or --cluster")
	}
	scope, err := compatScope(c, g, s, r.tenants, r.cluster)
	if err != nil {
		return err
	}
	v := access.Credential{ID: r.name, Method: access.CompatFederation, Enabled: true, Purposes: r.purposes, Tenants: scope, Cluster: r.cluster, ReadOnly: r.readOnly, Federation: rule}
	if expiresIn != 0 {
		v.ExpiresAt = time.Now().Unix() + expiresIn
	}
	summary := fmt.Sprintf("user compat create --kind federation --name %s --issuer %s", r.name, r.issuer)
	if _, err = g.send(c, s, change{Summary: summary, Action: control.AddCompatFederationAction, Expected: target.Revision, Payload: access.CompatFederationChange{User: target.ID, Credential: v}}); err != nil {
		return err
	}
	fmt.Fprintf(c.Err, "federation rule %s added to %s with %d key(s). Exchange a token with sfcli user compat exchange\n", r.name, target.Username, len(keys))
	return nil
}

func userCompatKeysCommand(g *globals) *cli.Command {
	var account, keyFile, kid string
	var remove stringList
	return &cli.Command{
		Name:  "keys",
		Args:  "NAME [--add-file FILE [--kid KID]] [--remove KID...] [--account USER]",
		Short: "Add or remove a federation rule's registered public keys",
		Long: `Add keys from a JWK or JWKS file and remove keys by kid, in one change at the
rule's current revision. One key always stays. When the issuer rotates its
signing key, add the new key before it is used and remove the old one
after: the cluster never fetches keys, and a token signed by an
unregistered key is refused.`,
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&keyFile, "add-file", "", "JWK or JWKS `file` with keys to add")
			fs.StringVar(&kid, "kid", "", "the `kid` of a single JWK that has none")
			fs.Var(&remove, "remove", "`kid` of a key to remove (repeat)")
			fs.StringVar(&account, "account", "", "another account's rule (system administrator)")
		},
		Run: guard(func(c *cli.Context, args []string) error {
			if len(args) != 1 {
				return cli.Usagef("expected the rule NAME")
			}
			var add []access.FederationKey
			if keyFile != "" {
				raw, err := os.ReadFile(keyFile)
				if err != nil {
					return err
				}
				if add, err = federationKeys(raw, kid); err != nil {
					return err
				}
			}
			if len(add)+len(remove) == 0 {
				return cli.Usagef("give --add-file or --remove")
			}
			s, err := openSession(g, c)
			if err != nil {
				return err
			}
			defer s.Close()
			target, err := compatTarget(c, g, s, account)
			if err != nil {
				return err
			}
			i := slices.IndexFunc(target.Credentials, func(v access.PublicCredential) bool {
				return v.ID == args[0] && v.Method == access.CompatFederation
			})
			if i < 0 {
				return fmt.Errorf("%s has no federation rule named %s", target.Username, args[0])
			}
			payload := access.CompatFederationKeys{User: target.ID, Credential: args[0], Add: add, Remove: []string(remove)}
			_, err = g.send(c, s, change{Summary: "user compat keys " + args[0], Action: control.ChangeCompatFederationKeysAction, Expected: target.Credentials[i].Revision, Payload: payload})
			return err
		}),
	}
}

func userCompatExchangeCommand(g *globals) *cli.Command {
	var registryHost, tokenFile, user, caFile string
	return &cli.Command{
		Name:  "exchange",
		Args:  "--registry HOST[:PORT] --account NAME --token-file FILE|-",
		Short: "Exchange an outside JWT (a CI's OIDC token) for an access token",
		Long: `Send an outside issuer's JWT to a registry's token endpoint (OAuth2 token
exchange) for the account named by --account, and print the access token on standard
output: use it as the password with that user name. Exactly one of the
account's federation rules must take the JWT. The access token lasts the
rule's cap, the cluster's access token lifetime or the JWT's own end,
whichever comes first. Each JWT is exchanged once per node.`,
		Flags: func(fs *flag.FlagSet) {
			fs.StringVar(&registryHost, "registry", "", "registry `authority` (HOST[:PORT])")
			fs.StringVar(&user, "account", "", "the `account` the rule belongs to")
			fs.StringVar(&tokenFile, "token-file", "", "`file` holding the JWT, or - for standard input")
			fs.StringVar(&caFile, "ca-file", "", "PEM `file` with the registry's CA certificate (default: the system's)")
		},
		Run: guard(func(c *cli.Context, args []string) error {
			if len(args) != 0 || registryHost == "" || user == "" || tokenFile == "" || strings.ContainsAny(registryHost, "/?#@ ") {
				return cli.Usagef("give --registry HOST[:PORT], --account NAME and --token-file FILE")
			}
			var raw []byte
			var err error
			if tokenFile == "-" {
				raw, err = io.ReadAll(io.LimitReader(c.In, federation.MaxToken+1))
			} else {
				raw, err = os.ReadFile(tokenFile)
			}
			if err != nil {
				return err
			}
			defer clear(raw)
			jwt := bytes.TrimSpace(raw)
			client, err := refreshClient(caFile)
			if err != nil {
				return err
			}
			form := url.Values{"grant_type": {registry.GrantExchange}, "subject_token": {string(jwt)}, "subject_token_type": {registry.TokenTypeJWT}, "username": {user}, "service": {registryHost}}
			ctx, cancel := g.Deadline(c)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+registryHost+"/token", strings.NewReader(form.Encode()))
			if err != nil {
				return err
			}
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			resp, err := client.Do(req)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			var answer refreshAnswer
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
			_ = json.Unmarshal(body, &answer)
			if resp.StatusCode != http.StatusOK || answer.AccessToken == "" {
				if answer.Error != "" {
					return fmt.Errorf("the registry refused the exchange: %s %s", answer.Error, answer.Description)
				}
				return fmt.Errorf("the registry could not exchange it now (%s)", resp.Status)
			}
			fmt.Fprintln(c.Out, answer.AccessToken)
			fmt.Fprintf(c.Err, "access token for %d seconds\n", answer.ExpiresIn)
			return nil
		}),
	}
}
