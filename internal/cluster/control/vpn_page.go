// SPDX-License-Identifier: Apache-2.0

package control

// VPNQuery asks for the VPN books: the virtual apps and the client addresses
// reserved in them. Tenant is empty only for a system administrator, who then
// sees every tenant; anyone else names a tenant they may read.
type VPNQuery struct {
	Tenant string `json:",omitempty"`
	// App asks for the entrances of that virtual app of Tenant as well (what a
	// client's settings are made of).
	App string `json:",omitempty"`
}

// Valid is the bound the client checks before sending.
func (q VPNQuery) Valid() bool {
	return (q.Tenant == "" || validID(q.Tenant)) && (q.App == "" || q.Tenant != "" && validID(q.App))
}

// VPNPage is the answer: both books' revisions (the Expected of the write
// actions) and the rows the reader may see. A reader who is not a system
// administrator sees the virtual apps of the tenant and only their own
// addresses.
type VPNPage struct {
	Schema          uint8
	AppRevision     uint64
	AddressRevision uint64
	Apps            []VirtualApp
	Pools           []VPNPool
	Addresses       []VPNAddress
	// Config is set when the query named an app that the reader may see.
	Config *VPNConfigView `json:",omitempty"`
}

// VPNPageOf selects the rows of the two books for a reader. all is a system
// administrator's view; user is the reader's account.
func VPNPageOf(apps VirtualApps, addresses VPNAddresses, q VPNQuery, all bool, user string) VPNPage {
	out := VPNPage{Schema: 1, AppRevision: apps.Revision, AddressRevision: addresses.Revision, Apps: []VirtualApp{}, Pools: []VPNPool{}, Addresses: []VPNAddress{}}
	for _, a := range apps.Apps {
		if q.Tenant == "" || a.Tenant == q.Tenant {
			out.Apps = append(out.Apps, a)
		}
	}
	for _, p := range addresses.Pools {
		if q.Tenant == "" || p.Tenant == q.Tenant {
			out.Pools = append(out.Pools, p)
		}
	}
	for _, a := range addresses.Addresses {
		if (q.Tenant == "" || a.Tenant == q.Tenant) && (all || a.User == user) {
			out.Addresses = append(out.Addresses, a)
		}
	}
	return out
}
