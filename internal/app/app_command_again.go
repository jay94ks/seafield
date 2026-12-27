// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/logsub"
)

// A command recorded as sent that has no result is sent again by its owner:
// the same stored command, so the ledger answers with the first result if it
// was already applied. Nothing is written for the resend itself; the stage
// moves when a result is there.
const (
	commandAgainFirst = time.Second
	commandAgainMax   = 30 * time.Second
)

type commandAgain struct {
	at    time.Time
	delay time.Duration
}

func commandAgainKey(cmd state.Command) string { return cmd.Actor + "\x00" + cmd.RequestID }

// ledgerHolds reports whether the ledger can still tell cmd from a new
// command. When it cannot, only a person may send it again.
func ledgerHolds(s state.State, cmd state.Command) bool {
	epoch, retained := s.LedgerEpoch(cmd.Actor)
	return retained && epoch == cmd.Epoch && !s.ModuleExpired(cmd)
}

// sendCommandAgain sends cmd once more when it is due, with a growing pause
// between attempts. A refusal or a lost answer is not a result: the next due
// pass tries again.
func (r *Runtime) sendCommandAgain(ctx context.Context, s state.State, cmd state.Command, what string) {
	if !ledgerHolds(s, cmd) {
		return
	}
	key, now := commandAgainKey(cmd), time.Now()
	next := commandAgain{delay: commandAgainFirst}
	if v, ok := r.commandsAgain.Load(key); ok {
		last := v.(commandAgain)
		if now.Before(last.at) {
			return
		}
		next.delay = min(2*last.delay, commandAgainMax)
	} else {
		logsub.Warnf(logsub.Engine, "%s: the command was sent and has no result, sending it again (request=%s)", what, cmd.RequestID)
	}
	next.at = now.Add(next.delay)
	r.commandsAgain.Store(key, next)
	raw, err := state.EncodeCommand(cmd)
	if err == nil {
		reply, callErr := r.appCall(ctx, "app-command", raw)
		switch err = callErr; {
		case err != nil:
		case reply.Committed == nil:
			err = errors.New("outcome unknown")
		case reply.Committed.Result.Code != state.Applied:
			// Nothing in the state records a refusal: kept here, and reported
			// by the next pass.
			r.rememberRefusal(cmd, reply.Committed.Result.Code)
		}
	}
	if err != nil {
		logsub.Debugf(logsub.Engine, "%s: sending again (request=%s): %v", what, cmd.RequestID, err)
	}
}

// commandAnswered ends the resends of a command that has its result.
func (r *Runtime) commandAnswered(cmd state.Command, what string) {
	if _, resent := r.commandsAgain.LoadAndDelete(commandAgainKey(cmd)); resent {
		logsub.Infof(logsub.Engine, "%s: the command sent again has its result (request=%s)", what, cmd.RequestID)
	}
}
