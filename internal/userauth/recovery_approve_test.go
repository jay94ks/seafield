// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

func TestRecoveryApproveIsOnlyLocalRoot(t *testing.T) {
	reported := false
	s := Service{RecoveryReporter: func(context.Context, control.RecoveryReport) (state.Code, error) {
		reported = true
		return state.Applied, nil
	}}
	for _, remote := range []string{"", "unix-uid:1000", "quic:alice", "unix-uid:00"} {
		if r := s.recoveryApprove(context.Background(), access.Catalog{}, api.RecoveryApproveQuery{Username: "alice"}, remote); r.Code != "denied" {
			t.Fatal(remote, r.Code)
		}
	}
	if r := (Service{}).recoveryApprove(context.Background(), access.Catalog{}, api.RecoveryApproveQuery{Username: "alice"}, localRoot); r.Code != "denied" {
		t.Fatal("approved without a reporter", r.Code)
	}
	if reported {
		t.Fatal("a refused approval reported")
	}
}

func TestRecoverySessionReachesOnlyItsOwnCredentials(t *testing.T) {
	for _, m := range []string{api.MyCredentialsMethod.Name, api.SubmitMethod.Name, api.InitialCredentialStageMethod.Name} {
		if !recoverySessionMethod(m) {
			t.Fatal("recovery session cannot call", m)
		}
	}
	for _, m := range []string{api.UsersMethod.Name, api.EventsMethod.Name, api.RecoveryCardNewMethod.Name, api.SessionRenewMethod.Name, "node-diagnostics", "tasks"} {
		if recoverySessionMethod(m) {
			t.Fatal("recovery session may call", m)
		}
	}
}

// The stream purposes served outside the method dispatch refuse a card's
// recovery session before anything else, and no stream handler binds its
// caller another way.
func TestRecoverySessionIsRefusedOnStreamPaths(t *testing.T) {
	recovery := &access.Session{Scopes: []access.Scope{{Tenant: "*", Actions: []access.Action{access.Recover}}}}
	if _, err := (Service{}).streamBinding(nil, 1, Envelope{Session: recovery}); !errors.Is(err, sfcp.ErrAdmission) {
		t.Fatal("stream binding took a recovery session", err)
	}
	// A renew record on an open stream may not turn it into a recovery
	// session either.
	next := *recovery
	next.User, next.ID = "alice", "renewed"
	raw, err := json.Marshal(next)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (Service{}).streamRenewal(access.Session{User: "alice", ID: "first"})(raw); !errors.Is(err, access.ErrDenied) {
		t.Fatal("stream renewal took a recovery session", err)
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	streams := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || name == "service.go" || name == "relay.go" {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || !strings.HasPrefix(fn.Name.Name, "handle") || len(fn.Type.Params.List) == 0 {
				continue
			}
			if p := fn.Type.Params.List[len(fn.Type.Params.List)-1]; len(fn.Type.Params.List) != 4 || typeName(p.Type) != "sfcp.Frame" {
				continue
			}
			streams++
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok && (sel.Sel.Name == "binding" || sel.Sel.Name == "relayBinding") {
					t.Errorf("%s: %s binds its caller without refusing recovery sessions", name, fn.Name.Name)
				}
				return true
			})
		}
	}
	if streams < 6 {
		t.Fatal("found only", streams, "stream handlers")
	}
}

func typeName(e ast.Expr) string {
	if sel, ok := e.(*ast.SelectorExpr); ok {
		if x, ok := sel.X.(*ast.Ident); ok {
			return x.Name + "." + sel.Sel.Name
		}
	}
	return ""
}

// The ID a USER preview shows is the one its approval opens, so the other
// voters can join it with --request-id (lab: every run made a new ID and
// the approval itself was denied).
func TestRecoveryApprovalOpensThePreviewedRequest(t *testing.T) {
	self, other := [32]byte{1}, [32]byte{2}
	voters := [][32]byte{self, other, {3}}
	now := int64(1_000_000)
	preview, _, _, _, err := approvalRequest(api.RecoveryApproveQuery{Username: "rctest", DryRun: true}, nil, now, voters, self)
	if err != nil || len(preview) != 17 {
		t.Fatal(preview, err)
	}
	id, at, n, already, err := approvalRequest(api.RecoveryApproveQuery{Username: "rctest", Request: preview}, nil, now+5, voters, self)
	if err != nil || id != preview || at != now+5 || n != 0 || already {
		t.Fatal("approval did not open the previewed request", id, err)
	}
	if !(api.RecoveryApproveQuery{Username: "rctest", Request: preview}).Valid() {
		t.Fatal("USER with the previewed ID is not a valid query")
	}
	open := &access.RecoveryRequest{ID: preview, At: now + 5, Approvers: [][32]byte{self}}
	if id, _, n, already, err = approvalRequest(api.RecoveryApproveQuery{Request: preview}, open, now+60, voters, other); err != nil || id != preview || n != 1 || already {
		t.Fatal("another voter cannot join", id, n, err)
	}
	if _, _, _, already, _ = approvalRequest(api.RecoveryApproveQuery{Request: preview}, open, now+60, voters, self); !already {
		t.Fatal("the same voter counts twice")
	}
	if _, _, _, _, err = approvalRequest(api.RecoveryApproveQuery{Username: "rctest", Request: "r0000000000000001"}, open, now+60, voters, other); !errors.Is(err, errRequestRaced) {
		t.Fatal("a preview raced by another request opened a second one", err)
	}
	if _, _, _, _, err = approvalRequest(api.RecoveryApproveQuery{Request: preview}, nil, now+60, voters, other); !errors.Is(err, errRequestGone) {
		t.Fatal("--request-id opened a request", err)
	}
	if _, _, _, _, err = approvalRequest(api.RecoveryApproveQuery{Username: "rctest", Request: "R0000000000000001"}, nil, now, voters, self); !errors.Is(err, errRequestGone) {
		t.Fatal("took a malformed ID", err)
	}
}
