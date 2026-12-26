package jsonproto

import (
	"errors"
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
		got := codec.Reply(nil, tt.id, tt.err)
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
		{ready, false, `{"id":1,"cmd":"session.login","api_key":"k"}`, nil, protocol.CodeInvalidField, "api_key"},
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
	got := codec.Reply(protocol.SessionInit{Major: 1, Minor: 5}, `"h1"`, nil)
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
