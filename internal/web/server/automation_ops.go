// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"slices"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/servicecall"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// automationOperations is what the web does without a person, by the name
// sfcd checks: the action list of the automation account's ordinary key
// (devel/design/provider-accounts.md §4.1, A668). A credential holds at
// most 64 names. Everything the web signs or reads as the automation account
// passes automationConn, which takes the name.
func automationOperations() []string {
	return []string{
		// certificates: renewal, the ACME account address, the HTTP-01 place
		sfc.ActionPutCertificate, "certificates", sfc.ActionPutProviderAccount, "provider-accounts", sfc.ActionIngressACME, sfc.ActionSetACMEResponder,
		// scheduled backup into a Volume
		sfc.ActionPutVolumeFile, sfc.ActionDeleteVolumeFile, "volume-file-list",
		// webhooks
		"service-call", sfc.ActionApproveAppCD, sfc.ActionRejectAppCD, sfc.ActionPauseAppCD,
		// incident response, with the operations of a roll back
		sfc.ActionRestartTask, sfc.ActionBeginAppUpload, sfc.ActionPutAppPart, sfc.ActionBeginApp, sfc.ActionPutAppLocalServices,
		sfc.ActionStandaloneUp, sfc.ActionBeginVolumeMove, sfc.ActionCordonNode, sfc.ActionReconnectTunnel, sfc.ActionPruneNodeImages,
		// DNS records that follow VPS servers
		"vps", "owned-vps",
	}
}

// onUnlisted is told an operation the web does as the automation account
// that automationOperations does not name; the tests end the run there.
var onUnlisted = func(string) {}

// automationConn is the automation account's connection. It takes the name
// of every operation the account does and raises an operations alert when
// the registered key's list leaves it out; sfcd then refuses it.
//
// A method of sfc.Conn that is not overridden here passes without a name. A
// read that sfcd checks by name (as the restart and image prune plans) has to
// be overridden here.
type automationConn struct {
	sfc.Conn
	s *Server
	// allowed: the key's registered list, nil when it has none (everything)
	// or it could not be read.
	allowed []string
}

// lacksOperation: a list that does not name op.
func lacksOperation(list []string, op string) bool { return list != nil && !slices.Contains(list, op) }

func (c *automationConn) does(op string) {
	listed := slices.Contains(automationOperations(), op)
	if !listed {
		c.s.log.Error("automation operation not in the list", "operation", op)
		onUnlisted(op)
	}
	if lacksOperation(c.allowed, op) {
		c.s.automationDenied(op)
	}
}

// guardAutomation wraps the automation account's logged in connection.
func (s *Server) guardAutomation(ctx context.Context, conn sfc.Conn) sfc.Conn {
	c := &automationConn{Conn: conn, s: s}
	sess, ok := conn.Session()
	u, err := conn.OwnCredentials(ctx)
	if ok && err == nil {
		for _, cr := range u.Credentials {
			if cr.ID == sess.Credential {
				c.allowed = cr.Operations
			}
		}
	}
	// an alert for an operation the registered key now lists is over
	s.opsAlertsEach(func(a *store.OpsAlert) {
		if a.Kind == alertAutomationDenied && err == nil && !lacksOperation(c.allowed, a.Task) {
			s.opsAlertResolve(ctx, nil, a, s.now())
		}
	})
	return c
}

func (c *automationConn) Prepare(ctx context.Context, ch sfc.Change, root uint64) (sfc.SignedOp, error) {
	c.does(ch.Action)
	return c.Conn.Prepare(ctx, ch, root)
}

func (c *automationConn) PrepareRequest(ctx context.Context, id string, ch sfc.Change, root uint64) (sfc.SignedOp, error) {
	c.does(ch.Action)
	return c.Conn.PrepareRequest(ctx, id, ch, root)
}

func (c *automationConn) PrepareReason(ctx context.Context, ch sfc.Change, root uint64, r sfc.OperationReason) (sfc.SignedOp, error) {
	c.does(ch.Action)
	return c.Conn.PrepareReason(ctx, ch, root, r)
}

func (c *automationConn) PrepareRequestReason(ctx context.Context, id string, ch sfc.Change, root uint64, r sfc.OperationReason) (sfc.SignedOp, error) {
	c.does(ch.Action)
	return c.Conn.PrepareRequestReason(ctx, id, ch, root, r)
}

// TaskRestartPlan is checked by name: a refused plan ends the restart before
// anything is signed.
func (c *automationConn) TaskRestartPlan(ctx context.Context, tenant string, q control.TaskRestartQuery) (control.TaskRestartPlan, error) {
	op := q.Action
	if op == "" {
		op = sfc.ActionRestartTask
	}
	c.does(op)
	return c.Conn.TaskRestartPlan(ctx, tenant, q)
}

// ImageCachePlan is checked by name, as TaskRestartPlan.
func (c *automationConn) ImageCachePlan(ctx context.Context, q sfc.ImageCacheQuery) (sfc.ImageCachePlan, error) {
	c.does(sfc.ActionPruneNodeImages)
	return c.Conn.ImageCachePlan(ctx, q)
}

func (c *automationConn) CallService(ctx context.Context, tenant string, q servicecall.Request) (servicecall.Result, error) {
	c.does("service-call")
	return c.Conn.CallService(ctx, tenant, q)
}

func (c *automationConn) QueryCertificates(ctx context.Context, q control.CertificateQuery) (control.CertificatePage, error) {
	c.does("certificates")
	return c.Conn.QueryCertificates(ctx, q)
}

func (c *automationConn) WriteCertificate(ctx context.Context, in userauth.CertificateInput) (certstore.Certificate, error) {
	c.does(sfc.ActionPutCertificate)
	return c.Conn.WriteCertificate(ctx, in)
}

func (c *automationConn) QueryProviderAccounts(ctx context.Context, feature string) (api.ProviderAccountsReply, error) {
	c.does("provider-accounts")
	return c.Conn.QueryProviderAccounts(ctx, feature)
}

func (c *automationConn) VolumeFilePlan(ctx context.Context, tenant string, q control.VolumeFileQuery) (control.VolumeFilePlan, error) {
	c.does(q.Method)
	return c.Conn.VolumeFilePlan(ctx, tenant, q)
}

func (c *automationConn) QueryVPS(ctx context.Context) (control.VPSPage, error) {
	c.does("vps")
	return c.Conn.QueryVPS(ctx)
}

func (c *automationConn) QueryVPSStatus(ctx context.Context) (control.VPSStatus, error) {
	c.does("vps")
	return c.Conn.QueryVPSStatus(ctx)
}

func (c *automationConn) QueryOwnedVPS(ctx context.Context, status bool) (api.OwnedVPSReply, error) {
	c.does("owned-vps")
	return c.Conn.QueryOwnedVPS(ctx, status)
}

// automationDenied opens the alert for one missing action, once while open.
func (s *Server) automationDenied(op string) {
	a := &store.OpsAlert{Key: alertAutomationDenied + "|" + op, Kind: alertAutomationDenied, Scope: alertScopeCluster, Task: op, Detail: op}
	if s.opsAlertOpen(a, s.now()) {
		s.log.Warn("ops alert: the automation account's key does not allow an operation", "operation", op)
		s.background(func(ctx context.Context) { s.opsAlertTell(ctx, nil, a, false) })
	}
}
