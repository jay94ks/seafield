// SPDX-License-Identifier: Apache-2.0

package forward

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// tape is one end of a stream that keeps what is written on it.
type tape struct {
	net.Conn
	mu    *sync.Mutex
	wrote *bytes.Buffer
}

func (t tape) Write(b []byte) (int, error) {
	t.mu.Lock()
	t.wrote.Write(b)
	t.mu.Unlock()
	return t.Conn.Write(b)
}

// records names each record of a stream: kind, connection and length.
func records(t *testing.T, b []byte) string {
	t.Helper()
	var out []string
	for len(b) > 0 {
		if len(b) < headerBytes {
			t.Fatal("half a record")
		}
		n := int(binary.BigEndian.Uint32(b[9:13]))
		out = append(out, fmt.Sprintf("%d/%d/%d", b[0], binary.BigEndian.Uint64(b[1:9]), n))
		b = b[headerBytes+n:]
	}
	return strings.Join(out, " ")
}

// closing names the records of a close, in no order and without the
// acknowledgements: the two ends close at once, so their order and the
// number of acknowledgements are the scheduler's.
func closing(t *testing.T, b []byte) string {
	t.Helper()
	all := slices.DeleteFunc(strings.Fields(records(t, b)), func(r string) bool {
		return strings.HasPrefix(r, fmt.Sprintf("%d/", recordAck))
	})
	slices.Sort(all)
	return strings.Join(all, " ")
}

// What one attachment at a time puts on each stream, through an exchange with
// a resume in it, is what a peer with no notion of several attachments reads
// and writes.
func TestRecordsOfOneAttachmentAtATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := NewBudget(8 << 20)
		a := NewPath(Config{Budget: budget, Lost: func(uint64) {}})
		b := NewPath(Config{Odd: true, Answers: true, Budget: budget, Lost: func(uint64) {}, Accept: func(context.Context, []byte) ([]byte, func(*Conn)) {
			return []byte("ok"), func(c *Conn) {
				defer c.Close()
				for {
					buf := make([]byte, 100)
					if _, err := io.ReadFull(c, buf); err != nil {
						return
					}
					if _, err := c.Write(buf[:10]); err != nil {
						return
					}
				}
			}
		}})
		var mu sync.Mutex
		taped := map[string]*bytes.Buffer{}
		var pipes []net.Conn
		attach := func(attachment uint64) {
			for _, class := range []Class{Control, Ordinary, Realtime} {
				x, y := net.Pipe()
				pipes = append(pipes, x, y)
				end := func(side string, c net.Conn) tape {
					buf := &bytes.Buffer{}
					taped[fmt.Sprintf("%d %s %d", attachment, side, class)] = buf
					return tape{c, &mu, buf}
				}
				if _, err := b.AttachAt(attachment, class, end("serving", y), nil); err != nil {
					t.Fatal(err)
				}
				if _, err := a.AttachAt(attachment, class, end("opening", x), nil); err != nil {
					t.Fatal(err)
				}
			}
			a.Resume()
			synctest.Wait()
		}
		attach(1)
		c, _, err := a.Open(context.Background(), []byte("x"))
		if err != nil {
			t.Fatal(err)
		}
		step := func() {
			if _, err := c.Write(make([]byte, 100)); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if _, err := io.ReadFull(c, make([]byte, 10)); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Second)
			synctest.Wait()
		}
		step()
		step()
		for _, p := range pipes {
			_ = p.Close()
		}
		synctest.Wait()
		attach(2)
		time.Sleep(time.Second)
		step()
		mu.Lock()
		open := map[string]int{}
		for name, buf := range taped {
			open[name] = buf.Len()
		}
		mu.Unlock()
		_ = c.Close()
		time.Sleep(time.Second)
		synctest.Wait()
		var names []string
		for name := range taped {
			names = append(names, name)
		}
		slices.Sort(names)
		var got strings.Builder
		mu.Lock()
		for _, name := range names {
			all := taped[name].Bytes()
			fmt.Fprintf(&got, "%s: %s\n", name, records(t, all[:open[name]]))
			if end := closing(t, all[open[name]:]); end != "" {
				fmt.Fprintf(&got, "%s closing: %s\n", name, end)
			}
		}
		mu.Unlock()
		if got.String() != wireOfOne {
			t.Errorf("records:\n%s", got.String())
		}
		a.Close()
		b.Close()
	})
}

const wireOfOne = `1 opening 1: 10/0/1 1/2/5 9/2/8 9/2/8
1 opening 2: 4/2/108 4/2/108
1 opening 3: 
1 serving 1: 10/0/1 2/2/7 9/2/8 9/2/8
1 serving 2: 4/2/18 4/2/18
1 serving 3: 
2 opening 1: 10/2/26 9/2/8
2 opening 1 closing: 5/2/8 6/2/0
2 opening 2: 4/2/108
2 opening 3: 
2 serving 1: 10/2/26 9/2/8
2 serving 1 closing: 5/2/8
2 serving 2: 4/2/18
2 serving 3: 
`
