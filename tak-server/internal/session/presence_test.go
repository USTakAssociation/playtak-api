package session

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/transport"
)

func TestPresenceEndsUpCurrentAfterConcurrentLogouts(t *testing.T) {
	h := newHarness(t, Config{})
	watcher := loginGuestWith(h, "")
	var leavers []*client
	for range 10 {
		leavers = append(leavers, loginGuestWith(h, ""))
	}
	watcher.settle()

	// Everyone else leaves at once. Each departure broadcasts presence, so
	// the broadcasts overlap.
	var wg sync.WaitGroup
	for _, c := range leavers {
		wg.Go(func() { c.send("quit") })
	}
	wg.Wait()
	for _, c := range leavers {
		c.expectClosed(transport.CloseNormal)
		<-c.conn.peer.(*Session).Done()
	}

	// Whatever arrived, the last lists must describe who is really online.
	var lastCount, lastPlayers string
	for {
		select {
		case line := <-watcher.conn.lines:
			switch {
			case strings.HasPrefix(line, "OnlinePlayers "):
				lastPlayers = line
			case strings.HasPrefix(line, "Online "):
				lastCount = line
			}
			continue
		case <-time.After(100 * time.Millisecond):
		}
		break
	}
	if lastCount != "Online 1" || lastPlayers != `OnlinePlayers ["Guest1"]` {
		t.Errorf("last presence: %q, %q", lastCount, lastPlayers)
	}
}

// presenceLines returns the Online and OnlinePlayers lines c receives until
// nothing arrives for quiet.
func presenceLines(c *client, quiet time.Duration) []string {
	var got []string
	for {
		select {
		case l := <-c.conn.lines:
			if strings.HasPrefix(l, "Online") {
				got = append(got, l)
			}
		case <-time.After(quiet):
			return got
		}
	}
}

// A burst of logins reaches the players already online as one broadcast,
// not one each: each broadcast sends the whole list to everyone. It runs in
// a synctest bubble, whose clock only moves when every goroutine is blocked,
// so the logins all happen before the pending broadcast, however slow the
// machine.
func TestPresenceBurstIsCoalesced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, Config{})
		h.m.presenceEvery = 300 * time.Millisecond
		watcher := loginGuestWith(h, "")
		time.Sleep(400 * time.Millisecond) // past the interval: the next change goes out at once

		first := loginGuestWith(h, "")
		var rest []*client
		for range 4 {
			rest = append(rest, loginGuestWith(h, ""))
		}
		got := presenceLines(watcher, 500*time.Millisecond)
		want := []string{
			"Online 2", `OnlinePlayers ["Guest1", "Guest2"]`, // the first login, at once
			"Online 6", `OnlinePlayers ["Guest1", "Guest2", "Guest3", "Guest4", "Guest5", "Guest6"]`, // the other four, together
		}
		if !slices.Equal(got, want) {
			t.Errorf("watcher got %q, want %q", got, want)
		}

		// Each new player got the list at login (loginGuestWith waited for
		// it). The last one already has the final list, so the broadcast
		// skips it; the first one doesn't, so it gets the final list too.
		if got := presenceLines(rest[3], 100*time.Millisecond); len(got) != 0 {
			t.Errorf("last login got %q again", got)
		}
		if got := presenceLines(first, 100*time.Millisecond); !slices.Equal(got, want[2:]) {
			t.Errorf("first login got %q, want %q", got, want[2:])
		}
	})
}

// A login doesn't wait for other players' broadcasts: its own list is sent
// at once, whatever is due.
func TestLoginGetsPresenceAtOnceDuringABurst(t *testing.T) {
	h := newHarness(t, Config{})
	h.m.presenceEvery = time.Hour // nothing else goes out during the test
	loginGuestWith(h, "")
	loginGuestWith(h, "") // schedules the broadcast an hour from now
	c := h.connect()
	c.send("Login Guest")
	c.expect("Welcome Guest3!")
	c.drainUntil("Online 3")
	c.expect(`OnlinePlayers ["Guest1", "Guest2", "Guest3"]`)
}
