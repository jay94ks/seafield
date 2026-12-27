// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cli"
)

// folderBuildReady says whether every server of the cluster takes a folder
// transfer. Any session may ask.
func folderBuildReady(ctx context.Context, s *session) (bool, error) {
	v, err := s.Client.ServerVersion(ctx, s.Target)
	if err != nil {
		return false, fmt.Errorf("ask %s what the cluster supports: %w", cli.NodeName(s.Target.ID), err)
	}
	return slices.Contains(v.ClusterFeatures, buildinfo.AppFolderBuildV1.String()), nil
}

// folderBuildMissing words the refusal of a folder build on a cluster that
// cannot take one. It names the nodes without the feature when the account may
// read the node list.
func folderBuildMissing(ctx context.Context, s *session) error {
	const what = "building a local folder is not supported yet: not every node of the cluster runs a version with it"
	status, err := readRaftStatus(ctx, s, s.Client.RaftStatusPage)
	if err != nil {
		return fmt.Errorf("%s; 'sfcli cluster upgrade status' (system administrator) shows each node's version", what)
	}
	var lacking []string
	for _, n := range status.Nodes {
		if !slices.Contains(n.Features, buildinfo.AppFolderBuildV1.String()) {
			name := cli.NodeName(n.Node)
			if n.Version != "" {
				name += " (" + n.Version + ")"
			}
			lacking = append(lacking, name)
		}
	}
	if len(lacking) == 0 {
		return fmt.Errorf("%s yet; try again shortly", what)
	}
	return fmt.Errorf("%s: %s", what, strings.Join(lacking, ", "))
}
