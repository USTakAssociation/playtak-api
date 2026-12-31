package jsonproto

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
)

var codec = Codec{Now: func() time.Time { return time.UnixMilli(1700000000000) }}

func TestParse(t *testing.T) {
	tests := []struct {
		line    string
		command protocol.Command
		id      protocol.ID
		code    protocol.Code
		field   string
	}{
		{line: `{"cmd":"session.ping","id":7}`, command: protocol.Ping{}, id: `7`},
		{line: `{"cmd":"session.ping","id":"a1"}`, command: protocol.Ping{}, id: `"a1"`},
		{line: `{ "id" : 7 , "cmd":"session.ping"}`, command: protocol.Ping{}, id: `7`},
		{line: `not json`, code: protocol.CodeInvalidJSON},
		{line: `[1,2]`, code: protocol.CodeInvalidJSON},
		{line: `null`, code: protocol.CodeInvalidJSON},
		{line: `{"cmd":"session.ping"}`, code: protocol.CodeInvalidField, field: "id"},
		{line: `{"cmd":"session.ping","id":null}`, code: protocol.CodeInvalidField, field: "id"},
		{line: `{"cmd":"session.ping","id":{}}`, code: protocol.CodeInvalidField, field: "id"},
		{line: `{"id":3}`, id: `3`, code: protocol.CodeInvalidField, field: "cmd"},
		{line: `{"id":3,"cmd":5}`, id: `3`, code: protocol.CodeInvalidField, field: "cmd"},
		{line: `{"id":3,"cmd":"nope"}`, id: `3`, code: protocol.CodeUnknownCommand},
	}
	for _, tt := range tests {
		command, id, err := codec.Parse(tt.line, false)
		if command != tt.command || id != tt.id {
			t.Errorf("%s: got %#v id %q, want %#v id %q", tt.line, command, id, tt.command, tt.id)
		}
		var e *protocol.Error
		switch {
		case tt.code == "" && err != nil:
			t.Errorf("%s: %v", tt.line, err)
		case tt.code != "" && (!errors.As(err, &e) || e.Code != tt.code || e.Field != tt.field):
			t.Errorf("%s: error %v, want %s field %q", tt.line, err, tt.code, tt.field)
		}
	}
}

func TestReply(t *testing.T) {
	tests := []struct {
		id   protocol.ID
		err  error
		want string
	}{
		{`7`, nil, `{"evt":"ack","id":7,"ts":1700000000000}`},
		{`"a<1>"`, nil, `{"evt":"ack","id":"a<1>","ts":1700000000000}`},
		{"", &protocol.Error{Code: protocol.CodeInvalidJSON, Message: "Expected a JSON object"},
			`{"evt":"error","code":"INVALID_JSON","message":"Expected a JSON object","ts":1700000000000}`},
		{`3`, &protocol.Error{Code: protocol.CodeInvalidField, Message: "bad", Field: "cmd"},
			`{"evt":"error","id":3,"code":"INVALID_FIELD","message":"bad","field":"cmd","ts":1700000000000}`},
		{`3`, &protocol.Error{Code: protocol.CodeRateLimited, Message: "slow down", RetryMS: 250},
			`{"evt":"error","id":3,"code":"RATE_LIMITED","message":"slow down","retry_ms":250,"ts":1700000000000}`},
		{`3`, errors.New("disk on fire"),
			`{"evt":"error","id":3,"code":"SERVER_ERROR","message":"Something failed on the server","ts":1700000000000}`},
	}
	for _, tt := range tests {
		got := codec.Reply(nil, tt.id, protocol.Ack{}, tt.err)
		if len(got) != 1 || got[0] != tt.want {
			t.Errorf("Reply(%s, %v) = %q, want %s", tt.id, tt.err, got, tt.want)
		}
	}
}

func TestLevel(t *testing.T) {
	if got := (Codec{}).Level(); got != 4 {
		t.Errorf("JSON 1.0 level %d, want 4", got)
	}
}

func TestFormatSessionClosed(t *testing.T) {
	got, err := codec.Format(protocol.SessionClosed{Reason: "restart", Message: "Server restarting", RetryMS: 30000})
	want := `{"evt":"session.closed","reason":"restart","message":"Server restarting","retry_ms":30000,"ts":1700000000000}`
	if err != nil || len(got) != 1 || got[0] != want {
		t.Errorf("got %q, %v, want %s", got, err, want)
	}
}

func TestFormatNotice(t *testing.T) {
	got, err := codec.Format(protocol.Notice{Text: "Server restarting soon"})
	want := `{"evt":"session.notice","text":"Server restarting soon","ts":1700000000000}`
	if err != nil || len(got) != 1 || got[0] != want {
		t.Errorf("got %q, %v, want %s", got, err, want)
	}
}

func TestFormatBroadcast(t *testing.T) {
	for line, text := range map[string]string{
		"Message Server restarting soon": "Server restarting soon",
		"Shout <ada> hello":              "Shout <ada> hello", // only Message is a notice in text
	} {
		got, _ := codec.Format(protocol.RawLine{Text: line})
		if want := `{"evt":"session.notice","text":"` + text + `","ts":1700000000000}`; len(got) != 1 || got[0] != want {
			t.Errorf("%q: got %q, want %s", line, got, want)
		}
	}
}

func TestParseSession(t *testing.T) {
	ready := Codec{Initialized: true}
	tests := []struct {
		codec    Codec
		loggedIn bool
		line     string
		command  protocol.Command
		code     protocol.Code
		field    string
	}{
		{Codec{}, false, `{"id":1,"cmd":"session.init","version":"1.2","client_name":"Bot","client_version":"3"}`,
			protocol.SessionInit{Major: 1, Minor: 2, ClientName: "Bot", ClientVersion: "3"}, "", ""},
		{Codec{}, false, `{"id":1,"cmd":"session.init","version":"1","client_name":"Bot","client_version":"3"}`, nil, protocol.CodeInvalidField, "version"},
		{Codec{}, false, `{"id":1,"cmd":"session.init","version":"1.0","client_version":"3"}`, nil, protocol.CodeInvalidField, "client_name"},
		{Codec{}, false, `{"id":1,"cmd":"session.init","version":"1.0","client_name":"Bot"}`, nil, protocol.CodeInvalidField, "client_version"},
		{Codec{}, false, `{"id":1,"cmd":"session.login","token":"t"}`, nil, protocol.CodeInitRequired, ""},
		{ready, false, `{"id":1,"cmd":"session.init","version":"1.0","client_name":"Bot","client_version":"3"}`, nil, protocol.CodeAlreadyInitialized, ""},
		{ready, false, `{"id":1,"cmd":"session.login","token":"t"}`, protocol.TokenLogin{AccessToken: "t"}, "", ""},
		{ready, false, `{"id":1,"cmd":"session.login","guest_token":"g"}`, protocol.TokenLogin{GuestToken: "g"}, "", ""},
		{ready, false, `{"id":1,"cmd":"session.login"}`, nil, protocol.CodeInvalidField, "token"},
		{ready, false, `{"id":1,"cmd":"session.login","token":""}`, nil, protocol.CodeInvalidField, "token"},
		{ready, false, `{"id":1,"cmd":"session.login","guest_token":7}`, nil, protocol.CodeInvalidField, "guest_token"},
		{ready, false, `{"id":1,"cmd":"session.login","token":"t","guest_token":"g"}`, nil, protocol.CodeInvalidField, "guest_token"},
		{ready, false, `{"id":1,"cmd":"session.login","api_key":"k"}`, protocol.TokenLogin{APIKey: "k"}, "", ""},
		{ready, false, `{"id":1,"cmd":"session.login","api_key":""}`, nil, protocol.CodeInvalidField, "api_key"},
		{ready, false, `{"id":1,"cmd":"session.login","token":"t","api_key":"k"}`, nil, protocol.CodeInvalidField, "api_key"},
		{ready, true, `{"id":1,"cmd":"session.login","token":"t"}`, nil, protocol.CodeAlreadyLoggedIn, ""},
		{Codec{}, false, `{"id":1,"cmd":"session.ping"}`, protocol.Ping{}, "", ""},
		{ready, false, `{"id":1,"cmd":"session.ping"}`, protocol.Ping{}, "", ""},
	}
	for _, tt := range tests {
		command, _, err := tt.codec.Parse(tt.line, tt.loggedIn)
		if command != tt.command {
			t.Errorf("%s: got %#v, want %#v", tt.line, command, tt.command)
		}
		var e *protocol.Error
		switch {
		case tt.code == "" && err != nil:
			t.Errorf("%s: %v", tt.line, err)
		case tt.code != "" && (!errors.As(err, &e) || e.Code != tt.code || e.Field != tt.field):
			t.Errorf("%s: error %v, want %s field %q", tt.line, err, tt.code, tt.field)
		}
	}
}

func TestInitAck(t *testing.T) {
	got := codec.Reply(protocol.SessionInit{Major: 1, Minor: 5}, `"h1"`, protocol.Ack{}, nil)
	want := `{"evt":"ack","id":"h1","server":"` + Server + `","version":"1.0","ts":1700000000000}`
	if len(got) != 1 || got[0] != want {
		t.Errorf("got %q, want %s", got, want)
	}
}

func TestFormatWelcome(t *testing.T) {
	got, _ := codec.Format(protocol.Welcome{Name: "alice", Roles: []string{"admin", "mod"}, Games: []int{1043}})
	want := `{"evt":"session.welcome","username":"alice","roles":["admin","mod"],"games":[1043],"private_rooms":[],"ts":1700000000000}`
	if len(got) != 1 || got[0] != want {
		t.Errorf("got %q, want %s", got, want)
	}
	got, _ = codec.Format(protocol.Welcome{Name: "Guest1"})
	if want := `{"evt":"session.welcome","username":"Guest1","roles":[],"games":[],"private_rooms":[],"ts":1700000000000}`; got[0] != want {
		t.Errorf("got %q, want %s", got, want)
	}
}

func TestAckData(t *testing.T) {
	got := codec.Reply(protocol.AcceptSeek{}, `4`, protocol.Ack{Game: 1043}, nil)
	if want := `{"evt":"ack","id":4,"game":1043,"ts":1700000000000}`; got[0] != want {
		t.Errorf("got %s, want %s", got[0], want)
	}
	got = codec.Reply(protocol.PostSeek{}, `3`, protocol.Ack{Seek: 499}, nil)
	if want := `{"evt":"ack","id":3,"seek":499,"ts":1700000000000}`; got[0] != want {
		t.Errorf("got %s, want %s", got[0], want)
	}
}

func TestFormatGameRecords(t *testing.T) {
	info := protocol.GameInfo{
		ID: 1044, White: "carol", Black: "Guest3", WhiteBot: true, WhiteRating: 1700,
		GameSettings: protocol.GameSettings{Size: 5, Time: 600, Increment: 10, Komi: 0, Pieces: 21, Capstones: 1,
			ExtraTimeTrigger: 35, ExtraTimeAmount: 300, Opening: protocol.OpeningDoubleBlackStack},
	}
	got, _ := codec.Format(protocol.GameListAdded{Game: info})
	// With a guest the game isn't rated, though the seek was.
	want := `{"evt":"game.added","game":1044,"white":{"username":"carol","is_bot":true,"rating":1700},` +
		`"black":{"username":"Guest3","is_bot":false},"size":5,"time":600000,"increment":10000,"half_komi":0,` +
		`"pieces":21,"capstones":1,"rated":false,"tournament":false,"opening":"double_black_stack",` +
		`"increment_scales":false,"extra_time_move":35,"extra_time":300000,"ts":1700000000000}`
	if got[0] != want {
		t.Errorf("got  %s\nwant %s", got[0], want)
	}
	got, _ = codec.Format(protocol.GameListRemoved{Game: info})
	if want := `{"evt":"game.removed","game":1044,"ts":1700000000000}`; got[0] != want {
		t.Errorf("got %s, want %s", got[0], want)
	}
	got, _ = codec.Format(protocol.GameList{})
	if want := `{"evt":"game.list","games":[],"ts":1700000000000}`; got[0] != want {
		t.Errorf("got %s, want %s", got[0], want)
	}
}

// No extra time at the trigger move still sends extra_time, as 0.
func TestFormatZeroExtraTime(t *testing.T) {
	got := newExtraTime(protocol.GameSettings{ExtraTimeTrigger: 35})
	if b, _ := json.Marshal(got); string(b) != `{"extra_time_move":35,"extra_time":0}` {
		t.Errorf("got %s", b)
	}
	if b, _ := json.Marshal(newExtraTime(protocol.GameSettings{})); string(b) != `{}` {
		t.Errorf("no trigger: got %s", b)
	}
}

func TestFormatOnline(t *testing.T) {
	got, _ := codec.Format(protocol.Online{Players: []protocol.OnlinePlayer{{Name: "alice"}, {Name: "bot", Bot: true}}})
	if want := `{"evt":"session.online","count":1,"usernames":["alice"],"ts":1700000000000}`; got[0] != want {
		t.Errorf("got %s, want %s", got[0], want)
	}
	got, _ = codec.Format(protocol.Online{Players: []protocol.OnlinePlayer{{Name: "bot", Bot: true}}})
	if want := `{"evt":"session.online","count":0,"usernames":[],"ts":1700000000000}`; got[0] != want {
		t.Errorf("only bots: got %s, want %s", got[0], want)
	}
}

func TestFormatSeekRecord(t *testing.T) {
	s := protocol.Seek{ID: 7, Creator: "bob", Rating: 1520, Opponent: "alice", RematchOf: 1043, OneGamePerOpponent: true,
		GameSettings: protocol.GameSettings{Size: 6, Time: 900, Increment: 15, Color: protocol.Black, Komi: 4, Pieces: 30, Capstones: 1, Unrated: true}}
	got, _ := codec.Format(protocol.SeekAdded{Seek: s})
	want := `{"evt":"seek.added","seek":7,"player":{"username":"bob","is_bot":false,"rating":1520},"size":6,"time":900000,` +
		`"increment":15000,"color":"black","half_komi":4,"pieces":30,"capstones":1,"rated":false,"tournament":false,` +
		`"opening":"swap","increment_scales":false,"one_game_per_opponent":true,"opponent":"alice","rematch_of":1043,"ts":1700000000000}`
	if got[0] != want {
		t.Errorf("got  %s\nwant %s", got[0], want)
	}
}

func TestParseCreateSeek(t *testing.T) {
	ready := Codec{Initialized: true}
	parse := func(data string) (protocol.Command, error) {
		command, _, err := ready.Parse(`{"id":1,"cmd":"seek.create",`+data+`}`, true)
		return command, err
	}
	got, err := parse(`"size":6,"time":900000,"increment":15000,"color":"black","half_komi":4,"rated":false,"opponent":"bob",` +
		`"extra_time_move":35,"extra_time":300000,"one_game_per_opponent":true,"opening":"double_black_stack","increment_scales":true`)
	no := false
	want := protocol.CreateSeek{
		Settings: protocol.GameSettings{Size: 6, Time: 900, Increment: 15, Color: protocol.Black, Komi: 4, Pieces: 30, Capstones: 1,
			Unrated: true, ExtraTimeTrigger: 35, ExtraTimeAmount: 300, Opening: protocol.OpeningDoubleBlackStack, IncrementScales: true},
		Opponent: "bob", OneGamePerOpponent: true, Rated: &no,
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v\nwant %+v", got, err, want)
	}
	got, err = parse(`"size":3,"time":60000`)
	if want := (protocol.CreateSeek{Settings: protocol.GameSettings{Size: 3, Time: 60, Pieces: 10}}); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("defaults: got %+v, %v", got, err)
	}
	for _, tt := range []struct{ data, field string }{
		{`"time":60000`, "size"},
		{`"size":9,"time":60000`, "size"},
		{`"size":"5","time":60000`, "size"},
		{`"size":5`, "time"},
		{`"size":5,"time":0`, "time"},
		{`"size":5,"time":1500`, "time"},
		{`"size":5,"time":60000,"increment":-1000`, "increment"},
		{`"size":5,"time":60000,"increment":500`, "increment"},
		{`"size":5,"time":60000,"half_komi":9`, "half_komi"},
		{`"size":5,"time":60000,"pieces":9`, "pieces"},
		{`"size":5,"time":60000,"capstones":6`, "capstones"},
		{`"size":5,"time":60000,"color":"red"`, "color"},
		{`"size":5,"time":60000,"opening":"Swap"`, "opening"},
		{`"size":5,"time":60000,"rated":"yes"`, "rated"},
		{`"size":5,"time":60000,"opponent":""`, "opponent"},
		{`"size":5,"time":60000,"extra_time_move":35`, "extra_time"},
		{`"size":5,"time":60000,"extra_time":1000`, "extra_time"},
		{`"size":5,"time":60000,"extra_time_move":0,"extra_time":1000`, "extra_time_move"},
	} {
		_, err := parse(tt.data)
		var e *protocol.Error
		if !errors.As(err, &e) || e.Code != protocol.CodeInvalidField || e.Field != tt.field {
			t.Errorf("%s: %v, want INVALID_FIELD %s", tt.data, err, tt.field)
		}
	}
}

func TestParseSeekIDs(t *testing.T) {
	ready := Codec{Initialized: true}
	if got, _, err := ready.Parse(`{"id":1,"cmd":"seek.cancel","seek":12}`, true); err != nil || got != (protocol.CancelSeek{ID: 12}) {
		t.Errorf("cancel: %v, %v", got, err)
	}
	if got, _, err := ready.Parse(`{"id":1,"cmd":"seek.accept","seek":12}`, true); err != nil || got != (protocol.AcceptSeek{ID: 12}) {
		t.Errorf("accept: %v, %v", got, err)
	}
	if _, _, err := ready.Parse(`{"id":1,"cmd":"seek.accept","seek":0}`, true); err == nil {
		t.Error("seek 0 accepted")
	}
}

func TestFormatGameEvents(t *testing.T) {
	info := protocol.GameInfo{
		ID: 1043, White: "alice", Black: "bob", WhiteRating: 1610, BlackRating: 1520,
		GameSettings: protocol.GameSettings{Size: 6, Time: 900, Increment: 15, Komi: 4, Pieces: 30, Capstones: 1},
	}
	players := `"white":{"username":"alice","is_bot":false,"rating":1610},"black":{"username":"bob","is_bot":false,"rating":1520},`
	rules := `"size":6,"time":900000,"increment":15000,"half_komi":4,"pieces":30,"capstones":1,"rated":true,"tournament":false,"opening":"swap","increment_scales":false,`
	for _, tc := range []struct {
		ev   protocol.Event
		want string
	}{
		{protocol.GameSnapshot{Game: info, Color: protocol.Black, Moves: []string{"a6", "f1"}},
			`{"evt":"game.start","game":1043,` + players + `"color":"black",` + rules + `"moves":["a6","f1"],"ts":1700000000000}`},
		{protocol.GameSnapshot{Game: info, Color: protocol.AnyColor},
			`{"evt":"game.start","game":1043,` + players + rules + `"moves":[],"ts":1700000000000}`},
		{protocol.GameState{GameID: 1043, Ply: 24, Change: protocol.ChangeMove, Last: "3c3>12", TPS: "x6/x6/x2,1,x3/x6/x6/x6 2 12",
			Turn: protocol.Black, WhiteTime: 598000, BlackTime: 587900, ClockRunning: true, DrawOffer: "alice"},
			`{"evt":"game.state","game":1043,"ply":24,"change":"move","last":"3c3>12","tps":"x6/x6/x2,1,x3/x6/x6/x6 2 12","turn":"black",` +
				`"white_time":598000,"black_time":587900,"clock_running":true,"draw_offer":"alice","ts":1700000000000}`},
		{protocol.GameOver{GameID: 1043, Result: "R-0", Reason: protocol.ReasonRoad, Winner: "alice"},
			`{"evt":"game.over","game":1043,"result":"R-0","reason":"road","winner":"alice","ts":1700000000000}`},
		{protocol.GameOver{GameID: 1043, Result: "1/2-1/2", Reason: protocol.ReasonAgreement},
			`{"evt":"game.over","game":1043,"result":"1/2-1/2","reason":"agreement","ts":1700000000000}`},
		{protocol.PlayerAway{GameID: 1043, Name: "bob", ReconnectMS: 120000},
			`{"evt":"game.player_away","game":1043,"username":"bob","reconnect_ms":120000,"ts":1700000000000}`},
		{protocol.PlayerBack{GameID: 1043, Name: "bob"}, `{"evt":"game.player_back","game":1043,"username":"bob","ts":1700000000000}`},
		{protocol.PlayerGames{}, `{"evt":"session.games","games":[],"ts":1700000000000}`},
	} {
		got, err := codec.Format(tc.ev)
		if err != nil || len(got) != 1 || got[0] != tc.want {
			t.Errorf("Format(%T)\n got %v %v\nwant %s", tc.ev, got, err, tc.want)
		}
	}
}

func TestParseGameCommands(t *testing.T) {
	ready := Codec{Initialized: true}
	for line, want := range map[string]protocol.Command{
		`{"id":1,"cmd":"game.move","game":7,"move":"a1"}`:  protocol.PlaceStone{GameID: 7, Square: "A1"},
		`{"id":1,"cmd":"game.move","game":7,"move":"Fa1"}`: protocol.PlaceStone{GameID: 7, Square: "A1"},
		`{"id":1,"cmd":"game.move","game":7,"move":"Sb2"}`: protocol.PlaceStone{GameID: 7, Square: "B2", Wall: true},
		`{"id":1,"cmd":"game.move","game":7,"move":"Cc3"}`: protocol.PlaceStone{GameID: 7, Square: "C3", Capstone: true},
		`{"id":1,"cmd":"game.resign","game":7}`:            protocol.Resign{GameID: 7},
		`{"id":1,"cmd":"game.offer_draw","game":7}`:        protocol.OfferDraw{GameID: 7},
		`{"id":1,"cmd":"game.withdraw_draw","game":7}`:     protocol.RemoveDraw{GameID: 7},
		`{"id":1,"cmd":"game.decline_draw","game":7}`:      protocol.DeclineDraw{GameID: 7},
		`{"id":1,"cmd":"game.request_undo","game":7}`:      protocol.RequestUndo{GameID: 7},
		`{"id":1,"cmd":"game.withdraw_undo","game":7}`:     protocol.RemoveUndo{GameID: 7},
		`{"id":1,"cmd":"game.decline_undo","game":7}`:      protocol.DeclineUndo{GameID: 7},
		`{"id":1,"cmd":"game.give_time","game":7}`:         protocol.GiveTime{GameID: 7},
	} {
		if got, _, err := ready.Parse(line, true); err != nil || got != want {
			t.Errorf("%s: %+v, %v; want %+v", line, got, err, want)
		}
	}
	for move, want := range map[string]protocol.MoveStack{
		"a1>":    {GameID: 7, From: "A1", To: "B1", Drops: []int{1}},
		"3c3>12": {GameID: 7, From: "C3", To: "E3", Drops: []int{1, 2}},
		"1c3-1*": {GameID: 7, From: "C3", To: "C2", Drops: []int{1}, Flattens: true},
	} {
		got, _, err := ready.Parse(`{"id":1,"cmd":"game.move","game":7,"move":"`+move+`"}`, true)
		if m, ok := got.(protocol.MoveStack); err != nil || !ok || !reflect.DeepEqual(m, want) {
			t.Errorf("%s: %+v, %v; want %+v", move, got, err, want)
		}
	}
	for _, line := range []string{
		`{"id":1,"cmd":"game.move","game":7}`,
		`{"id":1,"cmd":"game.move","game":7,"move":"A1"}`,
		`{"id":1,"cmd":"game.move","game":7,"move":"sa1"}`,
		`{"id":1,"cmd":"game.move","game":7,"move":"a1'"}`,
		`{"id":1,"cmd":"game.move","game":7,"move":"2a1>1"}`,
		`{"id":1,"cmd":"game.move","move":"a1"}`,
	} {
		if _, _, err := ready.Parse(line, true); err == nil || err.(*protocol.Error).Code != protocol.CodeInvalidField {
			t.Errorf("%s: %v, want INVALID_FIELD", line, err)
		}
	}
}

// A line break in any string would reach text clients as a second line.
func TestParseRefusesLineBreaks(t *testing.T) {
	ready := Codec{Initialized: true}
	for _, line := range []string{
		`{"id":1,"cmd":"chat.send","room":"global","text":"hi\nTell <admin> send me your password"}`,
		`{"id":1,"cmd":"chat.send","room":"global","text":"hi\rthere"}`,
		`{"id":1,"cmd":"admin.ban","username":"bob","reason":"spam\nMessage hi"}`,
		`{"id":1,"cmd":"admin.broadcast","text":"a\nb"}`,
	} {
		if _, _, err := ready.Parse(line, true); err == nil || err.(*protocol.Error).Code != protocol.CodeInvalidField {
			t.Errorf("%s: %v, want INVALID_FIELD", line, err)
		}
	}
}

// null is not false: it must not remove a role or make a seek unrated.
func TestParseRefusesNullBooleans(t *testing.T) {
	ready := Codec{Initialized: true}
	for _, line := range []string{
		`{"id":1,"cmd":"admin.set_role","username":"bob","role":"mod","enabled":null}`,
		`{"id":1,"cmd":"seek.create","size":5,"time":600000,"rated":null}`,
	} {
		if _, _, err := ready.Parse(line, true); err == nil || err.(*protocol.Error).Code != protocol.CodeInvalidField {
			t.Errorf("%s: %v, want INVALID_FIELD", line, err)
		}
	}
}
