// SPDX-License-Identifier: Apache-2.0

package cluster

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"testing"
	"time"

	"github.com/hashicorp/raft"

	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// snapshotPair is a receiver transport (a) and a bare SFCP client (b) that
// sends the snapshot frames by hand, so the pace of each chunk is the test's.
func snapshotPair(t *testing.T) (srv *raftTransport, session *sfcp.Session, header raft.RPCHeader, client *sfcp.Transport) {
	t.Helper()
	a, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pa := sfcp.Peer{ID: "node-a", Policy: sfcp.Policy{Key: sfcp.Identity(a.Public), Member: true, Snapshot: true, Respond: true}}
	pb := sfcp.Peer{ID: "node-b", Policy: sfcp.Policy{Key: sfcp.Identity(b.Public), Member: true, Snapshot: true, Respond: true}}
	server, err := sfcp.NewTransport(a, [32]byte{1}, func(k sfcp.Identity) (sfcp.Peer, bool) { return pb, k == pb.Key })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	if err = server.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	pa.Endpoint = server.Addr().String()
	client, err = sfcp.NewTransport(b, [32]byte{1}, func(k sfcp.Identity) (sfcp.Peer, bool) { return pa, k == pa.Key })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	if err = client.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	pb.Endpoint = client.Addr().String()
	srv, err = newRaftTransport(server, raft.ServerAddress(pa.Endpoint), func(id raft.ServerID, addr raft.ServerAddress) (sfcp.Peer, bool) {
		return pb, string(id) == pb.ID && string(addr) == pb.Endpoint
	}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err = client.Dial(ctx, pa)
	if err != nil {
		t.Fatal(err)
	}
	header = raft.RPCHeader{ProtocolVersion: raft.ProtocolVersionMax, ID: []byte(pb.ID), Addr: []byte(pb.Endpoint)}
	return srv, session, header, client
}

// sendSnapshot writes a three-chunk snapshot, waiting gaps[i] before chunk i,
// and returns the acknowledgement read error (nil when the receiver installed it).
func sendSnapshot(t *testing.T, srv *raftTransport, session *sfcp.Session, header raft.RPCHeader, client *sfcp.Transport, gaps [3]time.Duration, restore time.Duration) error {
	t.Helper()
	go func() {
		rpc := <-srv.Consumer()
		_, _ = io.Copy(io.Discard, rpc.Reader)
		time.Sleep(restore) // the Raft side installing the snapshot
		rpc.Respond(&raft.InstallSnapshotResponse{RPCHeader: raft.RPCHeader{ProtocolVersion: raft.ProtocolVersionMax, ID: []byte("node-a")}, Term: 1, Success: true}, nil)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	data := []byte("0123456789abcdefghijklmnopqrstuv")
	digest := sha256.Sum256(data)
	stream, err := session.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	metadata, _ := json.Marshal(&raft.InstallSnapshotRequest{RPCHeader: header, Term: 1, LastLogIndex: 7, Size: int64(len(data))})
	request := client.NextRequest()
	if err = sfcp.WriteFrame(stream, sfcp.Frame{Purpose: sfcp.Snapshot, Kind: sfcp.KindRequest, Request: request, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: metadata}, {Tag: 2, Required: true, Value: digest[:]}}}); err != nil {
		t.Fatal(err)
	}
	parts := [][]byte{data[:10], data[10:20], data[20:]}
	offset := 0
	for i, part := range parts {
		time.Sleep(gaps[i])
		f := sfcp.Frame{Purpose: sfcp.Snapshot, Kind: sfcp.KindChunk, Request: request, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: binary.LittleEndian.AppendUint64(nil, uint64(offset))}, {Tag: 2, Required: true, Value: part}, {Tag: 3, Required: true, Value: digest[:]}}}
		_ = sfcp.WriteFrame(stream, f)
		offset += len(part)
	}
	ack, err := sfcp.ReadFrame(stream, 128)
	if err != nil {
		return err
	}
	if ack.Kind != sfcp.KindDone {
		t.Fatal("not a done frame", ack.Kind)
	}
	return nil
}

// A snapshot whose chunks arrive slowly, longer than the idle bound in total
// but each within it, installs; one that stalls on a single chunk fails.
func TestSnapshotReceiverBoundsEachChunkNotTheTransfer(t *testing.T) {
	old := snapshotChunkIdle
	snapshotChunkIdle = 600 * time.Millisecond
	t.Cleanup(func() { snapshotChunkIdle = old })

	srv, session, header, client := snapshotPair(t)
	slow := [3]time.Duration{300 * time.Millisecond, 300 * time.Millisecond, 300 * time.Millisecond} // 900ms in all
	if err := sendSnapshot(t, srv, session, header, client, slow, 0); err != nil {
		t.Fatal("a slow but moving snapshot did not install", err)
	}

	srv, session, header, client = snapshotPair(t)
	stall := [3]time.Duration{50 * time.Millisecond, 1500 * time.Millisecond, 0}
	if err := sendSnapshot(t, srv, session, header, client, stall, 0); err == nil {
		t.Fatal("a snapshot that stalled on one chunk installed")
	}
}

// The production failure: the snapshot arrives at once, but the restore takes
// longer than the idle bound (and, on a real node, than the 30s request
// budget). The receiver must still write the Done acknowledgement and the
// sender must get success; the old code failed it at the stream deadline set
// at the start of the request, so the leader resent the snapshot forever.
func TestSnapshotRestoreLongerThanIdleStillAcknowledges(t *testing.T) {
	old := snapshotChunkIdle
	snapshotChunkIdle = 400 * time.Millisecond
	t.Cleanup(func() { snapshotChunkIdle = old })
	srv, session, header, client := snapshotPair(t)
	fast := [3]time.Duration{}
	if err := sendSnapshot(t, srv, session, header, client, fast, 1500*time.Millisecond); err != nil {
		t.Fatal("a slow restore lost the acknowledgement", err)
	}
}
