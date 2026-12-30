package jsonsuite_test

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"tak-tests/internal/client"
)

// Wire smoke tests across formats: a text v0 client and a JSON client in
// the same lobby, game, chat and moderation action. internal/session's
// cross tests check every scenario's transcript; these check the real wire.

func textGuest(t *testing.T) (*client.Client, string) {
	t.Helper()
	c := client.New(t, telnetAddr())
	return c, client.LoginGuest(t, c)
}

// field returns the nth space-separated field of line as an int.
func field(t *testing.T, line string, n int) int {
	t.Helper()
	f := strings.Fields(line)
	if len(f) <= n {
		t.Fatalf("too few fields in %q", line)
	}
	id, err := strconv.Atoi(f[n])
	if err != nil {
		t.Fatalf("field %d of %q: %v", n, line, err)
	}
	return id
}

func TestCrossTextSeekJSONAccept(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		text, textName := textGuest(t)
		j := guest(t, tr)
		text.Send("Seek 5 600 30 W 0 21 1 0 0 ")
		seek := field(t, text.DrainUntil("Seek new "), 2)
		m := j.NextWhere("seek.added", func(m client.Msg) bool { return m.Int("seek") == seek })
		if p, _ := m["player"].(map[string]any); p["username"] != textName {
			t.Errorf("seek.added %s", m.Raw())
		}
		game := j.Do("seek.accept", fields{"seek": seek}).Int("game")
		if field(t, text.DrainUntil("Game Start "), 2) != game {
			t.Errorf("text Game Start is not game %d", game)
		}
		if m := j.Next("game.start"); m.Str("color") != "black" {
			t.Errorf("game.start %s", m.Raw())
		}
		text.Send(fmt.Sprintf("Game#%d P E5", game))
		if s := moved(t, j, game); s.Str("last") != "e5" {
			t.Errorf("state %s", s.Raw())
		}
		move(t, j, game, "a1")
		text.DrainUntil(fmt.Sprintf("Game#%d P A1", game))
		text.Send(fmt.Sprintf("Game#%d Resign", game))
		if m := over(t, j, game); m.Str("result") != "0-1" || m.Str("winner") != j.Name {
			t.Errorf("game.over %s", m.Raw())
		}
		text.DrainUntil(fmt.Sprintf("Game#%d Over 0-1", game))
	})
}

func TestCrossJSONSeekTextAccept(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		j := guest(t, tr)
		text, _ := textGuest(t)
		seek := postSeek(t, j, seek5)
		text.DrainUntil(fmt.Sprintf("Seek new %d %s 5 600 30 W", seek, j.Name))
		text.Send(fmt.Sprintf("Accept %d", seek))
		start := text.DrainUntil("Game Start ")
		game := field(t, start, 2)
		if !strings.Contains(start, "black") {
			t.Errorf("text Game Start %q, want black", start)
		}
		j.NextWhere("game.start", func(m client.Msg) bool { return m.Int("game") == game })
		move(t, j, game, "e5")
		text.DrainUntil(fmt.Sprintf("Game#%d P E5", game))
		text.Send(fmt.Sprintf("Game#%d P A1", game))
		if s := moved(t, j, game); s.Str("last") != "a1" {
			t.Errorf("state %s", s.Raw())
		}
		resign(t, j, game)
		text.DrainUntil(fmt.Sprintf("Game#%d Over 0-1", game))
	})
}

func TestCrossObserveAndChat(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		white, black, game := startGame(t, tr)
		watcher, watcherName := textGuest(t)
		watcher.Send(fmt.Sprintf("Observe %d", game))
		watcher.DrainUntil(fmt.Sprintf("Observe %d", game))
		move(t, white, game, "e5")
		watcher.DrainUntil(fmt.Sprintf("Game#%d P E5", game))

		text := unique("hello ")
		watcher.Send("Shout " + text)
		if m := message(t, black, "global", text); m.Str("username") != watcherName {
			t.Errorf("chat.message %s", m.Raw())
		}
		reply := unique("hi ")
		black.Do("chat.send", fields{"room": "global", "text": reply})
		watcher.DrainUntil(fmt.Sprintf("Shout <%s> %s", black.Name, reply))
		resign(t, white, game)
		watcher.DrainUntil(fmt.Sprintf("Game#%d Over 0-1", game))
	})
}

func TestCrossModeration(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		name, password := adminUser(t)
		textAdmin := client.New(t, telnetAddr())
		client.LoginUser(t, textAdmin, name, password)
		target := guest(t, tr)
		textAdmin.Send("sudo kick " + target.Name)
		if m := target.Closed(); m.Str("reason") != "kicked" {
			t.Errorf("session.closed %s", m.Raw())
		}

		jsonAdmin := admin(t, tr)
		_, victimName := textGuest(t)
		jsonAdmin.Do("admin.kick", fields{"username": victimName})
		// A kicked text client is just closed; watch it leave the online list.
		deadline := time.Now().Add(client.DefaultTimeout)
		for slices.Contains(list(t, jsonAdmin, "online"), victimName) {
			if time.Now().After(deadline) {
				t.Fatalf("%s still online after admin.kick", victimName)
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
}

func TestCrossSeekRemovedForText(t *testing.T) {
	both(t, func(t *testing.T, tr client.Transport) {
		j := guest(t, tr)
		text, _ := textGuest(t)
		seek := postSeek(t, j, seek5)
		text.DrainUntil(fmt.Sprintf("Seek new %d ", seek))
		j.Do("seek.cancel", fields{"seek": seek})
		text.DrainUntil(fmt.Sprintf("Seek remove %d ", seek))
	})
}
