// Package jsonproto is the JSON protocol (docs/json-protocol.md): one JSON
// object per message, commands with a "cmd" and an "id", and events with an
// "evt" and a "ts".
package jsonproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
)

// Codec is the JSON protocol at version 1.Minor.
type Codec struct {
	Minor int
	Now   func() time.Time // for "ts"; nil means time.Now
}

var _ protocol.Codec = Codec{}

// Level is 4+m for JSON 1.m: 1.0 can play what text Protocol 4 can.
func (c Codec) Level() int { return 4 + c.Minor }

// HoldsEvents is true: the spec's ack or error comes before the events a
// command causes.
func (c Codec) HoldsEvents() bool { return true }

// fields is a command's data, by name.
type fields map[string]json.RawMessage

// commands decodes each command the codec knows. More are added as their
// features land.
var commands = map[string]func(fields) (protocol.Command, error){
	"session.ping": func(fields) (protocol.Command, error) { return protocol.Ping{}, nil },
}

func (c Codec) Parse(line string, _ bool) (protocol.Command, protocol.ID, error) {
	var msg fields
	if err := json.Unmarshal([]byte(line), &msg); err != nil || msg == nil {
		return nil, "", &protocol.Error{Code: protocol.CodeInvalidJSON, Message: "Expected a JSON object"}
	}
	raw, ok := msg["id"]
	if !ok || !validID(raw) {
		return nil, "", invalidField("id")
	}
	id := protocol.ID(raw)
	var name string
	if json.Unmarshal(msg["cmd"], &name) != nil || name == "" {
		return nil, id, invalidField("cmd")
	}
	decode, ok := commands[name]
	if !ok {
		return nil, id, &protocol.Error{Code: protocol.CodeUnknownCommand, Message: "Unknown command: " + name}
	}
	command, err := decode(msg)
	return command, id, err
}

// validID reports whether raw is a string or a number, as ids must be.
func validID(raw json.RawMessage) bool {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return false
	}
	switch v.(type) {
	case string, float64:
		return true
	}
	return false
}

func invalidField(name string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeInvalidField, Message: "Missing or wrong field: " + name, Field: name}
}

// Format renders an event. Events the JSON protocol doesn't have yet are
// left out; each gets its format with the feature that needs it.
func (c Codec) Format(event protocol.Event) ([]string, error) {
	switch ev := event.(type) {
	case protocol.SessionClosed:
		f := []field{{"reason", ev.Reason}, {"message", ev.Message}}
		if ev.RetryMS > 0 {
			f = append(f, field{"retry_ms", ev.RetryMS})
		}
		return []string{c.encode("session.closed", "", f...)}, nil
	}
	return nil, nil
}

func (c Codec) Reply(_ protocol.Command, id protocol.ID, err error) []string {
	if err == nil {
		return []string{c.encode("ack", id)}
	}
	var e *protocol.Error
	if !errors.As(err, &e) {
		e = &protocol.Error{Code: protocol.CodeServerError, Message: "Something failed on the server"}
	}
	f := []field{{"code", e.Code}, {"message", e.Message}}
	if e.Field != "" {
		f = append(f, field{"field", e.Field})
	}
	if e.RetryMS > 0 {
		f = append(f, field{"retry_ms", e.RetryMS})
	}
	return []string{c.encode("error", id, f...)}
}

type field struct {
	name  string
	value any
}

// encode writes a server message with its fields in a fixed order: evt,
// id, the data, then ts, as the spec's examples show them.
func (c Codec) encode(evt string, id protocol.ID, data ...field) string {
	var b strings.Builder
	b.WriteString(`{"evt":`)
	b.WriteString(value(evt))
	if id != "" {
		b.WriteString(`,"id":`)
		b.WriteString(string(id))
	}
	for _, f := range data {
		b.WriteString(`,"` + f.name + `":`)
		b.WriteString(value(f.value))
	}
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	b.WriteString(`,"ts":`)
	b.WriteString(value(now().UnixMilli()))
	b.WriteString("}")
	return b.String()
}

// value is v as JSON. HTML isn't escaped: the output isn't embedded in HTML.
func value(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic("jsonproto: " + err.Error()) // only the codec's own values reach here
	}
	return strings.TrimSuffix(b.String(), "\n")
}
