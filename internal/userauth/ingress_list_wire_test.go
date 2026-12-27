// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

func ingressListWire(t *testing.T, network string, handler func(Service) sfcp.ManagementHandler) (Client, sfcp.Peer, access.Session) {
	t.Helper()
	_, client, session, node := journalFixture(t)
	peer := client.Peers[0]
	server, err := sfcp.NewTransport(node, client.Cluster, func(key sfcp.Identity) (sfcp.Peer, bool) {
		return sfcp.Peer{ID: "public-user", Policy: sfcp.Policy{Key: key, UserAuth: true}}, key == sfcp.Identity(client.Self.Public)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	service := Service{Self: node, Mesh: server, Policy: control.Policy{Cluster: client.Cluster}}
	if err := server.OnManagement(sfcp.User, handler(service)); err != nil {
		t.Fatal(err)
	}
	if network == "unix" {
		path := filepath.Join(t.TempDir(), "api.sock")
		if err := server.ListenUnix(path); err != nil {
			t.Fatal(err)
		}
		peer.Endpoint = "unix://" + path
	} else {
		if err := server.Listen("127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
		peer.Endpoint = server.Addr().String()
	}
	mesh, err := sfcp.NewTransport(client.Self, client.Cluster, func(key sfcp.Identity) (sfcp.Peer, bool) { return peer, key == peer.Key })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mesh.Close() })
	client.Mesh = mesh
	return client, peer, session
}

// A server built before a read does not know the method, and says the
// request is invalid without reading any state.
func TestServerWithoutListReadsRefusesThemAsInvalid(t *testing.T) {
	reads := map[string]func(context.Context, Client, sfcp.Peer, access.Session) error{
		api.IngressListMethod.Name: func(ctx context.Context, c Client, p sfcp.Peer, s access.Session) error {
			_, err := c.IngressList(ctx, p, s, control.IngressListQuery{})
			return err
		},
		api.IngressHealthListMethod.Name: func(ctx context.Context, c Client, p sfcp.Peer, s access.Session) error {
			_, err := c.IngressHealthList(ctx, p, s, control.IngressHealthListQuery{})
			return err
		},
		api.NodeDrainsMethod.Name: func(ctx context.Context, c Client, p sfcp.Peer, s access.Session) error {
			_, err := c.NodeDrains(ctx, p, s)
			return err
		},
	}
	for name, read := range reads {
		for _, network := range []string{"unix", "quic"} {
			t.Run(name+"/"+network, func(t *testing.T) {
				rule := methodRules[name]
				delete(methodRules, name)
				// The server reads the table from its own goroutines: cleanups
				// run last first, so this one runs after it is closed.
				t.Cleanup(func() { methodRules[name] = rule })
				client, peer, session := ingressListWire(t, network, func(s Service) sfcp.ManagementHandler {
					// The client encodes with the method it knows; the
					// server's table is the older one.
					return s.handle
				})
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := read(ctx, client, peer, session); err == nil || !strings.Contains(err.Error(), "invalid") {
					t.Fatal("old server:", err)
				}
			})
		}
	}
}

// A caller that gives up on a QUIC call ends the context of the work done
// for it.
func TestCallerCancelEndsServerContext(t *testing.T) {
	started, ended := make(chan struct{}), make(chan struct{})
	client, peer, _ := ingressListWire(t, "quic", func(Service) sfcp.ManagementHandler {
		return func(ctx context.Context, _ *sfcp.Session, stream sfcp.Stream, _ sfcp.Frame) error {
			if err := streamEOF(stream); err != nil {
				return err
			}
			ctx, cancel := sfcp.UntilCallerGone(ctx, stream)
			defer cancel()
			close(started)
			<-ctx.Done()
			close(ended)
			return ctx.Err()
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()
	if _, err := client.ServerVersion(ctx, peer); err == nil {
		t.Fatal("answered")
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the server went on working for a caller that left")
	}
}
