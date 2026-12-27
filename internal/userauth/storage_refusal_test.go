// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// A storage root a cluster administrator names is explained: missing, not
// held now, or changed while measured. A permission refusal is not.
func TestStorageRootRefusals(t *testing.T) {
	q := control.NodeStorageSelection{Node: "jay2", ID: "default"}
	cases := []struct {
		err     error
		changed bool
		want    string
	}{
		{control.ErrNoSuchStorageRoot, false, api.RefuseNotFound},
		{control.ErrStorageRootNotReady, false, api.RefuseNotRunning},
		{nil, true, api.RefuseRecordChanged},
		{control.ErrNoSuchStorageRoot, true, api.RefuseRecordChanged},
		{access.ErrDenied, false, ""},
		{access.ErrDenied, true, ""},
	}
	for _, c := range cases {
		ctx, h := withRefusals(context.Background())
		storageRootRefusal(ctx, c.err, q, c.changed)
		if c.want == "" && h.r != nil || c.want != "" && (h.r == nil || h.r.Code != c.want || h.r.Target.Name != "jay2/default") {
			t.Fatal(c.err, c.changed, h.r)
		}
	}
}

// An approval plan refusal is explained to the deployer: its own realm has
// no vault, no verifier serves now, or the plan changed between parts. The
// cluster realm's absence and a permission refusal are not.
func TestVaultApprovalRefusals(t *testing.T) {
	cases := []struct {
		err   error
		realm string
		want  string
	}{
		{control.ErrNoVaultRealm, "shop", api.RefuseNotFound},
		{control.ErrNoVaultRealm, "", ""},
		{control.ErrVaultVerifierUnavailable, "shop", api.RefuseNotRunning},
		{control.ErrVaultApprovalPlanChanged, "shop", api.RefuseRecordChanged},
		{&control.ApprovalRefusal{Reason: "the plan differs"}, "shop", api.RefuseApprovalPlan},
		{access.ErrDenied, "shop", ""},
		{access.ErrConflict, "shop", ""},
	}
	for _, c := range cases {
		ctx, h := withRefusals(context.Background())
		vaultApprovalRefusal(ctx, c.err, "shop", c.realm)
		if c.want == "" && h.r != nil || c.want != "" && (h.r == nil || h.r.Code != c.want) {
			t.Fatal(c.err, c.realm, h.r)
		}
	}
}

// A plan for a server that is not a member says NOT_MEMBER; a permission
// refusal says nothing.
func TestNotMemberRefusal(t *testing.T) {
	ctx, h := withRefusals(context.Background())
	notMember(ctx, control.ErrNotFullMember, "jay9")
	if h.r == nil || h.r.Code != api.RefuseNotMember || h.r.Target.Name != "jay9" {
		t.Fatal(h.r)
	}
	ctx, h = withRefusals(context.Background())
	notMember(ctx, access.ErrDenied, "jay9")
	if h.r != nil {
		t.Fatal(h.r)
	}
}
