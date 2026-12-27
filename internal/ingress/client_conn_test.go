// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// slowLink is a client's link: it passes data from the gateway on at rate
// bytes a second and holds next to nothing itself.
func slowLink(t *testing.T, gateway string, rate int) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			client, err := l.Accept()
			if err != nil {
				return
			}
			d := net.Dialer{Control: func(_, _ string, r syscall.RawConn) error {
				return r.Control(func(fd uintptr) { _ = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_RCVBUF, 32<<10) })
			}}
			server, err := d.Dial("tcp4", gateway)
			if err != nil {
				client.Close()
				continue
			}
			go func() { _, _ = io.Copy(server, client); server.Close() }()
			go func() {
				defer client.Close()
				defer server.Close()
				b := make([]byte, 4096)
				for {
					n, err := server.Read(b)
					if err != nil {
						return
					}
					if _, err = client.Write(b[:n]); err != nil {
						return
					}
					time.Sleep(time.Duration(n) * time.Second / time.Duration(rate))
				}
			}()
		}
	}()
	return l.Addr().String()
}

const bigAnswer = 3 << 20

// clientGateway serves /big (bigAnswer bytes), /small and /late (begins and
// then stays silent) over TLS and tells when a backend request is over.
func clientGateway(t *testing.T, timeoutMS int) (string, *http.Transport, chan string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ended := make(chan string, 16)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/big":
			_, _ = w.Write(make([]byte, bigAnswer))
		case "/late":
			_, _ = io.WriteString(w, "begin")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/endless":
			for b := make([]byte, 64<<10); ; {
				if _, err := w.Write(b); err != nil {
					break
				}
			}
		case "/small":
			_, _ = io.WriteString(w, "small")
		default:
			return
		}
		ended <- r.URL.Path
	}))
	t.Cleanup(backend.Close)
	addr := netip.MustParseAddrPort(strings.TrimPrefix(backend.URL, "http://"))
	cert, trust := ingressCertificate(t)
	listen := ingressPort(t)
	s := Spec{Schema: 1, Owner: "owner", Listeners: []Listener{{ID: "tls", Address: listen, TLS: true}}, Routes: []Route{{ID: "root", Host: "example.test", Prefix: "/", Service: "api"}}, Services: []Service{{ID: "api", Backends: []BackendSpec{{ID: "a", Task: "workload/task/a", Network: "net", Generation: 1, Address: addr.Addr(), Port: addr.Port(), Weight: 1, Capacity: 4, HealthPath: "/health"}}}}, MaxRequests: 4, MaxConnections: 8, MaxHeaderBytes: 4096, BufferBytes: 1 << 20, MaxBodyBytes: 1024, RequestTimeoutMS: timeoutMS, DialTimeoutMS: 500, ResponseHeaderTimeoutMS: min(1000, timeoutMS), HealthIntervalMS: 50}
	m, err := openWithCertificates(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{}, cert)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	const key = "ingress/app/a"
	serveDirect(t, m, &s)
	if err := m.Reconcile(ctx, key, 1, 1, &s); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if o, err := m.Observe(key); err == nil && o.Ready {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the backend did not become ready")
		}
	}
	// Frame and window sizes of a browser.
	transport := &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: trust, HTTP2: &http.HTTP2Config{MaxReadFrameSize: 16384, MaxReceiveBufferPerConnection: 15 << 20, MaxReceiveBufferPerStream: 6 << 20}}
	t.Cleanup(transport.CloseIdleConnections)
	return listen, transport, ended
}

func clientGet(t *testing.T, transport *http.Transport, address, path string) *http.Response {
	t.Helper()
	r, _ := http.NewRequest(http.MethodGet, "https://"+address+path, nil)
	r.Host = "example.test"
	response, err := transport.RoundTrip(r)
	if err != nil {
		t.Fatal(path, err)
	}
	if response.ProtoMajor != 2 || response.StatusCode != http.StatusOK {
		t.Fatal(path, response.Proto, response.StatusCode)
	}
	return response
}

// A small answer does not wait for a large one the same slow client is still
// taking on its connection, and the large one is not cut at the route's time
// limit while the client keeps taking it.
func TestSmallAnswerPassesALargeOneToASlowClient(t *testing.T) {
	gateway, transport, _ := clientGateway(t, 2000)
	address := slowLink(t, gateway, 600<<10) // the large answer takes about 5 s
	clientGet(t, transport, address, "/small").Body.Close()
	type result struct {
		n    int64
		err  error
		took time.Duration
	}
	began := time.Now()
	big := clientGet(t, transport, address, "/big")
	done := make(chan result, 1)
	go func() {
		n, err := io.Copy(io.Discard, big.Body)
		done <- result{n, err, time.Since(began)}
	}()
	time.Sleep(500 * time.Millisecond)
	asked := time.Now()
	small := clientGet(t, transport, address, "/small")
	_, err := io.ReadAll(small.Body)
	waited := time.Since(asked)
	got := <-done
	if err != nil || got.err != nil || got.n != bigAnswer {
		t.Fatalf("small: %v; large: %d bytes, %v after %s", err, got.n, got.err, got.took)
	}
	if got.took < 3*time.Second {
		t.Fatalf("the link was not slow: %s", got.took)
	}
	if waited > got.took/3 {
		t.Fatalf("the small answer took %s beside a large one of %s", waited, got.took)
	}
}

// A client that takes nothing is cut once the time limit and the grace are
// over, and the request ends at the backend with it.
func TestClientThatTakesNothingIsCut(t *testing.T) {
	was := clientGrace
	clientGrace = time.Second
	t.Cleanup(func() { clientGrace = was })
	gateway, transport, ended := clientGateway(t, 1000)
	began := time.Now()
	response := clientGet(t, transport, gateway, "/endless") // its body is not read
	defer response.Body.Close()
	select {
	case <-ended:
	case <-time.After(15 * time.Second):
		t.Fatal("the request did not end")
	}
	if took := time.Since(began); took < 1500*time.Millisecond {
		t.Fatalf("cut after %s, before the grace", took)
	}
}

// Waiting for the backend still counts in full.
func TestSilentBackendIsCutAtTheRouteLimit(t *testing.T) {
	gateway, transport, _ := clientGateway(t, 1000)
	began := time.Now()
	response := clientGet(t, transport, gateway, "/late")
	_, err := io.ReadAll(response.Body)
	if took := time.Since(began); err == nil || took > 3*time.Second {
		t.Fatalf("ended after %s with %v", took, err)
	}
}

func TestRouteClockGivesBackOnlyTheClientsTime(t *testing.T) {
	was := clientGrace
	clientGrace = 300 * time.Millisecond
	t.Cleanup(func() { clientGrace = was })
	run := func(hold bool, block time.Duration) time.Duration {
		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(nil)
		began := time.Now()
		c := newRouteClock(200*time.Millisecond, cancel)
		defer c.stop()
		if hold {
			c.hold()
		}
		if block > 0 {
			_, _ = c.write(func() (int, error) {
				select {
				case <-ctx.Done():
				case <-time.After(block):
				}
				return 0, nil
			})
		}
		<-ctx.Done()
		if !errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
			t.Fatal(context.Cause(ctx))
		}
		return time.Since(began)
	}
	for _, v := range []struct {
		name  string
		hold  bool
		block time.Duration
		want  time.Duration
	}{{"no wait", false, 0, 200}, {"some wait", false, 150 * time.Millisecond, 350}, {"more than the grace", false, time.Minute, 500}, {"long-lived response", true, time.Minute, 200}} {
		want := v.want * time.Millisecond
		if got := run(v.hold, v.block); got < want-5*time.Millisecond || got > want+130*time.Millisecond {
			t.Errorf("%s: ended after %s, want %s", v.name, got, want)
		}
	}
}

// The short retransmission pause never comes without the silence limit: alone
// it would end a connection after half a minute without the client.
func TestClientConnectionOptions(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	client, err := net.Dial("tcp4", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	tuneClient(c)
	raw, err := c.(*net.TCPConn).SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	get := func(option int) (v int, err error) {
		if e := raw.Control(func(fd uintptr) { v, err = unix.GetsockoptInt(int(fd), unix.IPPROTO_TCP, option) }); e != nil {
			t.Fatal(e)
		}
		return v, err
	}
	if v, err := get(unix.TCP_NOTSENT_LOWAT); err != nil || v != clientUnsentBytes {
		t.Errorf("unsent limit %d, %v", v, err)
	}
	if v, err := get(unix.TCP_USER_TIMEOUT); err != nil || v != clientSilentMS {
		t.Errorf("silence limit %d, %v", v, err)
	}
	if v, err := get(unix.TCP_RTO_MAX_MS); err == nil && v != clientRetransmitMS {
		t.Errorf("retransmission pause limit %d", v)
	}
}
