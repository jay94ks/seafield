// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sort"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// Ingress backend health (sfcd ingress-health, node-local, no Raft): a
// down backend answers 503 until its recheck; the top bar lists what is
// down on every node and checks those at once. The browser reads this
// again on a live "diagnostic" ref (sfcd logs ingress-backend-down/up);
// nothing here reads on a timer.

type ingressDownView struct {
	Node       string `json:"node"`
	Key        string `json:"key"`
	Tenant     string `json:"tenant,omitempty"`
	App        string `json:"app,omitempty"`
	Service    string `json:"service"`
	Backend    string `json:"backend"`
	Generation uint64 `json:"generation"`
	// At, RecheckAt, LateAt: Unix milliseconds (0 = not set).
	At        int64 `json:"at,omitempty"`
	RecheckAt int64 `json:"recheckAt,omitempty"`
	LateAt    int64 `json:"lateAt,omitempty"`
}

// ingressHealthNode is one node's answer: checked after a check,
// unavailable when it runs no ingress, error when it could not be reached.
type ingressHealthNode struct {
	Node string `json:"node"`
	Down int    `json:"down"`
	// Truncated: Down and the node's items are only those one answer holds.
	Truncated   bool   `json:"truncated,omitempty"`
	Checked     int    `json:"checked,omitempty"`
	Unavailable bool   `json:"unavailable,omitempty"`
	Error       string `json:"error,omitempty"`
}

type ingressHealthView struct {
	Items   []ingressDownView   `json:"items"`
	Nodes   []ingressHealthNode `json:"nodes"`
	Checked int                 `json:"checked,omitempty"`
}

func newIngressHealthView() ingressHealthView {
	return ingressHealthView{Items: []ingressDownView{}, Nodes: []ingressHealthNode{}}
}

func (v *ingressHealthView) add(r control.IngressHealthResult) {
	n := ingressHealthNode{Node: r.Node, Down: len(r.Down), Unavailable: r.Code == "INGRESS_HEALTH_UNAVAILABLE"}
	v.Nodes = append(v.Nodes, n)
	for _, d := range r.Down {
		v.Items = append(v.Items, ingressDownView{r.Node, d.Key, d.Tenant, d.App, d.Service, d.Backend, d.Generation, d.At, d.RecheckAt, d.LateAt})
	}
}

func (v *ingressHealthView) sort() {
	sort.SliceStable(v.Items, func(i, j int) bool {
		a, b := v.Items[i], v.Items[j]
		if a.Node != b.Node {
			return a.Node < b.Node
		}
		if a.Key != b.Key {
			return a.Key < b.Key
		}
		if a.Service != b.Service {
			return a.Service < b.Service
		}
		return a.Backend < b.Backend
	})
}

// unreachable reports err as a node that could not be read.
func unreachable(err error) bool {
	var me *sfc.Error
	return errors.As(err, &me) && (me.Code == sfc.CodeTransport || me.Code == sfc.CodeUnknown)
}

// activeNodeNames lists the active members as c's session, sorted.
func activeNodeNames(ctx context.Context, c sfc.Conn) ([]string, error) {
	var nodes []string
	err := eachMember(ctx, c, func(m memberView, _ sfc.MembersPage) bool {
		if m.Phase == sfc.NodePhaseActive {
			nodes = append(nodes, m.ID)
		}
		return true
	})
	sort.Strings(nodes)
	return nodes, err
}

// healthNodes is node, or every active node. A tenant user may not read
// the member list: then the names come from the watcher's session
// (limited), each node's ingress-health still runs as the user and lists
// only what the user may see, and only nodes with such rows are shown.
// With no watcher session the list is empty and limited.
func (s *Server) healthNodes(ctx context.Context, c sfc.Conn, node string) (nodes []string, limited bool, err error) {
	if node != "" {
		return []string{node}, false, nil
	}
	nodes, err = activeNodeNames(ctx, c)
	var me *sfc.Error
	if err == nil || !errors.As(err, &me) || me.Code != sfc.CodeDenied {
		return nodes, false, err
	}
	ws, err := s.watchSession(ctx)
	if err != nil {
		return nil, true, nil
	}
	err = ws.do(ctx, func(ctx context.Context, wc sfc.Conn) error {
		var err error
		nodes, err = activeNodeNames(ctx, wc)
		return err
	})
	if err != nil {
		return nil, true, nil
	}
	return nodes, true, nil
}

// ingressHealthList reads list on each node into v; a node that cannot be
// reached is in nodes with error, the rest still answer.
func ingressHealthList(ctx context.Context, c sfc.Conn, nodes []string, limited bool, v *ingressHealthView) error {
	for _, n := range nodes {
		res, err := c.IngressHealth(ctx, control.IngressHealth{Node: n, Action: "list"})
		switch {
		case limited && (err != nil || len(res.Down) == 0):
			// a node the user cannot name and sees nothing on
		case err == nil:
			v.add(res)
		case unreachable(err):
			v.Nodes = append(v.Nodes, ingressHealthNode{Node: n, Error: "unreachable"})
		default:
			return err
		}
	}
	v.sort()
	return nil
}

func ingressHealthNodeParam(w http.ResponseWriter, node string) bool {
	if node != "" && !(control.IngressHealth{Node: node, Action: "list"}).Valid() {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "node is not a node name")
		return false
	}
	return true
}

// readIngressHealth reads the down backends of node, or of every node, into v
// and answers the node names it covered. Every node is read in one call where
// the cluster has ingress-health-list.
func (s *Server) readIngressHealth(ctx context.Context, c sfc.Conn, node string, v *ingressHealthView) (nodes []string, limited bool, err error) {
	if node == "" {
		q := control.IngressHealthListQuery{}
		for {
			list, err := c.QueryIngressHealthList(ctx, q)
			if errors.Is(err, sfc.ErrNoHealthList) && q.After == "" {
				break
			}
			if err != nil {
				return nil, limited, err
			}
			limited = list.Limited
			for _, res := range list.Nodes {
				nodes = append(nodes, res.Node)
				v.add(res)
				v.Nodes[len(v.Nodes)-1].Truncated = slices.Contains(list.Truncated, res.Node)
			}
			for _, silent := range list.Silent {
				if !limited {
					nodes = append(nodes, silent.Node)
					v.Nodes = append(v.Nodes, ingressHealthNode{Node: silent.Node, Error: "unreachable"})
				}
			}
			if list.Next == "" || list.Next <= q.After {
				slices.Sort(nodes)
				v.sort()
				return nodes, limited, nil
			}
			q.After = list.Next
		}
	}
	nodes, limited, err = s.healthNodes(ctx, c, node)
	if err != nil {
		return nil, limited, err
	}
	return nodes, limited, ingressHealthList(ctx, c, nodes, limited, v)
}

// GET /ingress/health?node= → {items:[{node, key, tenant?, app?, service,
// backend, generation, at?, recheckAt?, lateAt?}], nodes:[{node, down,
// truncated?, unavailable?, error?}]}: the backends each active node (or node) holds
// down now that the session may see. Times are Unix milliseconds.
func (s *Server) handleIngressHealth(w http.ResponseWriter, r *http.Request, ws *webSession) {
	node := r.URL.Query().Get("node")
	if !ingressHealthNodeParam(w, node) {
		return
	}
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (ingressHealthView, error) {
		v := newIngressHealthView()
		_, _, err := s.readIngressHealth(ctx, c, node, &v)
		return v, err
	})
}

// POST /ingress/health/check {node?} → check on every node (or node) that
// lists a down backend the session sees, then the list again, with
// checked per node and in all. Only down backends are checked; a healthy
// one is never probed. No op and no Raft.
func (s *Server) handleIngressHealthCheck(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		Node string `json:"node,omitempty"`
	}
	if !readJSON(w, r, &req) || !ingressHealthNodeParam(w, req.Node) {
		return
	}
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (ingressHealthView, error) {
		before := newIngressHealthView()
		if _, _, err := s.readIngressHealth(ctx, c, req.Node, &before); err != nil {
			return before, err
		}
		checked := map[string]int{}
		errs := map[string]string{}
		total := 0
		for _, n := range before.Nodes {
			if n.Down == 0 {
				continue
			}
			res, err := c.IngressHealth(ctx, control.IngressHealth{Node: n.Node, Action: "check"})
			switch {
			case err == nil:
				checked[n.Node] = res.Checked
				total += res.Checked
			case unreachable(err):
				errs[n.Node] = "unreachable"
			default:
				return before, err
			}
		}
		v := newIngressHealthView()
		if _, _, err := s.readIngressHealth(ctx, c, req.Node, &v); err != nil {
			return v, err
		}
		for i := range v.Nodes {
			v.Nodes[i].Checked = checked[v.Nodes[i].Node]
			if e := errs[v.Nodes[i].Node]; e != "" && v.Nodes[i].Error == "" {
				v.Nodes[i].Error = e
			}
		}
		v.Checked = total
		return v, nil
	})
}
