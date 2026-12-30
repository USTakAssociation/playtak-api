# Text suite to JSON suite

Every test in `../suite` (text protocol v4) and its counterpart here (JSON
protocol v1). Several text tests can share one JSON test where JSON has one
format for what text splits by version. A text test with no counterpart
would say `none: <reason>` in the JSON column; there are none.
`mapping_test.go` fails if a text test is missing from this table or a
named JSON test doesn't exist.

## admin_test.go

| Text test | JSON test | Notes |
| --- | --- | --- |
| TestSudoRejectedForGuest | TestSudoRejectedForGuest |  |
| TestSudoRejectedForNormalUser | TestSudoRejectedForNormalUser |  |
| TestSudoListOnline | TestSudoListOnline |  |
| TestSudoListMod | TestSudoListMod |  |
| TestSudoListBan | TestSudoListBan |  |
| TestSudoListGag | TestSudoListGag |  |
| TestSudoListAdmin | TestSudoListAdmin |  |
| TestSudoListUnknownGroup | TestSudoListUnknownGroup |  |
| TestSudoGagAndUngag | TestSudoGagAndUngag |  |
| TestSudoGagNonExistentUser | TestSudoGagNonExistentUser |  |
| TestSudoUngagNotGaggedUser | TestSudoUngagNotGaggedUser | JSON acks; text replies "not gagged" |
| TestSudoKick | TestSudoKick |  |
| TestSudoKickNotLoggedIn | TestSudoKickNotLoggedIn |  |
| TestSudoBroadcast | TestSudoBroadcast |  |
| TestSudoBroadcastRejectedForMod | TestSudoBroadcastRejectedForMod | Makes testuser3 a moderator for the test; the text test skips |
| TestSudoSetPassword | TestSudoSetPassword | Over REST: JSON never carries passwords |

## auth_test.go

| Text test | JSON test | Notes |
| --- | --- | --- |
| TestAuthGuestLogin | TestAuthGuestLogin |  |
| TestGuestNamesAreUnique | TestGuestNamesAreUnique |  |
| TestAuthGuestTokenRejoin | TestAuthGuestTokenRejoin |  |
| TestAuthNamedLogin | TestAuthNamedLogin |  |
| TestAuthNamedLoginWrongPassword | TestAuthNamedLoginWrongPassword |  |
| TestAuthNamedLoginNonExistentUser | TestAuthNamedLoginNonExistentUser |  |
| TestAuthNamedLoginShortUsername | TestAuthNamedLoginShortUsername |  |
| TestAuthDoubleLoginDisconnectsFirst | TestAuthDoubleLoginDisconnectsFirst |  |
| TestAuthDoubleLoginFirstConnectionClosed | TestAuthDoubleLoginFirstConnectionClosed |  |
| TestAuthChangePassword | TestAuthChangePassword | Over REST |
| TestAuthChangePasswordWrongOld | TestAuthChangePasswordWrongOld | Over REST |
| TestAuthRegistrationBadFormat | TestAuthRegistrationBadFormat | Over REST |
| TestAuthRegistrationGuestInName | TestAuthRegistrationGuestInName | Over REST |
| TestAuthRegistrationNameTaken | TestAuthRegistrationNameTaken | Over REST |

## chat_test.go

| Text test | JSON test | Notes |
| --- | --- | --- |
| TestChatShoutBroadcastToAll | TestChatShoutBroadcastToAll |  |
| TestChatShoutIncludesAngleBrackets | TestChatShoutIncludesUsername | JSON sends the sender in `username` |
| TestChatShoutSentToSelf | TestChatShoutSentToSelf |  |
| TestChatTellDeliveredToTarget | TestChatTellDeliveredToTarget | Tell is `chat.open` plus `chat.send` to the private room |
| TestChatToldConfirmationSentToSender | TestChatToldConfirmationSentToSender | The sender gets its own `chat.message` |
| TestChatTellAngleBracketsInTold | TestChatToldConfirmationSentToSender | Tell is a private room; the echo carries `username` |
| TestChatTellToNonExistentPlayerReturnsError | TestChatTellToNonExistentPlayerReturnsError |  |
| TestChatTellToOfflinePlayerReturnsError | TestChatTellToOfflinePlayerReturnsError |  |
| TestChatJoinRoom | TestChatJoinRoom |  |
| TestChatLeaveRoom | TestChatLeaveRoom |  |
| TestChatShoutRoomDeliveredToMembers | TestChatShoutRoomDeliveredToMembers |  |
| TestChatShoutRoomNotDeliveredToNonMembers | TestChatShoutRoomNotDeliveredToNonMembers |  |
| TestChatShoutRoomAfterLeave | TestChatShoutRoomAfterLeave |  |

## clock_test.go

| Text test | JSON test | Notes |
| --- | --- | --- |
| TestClockProtocol0UsesTimeInSeconds | TestClockTimesAreMilliseconds | JSON times are always ms |
| TestClockProtocol1UsesTimems | TestClockTimesAreMilliseconds | JSON times are always ms |
| TestClockTimeNotSentBeforeFirstMove | TestClockNotRunningBeforeFirstMove | JSON always sends times; `clock_running` is false |
| TestClockTimeSentAfterEachMove | TestClockTimeSentAfterEachMove |  |
| TestClockIncrementAppliedAfterMove | TestClockIncrementAppliedAfterMove |  |
| TestClockGiveTimeOnce | TestClockGiveTimeOnce |  |
| TestClockGiveTimeUpdatesClockMessage | TestClockGiveTimeUpdatesClockMessage |  |

## connection_test.go

| Text test | JSON test | Notes |
| --- | --- | --- |
| TestConnectionWelcomeMessage | TestConnectionWelcomeMessage |  |
| TestConnectionWelcomeMessageOrdering | TestConnectionWelcomeMessageOrdering |  |
| TestConnectionQuitBeforeLogin | TestConnectionQuitBeforeLogin |  |
| TestConnectionQuitAfterLogin | TestConnectionQuitAfterLogin |  |
| TestConnectionUnknownCommandPreAuth | TestConnectionUnknownCommandPreAuth |  |
| TestConnectionUnknownCommandPostAuth | TestConnectionUnknownCommandPostAuth |  |
| TestConnectionClientNameOK | TestConnectionClientNameOK |  |
| TestConnectionClientNameBeforeLogin | TestConnectionClientNameBeforeLogin |  |
| TestConnectionPingPreAuth | TestConnectionPingPreAuth |  |
| TestConnectionPingPostAuth | TestConnectionPingPostAuth |  |
| TestConnectionMultiplePings | TestConnectionMultiplePings |  |
| TestConnectionOnlineCountOnConnect | TestConnectionOnlineCountOnConnect |  |
| TestConnectionOnlinePlayers | TestConnectionOnlinePlayers |  |

## draw_test.go

| Text test | JSON test | Notes |
| --- | --- | --- |
| TestDrawOfferSentToOpponent | TestDrawOfferSentToOpponent |  |
| TestDrawAcceptedEndsGame | TestDrawAcceptedEndsGame |  |
| TestDrawResultIsHalfHalf | TestDrawResultIsHalfHalf |  |
| TestDrawRemoveDraw | TestDrawRemoveDraw |  |
| TestDrawNotAcceptedBySamePlayer | TestDrawNotAcceptedBySamePlayer |  |
| TestDrawGameListRemovedAfterDraw | TestDrawGameListRemovedAfterDraw |  |

## game_test.go

| Text test | JSON test | Notes |
| --- | --- | --- |
| TestGameStartSentToBothPlayers | TestGameStartSentToBothPlayers |  |
| TestGameStartContainsCorrectSize | TestGameStartContainsCorrectSize |  |
| TestGameStartColorAssignment | TestGameStartColorAssignment |  |
| TestGamePlaceFlatFirstMove | TestGamePlaceFlatFirstMove |  |
| TestGamePlaceMoveEchoedToOpponent | TestGamePlaceMoveEchoedToOpponent |  |
| TestGamePlaceCapstoneOnFirstMoveFails | TestGamePlaceCapstoneOnFirstMoveFails |  |
| TestGamePlaceWallOnFirstMoveFails | TestGamePlaceWallOnFirstMoveFails |  |
| TestGamePlaceMoveNotYourTurn | TestGamePlaceMoveNotYourTurn |  |
| TestGamePlaceOnOccupiedSquareFails | TestGamePlaceOnOccupiedSquareFails |  |
| TestGamePlaceCapstoneAfterOpening | TestGamePlaceCapstoneAfterOpening |  |
| TestGamePlaceWallAfterOpening | TestGamePlaceWallAfterOpening |  |
| TestGameMoveStackBasic | TestGameMoveStackBasic |  |
| TestGameMoveStackOutOfBoundsFails | TestGameMoveStackOutOfBoundsFails |  |
| TestGameMoveFirstMoveFails | TestGameMoveFirstMoveFails |  |
| TestGameRoadWinWhite | TestGameRoadWinWhite |  |
| TestGameResignWhiteLoses | TestGameResignWhiteLoses |  |
| TestGameResignBlackLoses | TestGameResignBlackLoses |  |
| TestGameListShowsActiveGame | TestGameListShowsActiveGame |  |
| TestGameListRemoveOnGameEnd | TestGameListRemoveOnGameEnd |  |
| TestGameShowGame | TestGameShowGame | `game.sync` |
| TestGameShowSquare | TestGameShowSquare | No square query: checks the square in `tps` |

## observe_test.go

| Text test | JSON test | Notes |
| --- | --- | --- |
| TestObserveReceivesObserveMessage | TestObserveReceivesObserveMessage |  |
| TestObserveReceivesMoveHistory | TestObserveReceivesMoveHistory |  |
| TestObserverReceivesLiveMoves | TestObserverReceivesLiveMoves |  |
| TestObserverReceivesTimeUpdates | TestObserverReceivesTimeUpdates |  |
| TestObserverReceivesGameOver | TestObserverReceivesGameOver |  |
| TestObserveInvalidGameID | TestObserveInvalidGameID |  |
| TestObserveUnobservePath | TestObserveUnobservePath |  |
| TestObserveUnobserveStopsMoveEchoes | TestObserveUnobserveStopsMoveEchoes |  |
| TestObserveMultipleObservers | TestObserveMultipleObservers |  |

## protocol_test.go

| Text test | JSON test | Notes |
| --- | --- | --- |
| TestProtocolVersion0IsDefault | TestProtocolInitVersion | JSON picks its version in `session.init` |
| TestProtocolVersion1Accepted | TestProtocolInitVersion |  |
| TestProtocolVersion2Accepted | TestProtocolInitNewerMinor |  |
| TestProtocolVersion3Accepted | TestProtocolInitNewerMinor |  |
| TestProtocolVersion4Accepted | TestProtocolInitUnsupportedMajor |  |
| TestProtocolGameListFormatV0to3 | TestGameListShowsActiveGame | One JSON format for every version |
| TestProtocolGameListFormatV4 | TestGameListShowsActiveGame | One JSON format for every version |
| TestProtocolGameStartFormatV0and1 | TestGameStartSentToBothPlayers | One JSON format for every version |
| TestProtocolGameStartFormatV2and3 | TestGameStartSentToBothPlayers | One JSON format for every version |
| TestProtocolGameStartFormatV4 | TestGameStartSentToBothPlayers | One JSON format for every version |
| TestProtocolSeekNewFormatV0and1 | TestSeekPost | One JSON format for every version |
| TestProtocolSeekNewFormatV2and3 | TestSeekPost | One JSON format for every version |
| TestProtocolSeekNewFormatV4 | TestSeekPost | One JSON format for every version |

## reconnect_test.go

| Text test | JSON test | Notes |
| --- | --- | --- |
| TestReconnectDisconnectMessageSentToOpponent | TestReconnectDisconnectMessageSentToOpponent | `game.player_away` |
| TestReconnectRejoinRestoresGameState | TestReconnectRejoinRestoresGameState | `session.welcome` lists the game; the client sends `game.attach` |
| TestReconnectRejoinNotifiesOpponent | TestReconnectRejoinNotifiesOpponent | `game.player_back` |
| TestReconnectDisconnectAfterGracePeriodAbandonsTournamentGame | TestReconnectDisconnectAfterGracePeriodAbandonsTournamentGame | `reconnect_ms` is 900000 |
| TestReconnectSeeksRemovedOnDisconnect | TestReconnectSeeksRemovedOnDisconnect |  |

## seek_test.go

| Text test | JSON test | Notes |
| --- | --- | --- |
| TestSeekV1Post | TestSeekPost | JSON has one seek format |
| TestSeekV1WithColor | TestSeekWithColor |  |
| TestSeekV2Post | TestSeekWithKomiAndPieces |  |
| TestSeekV2AllBoardSizes | TestSeekAllBoardSizes |  |
| TestSeekV3WithExtraTime | TestSeekWithExtraTime |  |
| TestSeekV4WithScaleIncrement | TestSeekWithScaleIncrement |  |
| TestSeekUnrated | TestSeekUnrated |  |
| TestSeekTournament | TestSeekTournament |  |
| TestSeekRemoveWithZeroSize | TestSeekCancel | `seek.cancel` |
| TestSeekReplacedByNewSeek | TestSeekSeveralPerPlayer | A JSON player can have several seeks |
| TestListSeeks | TestListSeeks |  |
| TestListSeeksEmpty | TestListSeeksEmpty |  |
| TestSeekAccept | TestSeekAccept |  |
| TestSeekAcceptRemovesAllSeeks | TestSeekAcceptRemovesAllSeeks |  |
| TestSeekAcceptInvalidID | TestSeekAcceptInvalidID |  |
| TestSeekAcceptOwnSeek | TestSeekAcceptOwnSeek | NOT_FOUND |
| TestSeekPrivateSeekOnlyOpponentCanAccept | TestSeekPrivateSeekOnlyOpponentCanAccept |  |
| TestSeekRematchCreatesSeek | TestSeekRematchCreatesSeek |  |
| TestSeekRematchBothPlayersAccepts | TestSeekRematchBothPlayersAccepts |  |

## undo_test.go

| Text test | JSON test | Notes |
| --- | --- | --- |
| TestUndoRequestSentToOpponent | TestUndoRequestSentToOpponent |  |
| TestUndoAcceptedRollsBackMove | TestUndoAcceptedRollsBackMove |  |
| TestUndoObserverAlsoNotified | TestUndoObserverAlsoNotified |  |
| TestUndoBeforeAnyMoveFails | TestUndoBeforeAnyMoveFails |  |
| TestUndoRemoveUndo | TestUndoRemoveUndo |  |
| TestUndoClearedByNewMove | TestUndoClearedByNewMove |  |

## websocket_test.go

| Text test | JSON test | Notes |
| --- | --- | --- |
| TestWSWelcomeMessage | TestConnectionWelcomeMessage | Every JSON test runs over WebSocket and telnet |
| TestWSGuestLogin | TestAuthGuestLogin | Runs over WebSocket and telnet |
| TestWSNamedLogin | TestAuthNamedLogin | Runs over WebSocket and telnet |
| TestWSPing | TestConnectionPingPostAuth | Runs over WebSocket and telnet |
| TestWSProtocolVersion | TestProtocolInitVersion | Runs over WebSocket and telnet |
| TestWSUnknownCommand | TestConnectionUnknownCommandPostAuth | Runs over WebSocket and telnet |
| TestWSSeekAndAccept | TestSeekAccept | Runs over WebSocket and telnet |
| TestWSPlaceMove | TestGamePlaceFlatFirstMove | Runs over WebSocket and telnet |
| TestWSAndTelnetInteroperate | TestWSAndTelnetInteroperate | A WebSocket and a telnet JSON player in one game |
| TestWSResign | TestGameResignWhiteLoses | Runs over WebSocket and telnet |
| TestWSShout | TestChatShoutBroadcastToAll | Runs over WebSocket and telnet |
| TestWSProtocol4GameListFormat | TestGameListShowsActiveGame | Runs over WebSocket and telnet |

## JSON only

| JSON test | What it covers |
| --- | --- |
| TestObserveOwnGameDenied | A player can't observe their own game |
| TestChatSendRefusesLineBreaks | A line break in `chat.send` can't forge a line for text clients |
| TestProtocolCommandOrder | INIT_REQUIRED, ALREADY_INITIALIZED, NOT_AUTHENTICATED, ALREADY_LOGGED_IN |
| TestCross* (cross_test.go) | Text v0 and JSON clients in one lobby, game, chat and moderation action |
| TestRESTAdmin* (rest_admin_test.go) | The REST admin endpoints that replace `admin.*` |
