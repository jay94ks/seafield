// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"context"
	"io"
	"math/rand"
	"net"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

// lossyLink forwards datagrams to target with a delay each way, dropping
// permille of a thousand of them in the order a fixed seed gives.
func lossyLink(b *testing.B, target string, delay time.Duration, permille *atomic.Int64) string {
	b.Helper()
	front, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		b.Fatal(err)
	}
	address, err := net.ResolveUDPAddr("udp", target)
	if err != nil {
		b.Fatal(err)
	}
	back, err := net.DialUDP("udp", nil, address)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _, _ = front.Close(), back.Close() })
	_, _ = front.SetReadBuffer(8<<20), back.SetReadBuffer(8<<20)
	var client atomic.Pointer[net.UDPAddr]
	type datagram struct {
		b  []byte
		at time.Time
	}
	pipe := func(read func([]byte) (int, error), write func([]byte)) {
		queue := make(chan datagram, 1<<16)
		go func() {
			defer close(queue)
			random := rand.New(rand.NewSource(1))
			for {
				buffer := make([]byte, 2048)
				n, err := read(buffer)
				if err != nil {
					return
				}
				if random.Int63n(1000) >= permille.Load() {
					queue <- datagram{buffer[:n], time.Now().Add(delay)}
				}
			}
		}()
		go func() {
			for d := range queue {
				time.Sleep(time.Until(d.at))
				write(d.b)
			}
		}()
	}
	pipe(func(p []byte) (int, error) {
		n, from, err := front.ReadFromUDP(p)
		if err == nil {
			client.Store(from)
		}
		return n, err
	}, func(p []byte) { _, _ = back.Write(p) })
	pipe(back.Read, func(p []byte) {
		if to := client.Load(); to != nil {
			_, _ = front.WriteToUDP(p, to)
		}
	})
	return front.LocalAddr().String()
}

// BenchmarkSmallRequestsUnderLoss times 200-byte exchanges with an app on
// another node while 32 downloads of 512 KiB/s run, over a link with a 30 ms
// round trip that loses 1% of its datagrams.
//
//	go test -run '^$' -bench SmallRequestsUnderLoss -benchtime 600x ./internal/sfcp
func BenchmarkSmallRequestsUnderLoss(b *testing.B) {
	var loss atomic.Int64
	first, _ := checkerProbeWirePair(b, func(server *Transport) error {
		return server.OnIngressConnect(func(_ context.Context, _ *Session, request []byte) (io.ReadWriteCloser, []byte, error) {
			near, far := net.Pipe()
			go func() {
				defer far.Close()
				buffer := make([]byte, 10<<10)
				for {
					if string(request) == "download" {
						if _, err := far.Write(buffer); err != nil {
							return
						}
						time.Sleep(20 * time.Millisecond)
						continue
					}
					n, err := far.Read(buffer)
					if err != nil {
						return
					}
					if _, err = far.Write(buffer[:n]); err != nil {
						return
					}
				}
			}()
			return near, []byte(`{}`), nil
		})
	})
	client, peer := first.transport, first.peer
	peer.Endpoint = lossyLink(b, first.conn.RemoteAddr().String(), 15*time.Millisecond, &loss)
	_ = first.conn.CloseWithError(0, "")
	<-first.conn.Context().Done()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	time.Sleep(200 * time.Millisecond)
	session, err := client.Dial(ctx, peer)
	if err != nil {
		b.Fatal(err)
	}
	if session.conn.RemoteAddr().String() != peer.Endpoint {
		b.Fatal("the session does not go over the link")
	}
	open := func(request string) Stream {
		stream, _, err := session.OpenIngressConnect(ctx, []byte(request))
		if err != nil {
			b.Fatal(err)
		}
		return stream
	}
	for range 32 {
		download := open("download")
		go func() { _, _ = io.Copy(io.Discard, download) }()
	}
	var probes []Stream
	for range 16 {
		probes = append(probes, open("probe"))
	}
	time.Sleep(500 * time.Millisecond)
	loss.Store(10)
	took := make([]time.Duration, 0, b.N)
	buffer := make([]byte, 200)
	b.ResetTimer()
	for i := range b.N {
		probe := probes[i%len(probes)]
		at := time.Now()
		if _, err := probe.Write(buffer); err != nil {
			b.Fatal(err)
		}
		if _, err := io.ReadFull(probe, buffer); err != nil {
			b.Fatal(err)
		}
		took = append(took, time.Since(at))
		time.Sleep(10 * time.Millisecond)
	}
	b.StopTimer()
	slices.Sort(took)
	for _, percent := range []struct {
		name string
		of   int
	}{{"p50-ms", 50}, {"p95-ms", 95}, {"p99-ms", 99}} {
		b.ReportMetric(float64(took[len(took)*percent.of/100].Microseconds())/1000, percent.name)
	}
}
