package jsonproto

import (
	"github.com/USTakAssociation/playtak-api/tak-server/internal/protocol"
)

// The admin.* commands are the text protocol's sudo commands. Text is what
// the moderation log shows for them.

func decodeAdmin(action protocol.SudoAction) func(fields) (protocol.Command, error) {
	return func(f fields) (protocol.Command, error) {
		name, ok := f.text("username")
		if !ok {
			return nil, invalidField("username")
		}
		return protocol.Sudo{Text: adminNames[action] + " " + name, Action: action, Name: name}, nil
	}
}

var adminNames = map[protocol.SudoAction]string{
	protocol.SudoGag: "admin.gag", protocol.SudoUngag: "admin.ungag", protocol.SudoKick: "admin.kick",
	protocol.SudoUnban: "admin.unban", protocol.SudoRevoke: "admin.revoke",
}

func decodeBan(f fields) (protocol.Command, error) {
	name, ok := f.text("username")
	if !ok {
		return nil, invalidField("username")
	}
	reason, ok := f.text("reason")
	if !ok {
		return nil, invalidField("reason")
	}
	return protocol.Sudo{Text: "admin.ban " + name + " " + reason, Action: protocol.SudoBan, Name: name, Arg: reason}, nil
}

var listGroups = map[string]bool{"gag": true, "mod": true, "ban": true, "admin": true, "online": true}

func decodeList(f fields) (protocol.Command, error) {
	group, ok := f.text("group")
	if !ok || !listGroups[group] {
		return nil, invalidField("group")
	}
	return protocol.Sudo{Text: "admin.list " + group, Action: protocol.SudoList, Arg: group}, nil
}

func decodeBroadcast(f fields) (protocol.Command, error) {
	text, ok := f.text("text")
	if !ok {
		return nil, invalidField("text")
	}
	return protocol.Sudo{Text: "admin.broadcast " + text, Action: protocol.SudoBroadcast, Arg: text}, nil
}

// roleActions are set_role's actions: on, then off.
var roleActions = map[string][2]protocol.SudoAction{
	"mod":   {protocol.SudoMod, protocol.SudoUnmod},
	"admin": {protocol.SudoAdmin, protocol.SudoUnadmin},
	"bot":   {protocol.SudoBot, protocol.SudoUnbot},
}

func decodeSetRole(f fields) (protocol.Command, error) {
	name, ok := f.text("username")
	if !ok {
		return nil, invalidField("username")
	}
	role, ok := f.text("role")
	actions, known := roleActions[role]
	if !ok || !known {
		return nil, invalidField("role")
	}
	var enabled bool
	if sent, err := f.boolean("enabled", &enabled); err != nil || !sent {
		return nil, invalidField("enabled")
	}
	action, verb := actions[1], " off"
	if enabled {
		action, verb = actions[0], " on"
	}
	return protocol.Sudo{Text: "admin.set_role " + name + " " + role + verb, Action: action, Name: name}, nil
}
