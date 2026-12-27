// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jay94ks/seafield/internal/adopt"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// adoptCheckRequest is what a voter asks the node that holds the old cluster's
// volume: the engine name, the owner label it should carry and the export it
// is for. The new cluster is the asker's, so the node signs it into the check.
type adoptCheckRequest struct {
	Schema       uint8
	Cluster      [32]byte
	Native       string
	Owner        string
	ExportDigest [32]byte
	// OldRoot and OldSockets ask the stop question instead (Native and Owner
	// are then empty).
	OldRoot    string   `json:",omitempty"`
	OldSockets []string `json:",omitempty"`
	// FixedRoot and FixedPath ask about a fixed directory instead.
	FixedRoot string `json:",omitempty"`
	FixedPath string `json:",omitempty"`
	// Images asks which of these references the engine holds.
	Images []api.ImageWanted `json:",omitempty"`
	// SystemRange asks which other bridges use this node's system /24.
	SystemRange bool `json:",omitempty"`
}

type adoptCheckReply struct {
	Schema uint8
	Check  adopt.Check
	Images []api.ImageHeld `json:",omitempty"`
	Taken  []string        `json:",omitempty"`
}

// adoptCheckRefused logs why a question was refused, once per reason: the key
// is one of a few fixed names, the text carries the reason without any value.
func adoptCheckRefused(key, format string, args ...any) error {
	logsub.Changed(logsub.Volume, "adopt-check/"+key, "adopt-check refused: "+format, args...)
	return sfcp.ErrAdmission
}

// localAdoptCheck is this node looking, read only, at the engine volume and
// signing what it found with its node key. It creates and changes nothing.
func (r *Runtime) localAdoptCheck(ctx context.Context, q adoptCheckRequest) adopt.Check {
	self := r.commandIdentity()
	if r.standby {
		return standbyCheck(q, self)
	}
	if q.OldRoot != "" {
		probe := r.adoptProbe
		if probe == nil {
			probe = adopt.OSProbe{}
		}
		return adopt.ProveOldClusterStopped(probe, adopt.Old{Root: q.OldRoot, Sockets: q.OldSockets}, r.adoptSelf(), adopt.Binding{Cluster: q.Cluster, ExportDigest: q.ExportDigest}, time.Now(), self.Private, self.Public)
	}
	if q.FixedPath != "" {
		return volumes.AdoptCheckFixed(q.FixedRoot, r.adoptRootPath(ctx, q.FixedRoot), q.FixedPath, adopt.Binding{Cluster: q.Cluster, ExportDigest: q.ExportDigest}, time.Now(), self.Private, self.Public)
	}
	return r.nativeVolumes.AdoptCheckManaged(ctx, q.Native, q.Owner, adopt.Binding{Cluster: q.Cluster, ExportDigest: q.ExportDigest}, time.Now(), self.Private, self.Public)
}

// adoptRootPath is the attested path of this node's storage root id, "" when
// the committed state shows no usable one.
func (r *Runtime) adoptRootPath(ctx context.Context, id string) string {
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local {
		logsub.Changed(logsub.Volume, "adopt-check/root", "adopt-check: no current committed view to find storage root %s", id)
		return ""
	}
	roots, err := r.controlPolicy.NodeStorage(view.State)
	if err != nil {
		logsub.Changed(logsub.Volume, "adopt-check/root", "adopt-check: the storage book is unreadable: %v", err)
		return ""
	}
	for _, root := range roots.Roots() {
		if root.Definition.ID == id && root.Definition.Key == r.Identity.Public && root.Attestation != nil && !root.Draining && root.Closed == nil {
			logsub.ClearChanged(logsub.Volume, "adopt-check/root")
			return root.Attestation.Root.Path
		}
	}
	logsub.Changed(logsub.Volume, "adopt-check/root", "adopt-check: this node has no attested, open storage root %s", id)
	return ""
}

// adoptSelf is this daemon as the stop proof must not count it: its state
// root and the local sockets it listens on.
func (r *Runtime) adoptSelf() adopt.Self {
	if r.installation == nil {
		return adopt.Self{}
	}
	c := r.installation.config
	mgmt := c.Node.ManagementSocket
	if mgmt == "" {
		mgmt = sfcp.DefaultManagementSocket
	}
	engine := c.EngineSocket
	if engine == "" {
		engine = sfcp.DefaultEngineSocket
	}
	return adopt.Self{Root: c.Node.StateDir, Sockets: []string{mgmt, engine}}
}

// serveAdoptCheck answers purpose 44 for the voters of the cluster (the leader
// asks on behalf of an administrator it has already authorized).
func (r *Runtime) serveAdoptCheck() error {
	return r.Mesh.OnAdoptCheck(r.answerAdoptCheck)
}

// answerAdoptCheck is serveAdoptCheck's handler, apart for tests.
func (r *Runtime) answerAdoptCheck(ctx context.Context, s *sfcp.Session, body []byte) ([]byte, error) {
	q, err := schema.Decode[adoptCheckRequest](body)
	switch {
	case err != nil || q.Schema != 1:
		return nil, adoptCheckRefused("request", "the request is not understood")
	case q.Cluster != r.controlPolicy.Cluster:
		return nil, adoptCheckRefused("cluster", "the question is for another cluster")
	case !api.ImageQuestionFits(q.Images) || len(q.Images) != 0 && (q.Native != "" || q.Owner != "" || q.OldRoot != "" || q.FixedPath != "" || q.FixedRoot != ""):
		return nil, adoptCheckRefused("request", "an image question lists at most %d references and nothing else", api.MaxImageQuestion)
	case q.SystemRange && (len(q.Images) != 0 || q.Native != "" || q.Owner != "" || q.OldRoot != "" || q.FixedPath != "" || q.FixedRoot != ""):
		return nil, adoptCheckRefused("request", "a system range question names nothing else")
	case q.FixedPath != "" && (q.OldRoot != "" || q.Native != "" || q.Owner != "" || q.FixedRoot == "" || len(q.FixedRoot) > 256 || len(q.FixedPath) > 4096):
		return nil, adoptCheckRefused("request", "a fixed directory question names a storage root and a path only")
	case q.FixedPath == "" && q.FixedRoot != "":
		return nil, adoptCheckRefused("request", "a storage root without a path")
	case q.OldRoot != "" && (q.Native != "" || q.Owner != "" || len(q.OldRoot) > 1024 || len(q.OldSockets) > api.MaxOldSockets):
		return nil, adoptCheckRefused("request", "a stop question names a root and sockets only")
	case !q.SystemRange && len(q.Images) == 0 && q.OldRoot == "" && q.FixedPath == "" && (q.Native == "" || len(q.Native) > 256 || q.Owner == "" || len(q.Owner) > 256):
		return nil, adoptCheckRefused("request", "the volume name or owner is empty or too long")
	}
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local {
		return nil, adoptCheckRefused("view", "this node has no current committed view to judge the asker by")
	}
	members, err := r.controlPolicy.Members(view.State)
	if err != nil {
		return nil, adoptCheckRefused("view", "the member list is unreadable")
	}
	if !members.VoterKey([32]byte(s.Peer().Key)) {
		return nil, adoptCheckRefused("asker", "the asking node is not a voter")
	}
	logsub.ClearChanged(logsub.Volume, "adopt-check/request")
	if len(q.Images) != 0 {
		held, err := r.heldImages(ctx, q.Images)
		if err != nil {
			return nil, adoptCheckRefused("images", "%v", err)
		}
		return json.Marshal(adoptCheckReply{Schema: 1, Images: held})
	}
	if q.SystemRange {
		taken, err := r.takenSystemPools(ctx)
		if err != nil {
			return nil, adoptCheckRefused("system-range", "%v", err)
		}
		return json.Marshal(adoptCheckReply{Schema: 1, Taken: taken})
	}
	return json.Marshal(adoptCheckReply{Schema: 1, Check: r.localAdoptCheck(ctx, q)})
}

// requestAdoptCheck is the answer of the adopt-check user method: the signed
// check of node, whose current key is owner. This node answers for itself; any
// other node is asked over SFCP. The check comes back exactly as the node
// signed it.
func (r *Runtime) requestAdoptCheck(ctx context.Context, q api.AdoptCheckQuery, owner [32]byte) (api.AdoptCheckReply, error) {
	req := adoptCheckRequest{Schema: 1, Cluster: r.controlPolicy.Cluster, Native: q.Native, Owner: q.Owner, ExportDigest: q.ExportDigest, OldRoot: q.OldRoot, OldSockets: q.OldSockets, FixedRoot: q.FixedRoot, FixedPath: q.FixedPath, Images: q.Images, SystemRange: q.SystemRange}
	if owner == r.commandIdentity().Public || owner == r.Identity.Public {
		if len(req.Images) != 0 {
			held, err := r.heldImages(ctx, req.Images)
			return api.AdoptCheckReply{Images: held}, err
		}
		if req.SystemRange {
			taken, err := r.takenSystemPools(ctx)
			return api.AdoptCheckReply{Taken: taken}, err
		}
		return api.AdoptCheckReply{Check: r.localAdoptCheck(ctx, req)}, nil
	}
	peer, ok := r.Mesh.Peer(sfcp.Identity(owner))
	if !ok || !peer.Member || peer.ID != q.Node {
		return api.AdoptCheckReply{}, adoptCheckRefused("node", "node %s is not a reachable member under the key the cluster knows it by", q.Node)
	}
	session, err := r.Mesh.Dial(ctx, peer)
	if err != nil {
		logsub.Changed(logsub.Volume, "adopt-check/dial", "adopt-check: cannot reach node %s: %v", q.Node, err)
		return api.AdoptCheckReply{}, err
	}
	logsub.ClearChanged(logsub.Volume, "adopt-check/dial")
	raw, _ := json.Marshal(req)
	body, err := session.CallAdoptCheck(ctx, raw)
	if err != nil {
		logsub.Changed(logsub.Volume, "adopt-check/call", "adopt-check: node %s did not answer: %v", q.Node, err)
		return api.AdoptCheckReply{}, err
	}
	logsub.ClearChanged(logsub.Volume, "adopt-check/call")
	reply, err := schema.Decode[adoptCheckReply](body)
	switch {
	case err != nil || reply.Schema != 1:
		return api.AdoptCheckReply{}, adoptCheckRefused("reply", "node %s sent an answer that is not understood", q.Node)
	case len(q.Images) != 0:
		if len(reply.Images) != len(q.Images) {
			return api.AdoptCheckReply{}, adoptCheckRefused("reply", "node %s did not answer every image", q.Node)
		}
		return api.AdoptCheckReply{Images: reply.Images}, nil
	case q.SystemRange:
		return api.AdoptCheckReply{Taken: reply.Taken}, nil
	case adopt.Verify(reply.Check) != nil:
		return api.AdoptCheckReply{}, adoptCheckRefused("reply", "node %s sent a check whose signature or shape does not verify", q.Node)
	case reply.Check.Node != owner || reply.Check.Cluster != req.Cluster || reply.Check.ExportDigest != req.ExportDigest:
		return api.AdoptCheckReply{}, adoptCheckRefused("reply", "node %s answered for another node, cluster or export", q.Node)
	}
	logsub.ClearChanged(logsub.Volume, "adopt-check/reply")
	return api.AdoptCheckReply{Check: reply.Check}, nil
}

// standbyCheck is a node in standby's signed answer to a volume or stop
// question: its engine and volumes belong to the cluster it waits beside.
func standbyCheck(q adoptCheckRequest, self *identity.Identity) adopt.Check {
	c := adopt.Check{Kind: adopt.KindVolumeManaged, Subject: q.Native, Cluster: q.Cluster, ExportDigest: q.ExportDigest, At: time.Now().Unix(),
		Verdict: adopt.VerdictRefused, Reason: adopt.ReasonStandby + ": this node is in standby until the switch"}
	switch {
	case q.OldRoot != "":
		c.Kind, c.Subject = adopt.KindOldClusterStop, q.OldRoot
	case q.FixedPath != "":
		c.Kind, c.Subject = adopt.KindVolumeFixed, q.FixedPath
	}
	logsub.Changed(logsub.Volume, "adopt-check/standby", "adopt-check refused: this node is in standby: its engine and volumes belong to the cluster it waits beside, until standby is turned off")
	return adopt.Sign(c, self.Private, self.Public)
}
