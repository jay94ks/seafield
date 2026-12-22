// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

// The default (table) output of the three reads below used to be the raw
// value as YAML: byte arrays printed as lists of numbers and nodes by id.
// Here they are tables with node names and keys and UUIDs as text. -o json and
// -o yaml keep the value as it was, for scripts.

func hex32(b [32]byte) string {
	if b == ([32]byte{}) {
		return ""
	}
	return hex.EncodeToString(b[:])
}

// uuidText writes 16 bytes as 8-4-4-4-12 hex.
func uuidText(b [16]byte) string {
	if b == ([16]byte{}) {
		return ""
	}
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func sizeOf(v uint64) string { return cli.Size(v).String() }

func sizePtr(v *uint64) string {
	if v == nil {
		return ""
	}
	return sizeOf(*v)
}

// capacityRows is `node storage space`: one row per filesystem of a node.
func capacityRows(caps []nodestorage.Capacity) cli.Rows {
	t := cli.Rows{Header: []string{"node", "filesystem", "uuid", "roots", "total", "free", "available"}}
	for _, c := range caps {
		t.Add(cli.NodeName(c.Node), c.Filesystem, uuidText(c.UUID), c.Roots, sizeOf(c.Total), sizeOf(c.Free), sizeOf(c.Available))
	}
	return t
}

// fields is a two-column table of what one thing is.
type fields struct{ cli.Rows }

func newFields() *fields { return &fields{cli.Rows{Header: []string{"field", "value"}}} }

func (f *fields) add(name string, value any) { f.Add(name, value) }

// nodeDetailRows is `node show` for people.
func nodeDetailRows(d nodeDetail) cli.Rows {
	f := newFields()
	p := d.Member.Peer
	name := string(p.Name)
	if name == "" {
		name = cli.NodeName(p.ID)
	}
	f.add("node", name)
	if d.State != "" {
		f.add("state", d.State)
	}
	f.add("phase", d.Member.Phase)
	f.add("voter", p.Voter)
	f.add("endpoint", p.Endpoint)
	f.add("address", d.Member.Address)
	f.add("key", p.Key)
	if d.Lifecycle != nil {
		f.add("admits work", d.Lifecycle.AdmitsWork)
		if c := d.Lifecycle.Scheduling; c.Enabled {
			f.add("cordoned", strings.TrimSpace("by "+c.CordonedBy+" "+c.Reason))
		}
	}
	if s := d.Summary; s != nil {
		f.add("status", s.State)
		f.add("ready", s.Ready)
		if s.Reason != "" {
			f.add("reason", s.Reason)
		}
		if s.Stale {
			f.add("observation", "stale")
		}
		if a := s.Admin; a != nil {
			f.add("role", a.Role)
			f.add("version", a.Version)
			f.add("disk used", sizePtr(a.DiskUsed))
			f.add("disk total", sizePtr(a.DiskTotal))
		}
	}
	return f.Rows
}

// volumeRows is `volume show` for people.
func volumeRows(v control.VolumeView) cli.Rows {
	f := newFields()
	f.add("volume", v.Key)
	f.add("tenant", v.Scope.Tenant)
	f.add("app", v.Scope.App)
	f.add("id", v.Scope.ID)
	if v.Scope.Registry != "" {
		f.add("registry", v.Scope.Registry)
	}
	f.add("kind", v.Kind)
	f.add("storage", v.Storage)
	f.add("phase", v.Phase)
	f.add("node", cli.NodeName(v.Owner.Node))
	f.add("native", v.Owner.Native)
	f.add("owner key", hex32(v.Owner.Key))
	f.add("binding", hex32(v.NativeBinding))
	f.add("retain", v.Retain)
	f.add("consumers", v.Consumers)
	if v.CapacityBytes != 0 {
		f.add("size", sizeOf(v.CapacityBytes))
	}
	f.add("used", sizePtr(v.UsedBytes))
	f.add("revision", fmt.Sprint(v.Revision))
	if v.MovePhase != "" {
		f.add("move", fmt.Sprintf("%s to %s", v.MovePhase, cli.NodeName(v.TargetNode)))
	}
	if v.ArchiveID != "" {
		f.add("archive", v.ArchiveID+" "+v.ArchivePhase)
	}
	return f.Rows
}
