// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth"
)

// unknownToThisBuild lists the features peer announced that this sfcli was
// not built with: a cluster newer than the client.
func unknownToThisBuild(peer buildinfo.Features) []string {
	var out []string
	for _, f := range peer.List() {
		if !buildinfo.Own.Has(f) {
			out = append(out, f.String())
		}
	}
	return out
}

// skewError says that this sfcli is older than the cluster when err is the
// bare input-conflict refusal a client gives for a plan it cannot decode, and
// the node it talks to announced features this build does not have. Any other
// error, or a node that announced nothing newer, passes through unchanged: the
// refusal is then about the input, not the client.
func skewError(ctx context.Context, c userauth.Client, target sfcp.Peer, err error) error {
	if err == nil || !errors.Is(err, deployment.ErrInputs) || c.Mesh == nil {
		return err
	}
	session, dialErr := c.Mesh.Dial(ctx, target)
	if dialErr != nil {
		return err
	}
	return skewFrom(buildinfo.Version(), session.PeerVersion(), session.PeerFeatures(), err)
}

func skewFrom(own, server string, peer buildinfo.Features, err error) error {
	missing := unknownToThisBuild(peer)
	if len(missing) == 0 {
		return err
	}
	shown := missing
	if len(shown) > 3 {
		shown = append(shown[:3:3], fmt.Sprintf("and %d more", len(missing)-3))
	}
	if server == "" {
		server = "newer"
	}
	return fmt.Errorf("this sfcli (%s) is older than the cluster's sfcd (%s): it does not know %s; update sfcli (%w)", own, server, strings.Join(shown, ", "), err)
}
