// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"flag"
	"math"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
)

// slotLimitFlags are `ingress slot set`'s limits of a slot made by hand.
type slotLimitFlags struct {
	timeout, idle, response, body string
	requests                      int
	none                          bool
}

func (f *slotLimitFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&f.timeout, "request-timeout", "", "the longest a whole request may take, such as 24h")
	fs.StringVar(&f.idle, "idle", "", "end a request when nothing moves for this `long`")
	fs.StringVar(&f.response, "response", "", "the longest wait for the backend's response header")
	fs.StringVar(&f.body, "body", "", "the largest request body, such as 100MiB")
	fs.IntVar(&f.requests, "requests", 0, "concurrent requests on this slot, up to the listener's `number`")
	fs.BoolVar(&f.none, "no-limits", false, "remove the slot's limits")
}

func (f slotLimitFlags) values() bool {
	return f.timeout != "" || f.idle != "" || f.response != "" || f.body != "" || f.requests != 0
}

// apply returns the slot's limits after the flags: a value not given stays,
// and one the slot never had takes app.yaml's default. A gateway applies a
// slot's limits only with a requests bound, so the first one names it.
func (f slotLimitFlags) apply(current json.RawMessage) (json.RawMessage, string, error) {
	if f.none {
		if f.values() {
			return nil, "", cli.Usagef("--no-limits goes alone")
		}
		return nil, "no limits", nil
	}
	l := deployment.DefaultRouteLimits
	if len(current) == 0 && f.requests == 0 {
		return nil, "", cli.Usagef("a slot without limits needs --requests with them: up to the listener's bound, 256 by default, such as --requests 256")
	}
	if len(current) != 0 {
		if err := json.Unmarshal(current, &l); err != nil {
			return nil, "", err
		}
	}
	var said []string
	for _, d := range []struct {
		name, text string
		ms         *int64
	}{{"request-timeout", f.timeout, &l.TimeoutMS}, {"idle", f.idle, &l.IdleMS}, {"response", f.response, &l.ResponseMS}} {
		if d.text == "" {
			continue
		}
		v, err := time.ParseDuration(d.text)
		if err != nil || v <= 0 || v%time.Millisecond != 0 {
			return nil, "", cli.Usagef("--%s takes a duration such as 30s or 24h", d.name)
		}
		*d.ms = v.Milliseconds()
		said = append(said, d.name+" "+d.text)
	}
	if f.body != "" {
		b, err := cli.ParseSize(f.body)
		if err != nil || b <= 0 {
			return nil, "", cli.Usagef("--body takes a size such as 100MiB")
		}
		l.BodyBytes = int64(b)
		said = append(said, "body "+f.body)
	}
	if f.requests < 0 {
		return nil, "", cli.Usagef("--requests is at least 1")
	}
	if f.requests != 0 {
		l.Requests = f.requests
		said = append(said, "requests")
	}
	if l.Validate(math.MaxInt) != nil {
		return nil, "", cli.Usagef("limits out of range: timeout up to %v, idle 1s to %v and not shorter than response, response up to %v, body up to %d bytes",
			time.Duration(ingress.MaxRouteTimeoutMS)*time.Millisecond, time.Duration(ingress.MaxRouteIdleMS)*time.Millisecond,
			time.Duration(ingress.MaxRouteResponseMS)*time.Millisecond, int64(ingress.MaxRouteBodyBytes))
	}
	raw, err := json.Marshal(l)
	return raw, strings.Join(said, ", "), err
}
