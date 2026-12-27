// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

const (
	pauseFollow = 10 * time.Minute
	// pauseSilent is how long the command goes without an answer.
	pauseSilent = 30 * time.Second
	pauseEvery  = 2 * time.Second
)

// errPauseUnreadable is a cluster that has no such read.
var errPauseUnreadable = errors.New("the cluster does not answer node-pause-status")

// followPause prints how far the pause is until nothing is left to stop, it
// can learn no more, or limit has passed. It never fails: the pause does not
// block a reboot. before is the mark's revision before this pause.
func followPause(ctx context.Context, out io.Writer, node string, before uint64, limit, silent, every time.Duration, read func(context.Context) (control.PauseStatus, error)) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var last control.PauseStatus
	said := ""
	say := func(line string) {
		if line != said {
			fmt.Fprintln(out, line)
			said = line
		}
	}
	var heard = time.Now()
	gaveUp := func(why string) {
		fmt.Fprintf(out, "%s: %s; the pause goes on\n", node, why)
		printPauseLeft(out, last)
		fmt.Fprintf(out, "%s may be rebooted\n", node)
	}
	for {
		status, err := read(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			if errors.Is(err, errPauseUnreadable) {
				gaveUp("this cluster cannot say how far it is")
				return
			}
			say(fmt.Sprintf("%s: progress is not readable: %v", node, err))
			if time.Since(heard) >= silent {
				gaveUp(fmt.Sprintf("no answer for %s", silent))
				return
			}
		case err != nil:
		case status.Mark > before && !status.Paused:
			fmt.Fprintf(out, "%s: the pause is over\n", node)
			return
		case status.Revision > before:
			heard, last = time.Now(), status
			say(fmt.Sprintf("%s: %d of %d containers stopped", node, status.Stopped, status.Total))
			if status.Done {
				printPauseLeft(out, last)
				fmt.Fprintf(out, "%s may be rebooted\n", node)
				return
			}
		case last.Revision > before:
			// The node's record says lifted: it was resumed or has rebooted.
			fmt.Fprintf(out, "%s: the pause is over\n", node)
			return
		default:
			// The node has not begun; it has answered.
			heard = time.Now()
		}
		select {
		case <-ctx.Done():
			gaveUp("stopped waiting")
			return
		case <-time.After(every):
		}
	}
}

func printPauseLeft(out io.Writer, status control.PauseStatus) {
	for _, left := range status.Left {
		why := left.Why
		if why == "" {
			why = "not stopped yet"
		}
		fmt.Fprintf(out, "  still running: %s (%s)\n", left.Name, why)
	}
}
