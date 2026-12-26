package session

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/game"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
	"github.com/USTakAssociation/playtak-api/tak-server/internal/tak"
)

func TestCoded(t *testing.T) {
	for _, c := range codes {
		wrapped := fmt.Errorf("doing something: %w", c.err)
		e, ok := coded(wrapped)
		if !ok || e.Code != c.code || e.Message != wrapped.Error() {
			t.Errorf("%v: %+v %v, want %s with the error's text", c.err, e, ok, c.code)
		}
	}
	e, ok := coded(&game.CooldownError{Left: 2500 * time.Millisecond})
	if !ok || e.Code != protocol.CodeCooldown || e.RetryMS != 2500 || e.Message != "You can give time again in 3 seconds" {
		t.Errorf("cooldown: %+v", e)
	}
	given := failed(protocol.CodeNotInGame, "x")
	if e, ok := coded(given); !ok || e != given {
		t.Errorf("a protocol error passes through: %+v", e)
	}
	// Rule errors have no code of their own; inGame makes them ILLEGAL_MOVE.
	for _, err := range []error{tak.ErrOccupied, errors.New("disk full")} {
		if _, ok := coded(err); ok {
			t.Errorf("%v has no code", err)
		}
	}
}
