// SPDX-License-Identifier: Apache-2.0

package exportbundle

import "strings"

// Disposition says what the export does with one book of the old cluster
// (control/<name>). Every book has one, so no setting is lost without a word:
// a book is carried by a kind, dropped for a reason, or not carried yet, and a
// carried book may still have parts that are not.
type Disposition struct {
	// Kind is the kind that carries the book (or its fixed part).
	Kind string
	// Dropped is why the book is not fixed state of the cluster and is left
	// out by design.
	Dropped string
	// NotCarried is what of the book the bundle does not carry (all of it when
	// Kind is empty): the text says what to do in the new cluster. It is user
	// text: it names what is left out and what to do, and nothing else.
	NotCarried string
}

var Books = map[string]Disposition{
	"control/members":             {Kind: "nodes"},
	"control/network-services":    {Kind: "network-dns", NotCarried: "the app names and their addresses the DNS serves: the new cluster makes them again from the adopted apps"},
	"control/tenant-retirement":   {Dropped: "the evidence of a finished tenant deletion: a tenant being deleted refuses the export, and a deleted one is not carried"},
	"control/network-sources":     {Dropped: "where each managed network is materialized on a server (its bridge and tunnel members): the new cluster derives them from the adopted networks and apps"},
	"control/access":              {Kind: "tenants", NotCarried: "the exportable setting (the new cluster starts with export off: turn it on there when you want it), the VPS create timeout (set it again with sfcli cluster vps-create-timeout) and revoked credentials (the new cluster has its own credentials)"},
	"control/credentials":         {Kind: "user-credentials"},
	"control/vault":               {Kind: "secrets"},
	"control/volumes":             {Kind: "volumes", NotCarried: "volume backups, restores and archives, and the rows of deleted volumes kept for their backups"},
	"control/apps":                {Kind: "apps"},
	"control/firewall":            {Kind: "cluster-firewall"},
	"control/backup-stores":       {Kind: "backup-stores"},
	"control/egress":              {Kind: "egress"},
	"control/dns-upstreams":       {Kind: "dns-upstreams"},
	"control/resources":           {Kind: "networks", NotCarried: "the quota reservations of running workloads: the new cluster makes its own when the apps are adopted (the limits an administrator set are the quotas items)"},
	"control/cert-records":        {Kind: "certs"},
	"control/certificates":        {Kind: "certs"},
	"control/registries":          {Kind: "registries"},
	"control/external-registries": {Kind: "registries"},
	"control/node-storage":        {Kind: "storage"},
	"control/ingress-tree":        {Kind: "domains", NotCarried: "hand-made points, delegations, pins, holds, overrides, host mappings and UDP and TCP seats: make them again in the new cluster after the apps are adopted"},

	"control/volume-shares":           {Kind: "volumes"},
	"control/tenant-registry-sources": {Kind: "registries"},
	"control/ingress-management":      {NotCarried: "address blocks and the gateway settings of each node: set them again in the new cluster"},
	"control/dns-records":             {Kind: "dns-records"},
	"control/image-builds":            {Kind: "image-build-contexts", NotCarried: "stored build versions, uploads, drafts, build history and caches: they are never carried; upload the files again for an upload or draft context"},
	"control/image-merge":             {Kind: "image-merge"},
	"control/transit-permits":         {NotCarried: "the relay path permits: grant them again in the new cluster"},
	"control/root-grants":             {NotCarried: "which tenants may run root containers on which server: grant them again in the new cluster"},
	"control/diagnostics-read":        {Kind: "diagnostics-read"},
	"control/virtual-apps":            {Kind: "virtual-apps"},
	"control/vpn-addresses":           {Kind: "vpn-addresses"},
	"control/checker-lifecycle":       {Kind: "checker-policies", NotCarried: "the tenants' checker scripts and the app pins of accepted scripts: add the scripts again in the new cluster; the pins are made when the apps are adopted"},
	"control/node-shell":              {Kind: "node-shell"},
	"control/provider-accounts":       {NotCarried: "external provider accounts and their keys: add them again in the new cluster"},
	"control/vps":                     {NotCarried: "managed VPS servers: they keep running; attach them again in the new cluster"},
	"control/owned-vps":               {NotCarried: "owned VPS servers: they keep running; attach them again in the new cluster"},

	"control/storage":              {Dropped: "the request ledger and receipts"},
	"control/features-used":        {Dropped: "feature flags: the new cluster starts with its own baseline"},
	"control/registry-maintenance": {Dropped: "delete and prune runs of registries"},
	"control/image-cache":          {Dropped: "image cache job records"},
	"control/node-cleanups":        {Dropped: "records of what the cluster gave up of a removed server"},
	"control/node-hardware":        {Dropped: "memory measurements each node signs again"},
	"control/tunnel-reconnects":    {Dropped: "tunnel reconnect job records"},
	"control/raft-maintenance":     {Dropped: "compaction job records"},
	"control/ingress-applied":      {Dropped: "each node's report of the ingress revision it serves"},
	"control/app-facts":            {Dropped: "the activation record of an old observation feature"},
	"control/acme-responder":       {Dropped: "certificate challenge answers"},
	"control/cluster-backups":      {Dropped: "who took a cluster backup and when"},
	"control/node-seals":           {Dropped: "node seal keys: the new nodes make their own"},
	"control/import-key":           {Dropped: "the old cluster's import window"},
	"control/@book-revisions":      {Dropped: "book revision bookkeeping"},
	"control/tombstone-purge":      {Dropped: "tombstone bookkeeping"},
}

// PerNode lists what lives on a node and not in the cluster; the export does
// not carry it, and the new node's operator sets it up.
var PerNode = []string{"node.yaml (listen and bind addresses, memory budget, containers.root): copy what you need to the new node", "the node's own firewall file: copy it to the new node"}

// BookOf is the book (control/<name>) a state key belongs to, or "" for a key
// outside the control books.
func BookOf(key string) string {
	rest, ok := strings.CutPrefix(key, "control/")
	if !ok || rest == "" {
		return ""
	}
	name, _, _ := strings.Cut(rest, "/")
	return "control/" + name
}
