package protocol

// Chat commands.
type (
	PostShout     struct{ Text string }
	PostRoomShout struct{ Room, Text string }
	JoinRoom      struct{ Room string }
	LeaveRoom     struct{ Room string }
	SendTell      struct{ To, Text string }
	// OpenPrivate is JSON's chat.open: the private room with player Name.
	OpenPrivate struct{ Name string }
)

func (PostShout) command()     {}
func (PostRoomShout) command() {}
func (JoinRoom) command()      {}
func (LeaveRoom) command()     {}
func (SendTell) command()      {}
func (OpenPrivate) command()   {}
