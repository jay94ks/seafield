// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/userauth/api"
)

func TestValidVPNKey(t *testing.T) {
	for name, q := range map[string]api.VPNKeyQuery{
		"create":   {Node: "jay1", Op: api.VPNKeyStart, Command: api.VPNKeyCreate},
		"recreate": {Node: "jay1", Op: api.VPNKeyStart, Command: api.VPNKeyRecreate},
		"destroy":  {Node: "jay1", Op: api.VPNKeyStart, Command: api.VPNKeyDestroy},
		"show":     {Node: "jay1", Op: api.VPNKeyShow},
		"status":   {Node: "jay1", Op: api.VPNKeyStatus, Request: "0123456789abcdef"},
		"cancel":   {Node: "jay1", Op: api.VPNKeyCancel, Request: "0123456789abcdef"},
	} {
		if !validVPNKey(q) {
			t.Errorf("%s was refused", name)
		}
	}
	for name, q := range map[string]api.VPNKeyQuery{
		"no node":                  {Op: api.VPNKeyStart, Command: api.VPNKeyCreate},
		"bad node":                 {Node: "a b", Op: api.VPNKeyStart, Command: api.VPNKeyCreate},
		"start without a command":  {Node: "jay1", Op: api.VPNKeyStart},
		"start with a bad command": {Node: "jay1", Op: api.VPNKeyStart, Command: "explode"},
		"show with a command":      {Node: "jay1", Op: api.VPNKeyShow, Command: api.VPNKeyDestroy},
		"unknown op":               {Node: "jay1", Op: "restart"},
		"start with a request":     {Node: "jay1", Op: api.VPNKeyStart, Command: api.VPNKeyCreate, Request: "0123456789abcdef"},
		"status without id":        {Node: "jay1", Op: api.VPNKeyStatus},
		"short id":                 {Node: "jay1", Op: api.VPNKeyStatus, Request: "abc"},
		"long id":                  {Node: "jay1", Op: api.VPNKeyCancel, Request: strings.Repeat("a", 65)},
	} {
		if validVPNKey(q) {
			t.Errorf("%s was accepted", name)
		}
	}
}
