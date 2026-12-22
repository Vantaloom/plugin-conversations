package service

import (
	"context"
	"testing"
	"time"
)

// R12: a command call outlives the turn's end by commandStopGrace (its process is being ended meanwhile); the
// request's own cancellation still ends it at once.
func TestCommandCallContextGraceAfterTheTurn(t *testing.T) {
	turn, endTurn := context.WithCancel(context.Background())
	call, release := commandCallContext(context.Background(), turn)
	defer release()
	endTurn()
	select {
	case <-call.Done():
		t.Fatal("a command call was cut at the stop itself")
	case <-time.After(100 * time.Millisecond):
	}

	req, cancelReq := context.WithCancel(context.Background())
	turn2, endTurn2 := context.WithCancel(context.Background())
	defer endTurn2()
	call2, release2 := commandCallContext(req, turn2)
	defer release2()
	cancelReq()
	select {
	case <-call2.Done():
	case <-time.After(time.Second):
		t.Fatal("the request's cancellation must end the call")
	}
}
