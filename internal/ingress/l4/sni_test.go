// SPDX-License-Identifier: Apache-2.0

package l4

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net"
	"testing"
	"time"
)

// hello is the first bytes a real TLS client sends for serverName.
func hello(t testing.TB, serverName string) []byte {
	t.Helper()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	got := make(chan []byte, 1)
	go func() {
		buf := make([]byte, MaxClientHello)
		n, _ := b.Read(buf)
		got <- buf[:n]
		_ = b.Close()
	}()
	cl := tls.Client(a, &tls.Config{ServerName: serverName, InsecureSkipVerify: true})
	_ = a.SetDeadline(time.Now().Add(2 * time.Second))
	_ = cl.Handshake() // fails once the peer closes; the hello is what we want
	return <-got
}

// peek runs PeekServerName over a pipe fed with data.
func peek(t testing.TB, data []byte, limit int, timeout time.Duration, keepOpen bool) (string, net.Conn, error) {
	t.Helper()
	srv, cli := net.Pipe()
	go func() {
		_, _ = cli.Write(data)
		if !keepOpen {
			_ = cli.Close()
		}
	}()
	t.Cleanup(func() { _ = srv.Close(); _ = cli.Close() })
	return PeekServerName(srv, limit, timeout)
}

func TestPeekServerNameReadsTheSNIAndReplaysEveryByte(t *testing.T) {
	h := hello(t, "db.example.com")
	name, replay, err := peek(t, h, 0, time.Second, true)
	if err != nil || name != "db.example.com" {
		t.Fatal(name, err)
	}
	got := make([]byte, len(h))
	if _, err := io.ReadFull(replay, got); err != nil || !bytes.Equal(got, h) {
		t.Fatal("the replay differs", err)
	}
}

func TestPeekServerNameJoinsAHelloSplitOverRecords(t *testing.T) {
	h := hello(t, "split.example.com")
	payload := h[5:]
	var split []byte
	for _, part := range [][]byte{payload[:7], payload[7:60], payload[60:]} {
		split = append(split, 0x16, 0x03, 0x01, byte(len(part)>>8), byte(len(part)))
		split = append(split, part...)
	}
	name, replay, err := peek(t, split, 0, time.Second, true)
	if err != nil || name != "split.example.com" {
		t.Fatal(name, err)
	}
	got := make([]byte, len(split))
	if _, err := io.ReadFull(replay, got); err != nil || !bytes.Equal(got, split) {
		t.Fatal("the replay of a split hello differs", err)
	}
}

func TestPeekServerNameFallsBackWhereThereIsNoName(t *testing.T) {
	// No SNI (an IP address as the server name has none).
	if name, _, err := peek(t, hello(t, ""), 0, time.Second, true); err != nil || name != "" {
		t.Fatal("a hello with no name:", name, err)
	}
	// Plain HTTP: not TLS, and the bytes still replay.
	req := []byte("GET / HTTP/1.1\r\nHost: a\r\n\r\n")
	name, replay, err := peek(t, req, 0, time.Second, true)
	if err != ErrNotTLS || name != "" {
		t.Fatal(name, err)
	}
	got := make([]byte, 1)
	if _, err := io.ReadFull(replay, got); err != nil || got[0] != 'G' {
		t.Fatal("the plain bytes were lost", err)
	}
}

func TestPeekServerNameStopsAtTheCapAndTheTimeout(t *testing.T) {
	h := hello(t, "big.example.com")
	if _, _, err := peek(t, h, 64, time.Second, true); err != ErrHelloTooLarge {
		t.Fatal("a hello over the cap was read:", err)
	}
	// A record that claims more than a record may hold.
	if _, _, err := peek(t, []byte{0x16, 3, 1, 0xff, 0xff}, 0, time.Second, true); err != ErrHelloTooLarge {
		t.Fatal(err)
	}
	// A client that sends half a hello and waits.
	start := time.Now()
	if _, _, err := peek(t, h[:20], 0, 150*time.Millisecond, true); err == nil || time.Since(start) > 2*time.Second {
		t.Fatal("a stalled hello was not cut", err)
	}
	// A client that leaves.
	if _, _, err := peek(t, h[:20], 0, time.Second, false); err == nil {
		t.Fatal("a closed hello was read")
	}
}

// The peeked bytes go into a real TLS server and the handshake completes:
// the host that terminates TLS here sees the stream from its first byte.
func TestPeekedBytesReplayIntoARealTLSServer(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "a.test"}, DNSNames: []string{"a.test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	pool := x509.NewCertPool()
	leaf, _ := x509.ParseCertificate(der)
	pool.AddCert(leaf)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		name, replay, err := PeekServerName(c, 0, time.Second)
		if err != nil {
			done <- "peek: " + err.Error()
			return
		}
		s := tls.Server(replay, &tls.Config{Certificates: []tls.Certificate{cert}})
		if err := s.Handshake(); err != nil {
			done <- "handshake: " + err.Error()
			return
		}
		_, _ = io.WriteString(s, "ok "+name)
		_ = s.Close()
		done <- ""
	}()
	cl, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{ServerName: "a.test", RootCAs: pool})
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	b, _ := io.ReadAll(cl)
	if string(b) != "ok a.test" {
		t.Fatal("got", string(b))
	}
	if msg := <-done; msg != "" {
		t.Fatal(msg)
	}
}

// Any bytes at all must neither panic nor read past what was sent.
func FuzzPeekServerName(f *testing.F) {
	h := hello(f, "fuzz.example.com")
	f.Add(h)
	f.Add(h[:30])
	f.Add([]byte{0x16, 3, 1, 0, 4, 1, 0, 0, 0})
	f.Add([]byte("GET / HTTP/1.1\r\n\r\n"))
	f.Add([]byte{0x16, 3, 1, 0, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<15 {
			t.Skip()
		}
		name, replay, _ := peek(t, data, 0, 200*time.Millisecond, false)
		if len(name) > len(data) {
			t.Fatal("a name longer than the input")
		}
		if replay == nil {
			t.Fatal("no replay connection")
		}
		got, _ := io.ReadAll(io.LimitReader(replay, int64(len(data))+1))
		if len(got) > len(data) || !bytes.HasPrefix(data, got) {
			t.Fatal("the replay is not a prefix of the input")
		}
	})
}
