// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/deployment"
	"gopkg.in/yaml.v3"
)

// A file named cluster-app/NAME once held a cluster app's ingress routes.
// They are ingress tree slots now (a cluster-app target), so app diff,
// deploy and down refuse such a file or name.

// errClusterAppRoutes tells the person where cluster app routes went.
func errClusterAppRoutes() error {
	return cli.Usagef("cluster app routes are ingress tree slots now; change them with sfcli ingress tree")
}

// clusterAppRouteFile reports whether FILE is named cluster-app/...; ok false:
// a workspace app file, for the app flows.
func clusterAppRouteFile(file string) (ok bool, err error) {
	raw, err := composeDocument(file)
	if err != nil {
		return false, err
	}
	var head struct {
		Name string `yaml:"name"`
	}
	if yaml.Unmarshal(raw, &head) != nil || !strings.HasPrefix(head.Name, deployment.ClusterAppPrefix) {
		return false, nil
	}
	return true, errClusterAppRoutes()
}
