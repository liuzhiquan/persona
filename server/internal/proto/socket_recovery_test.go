package proto

import "testing"

func TestSocketRecoveryCodeForEachFrameType(t *testing.T) {
	for frameType, want := range map[string]SocketRecoveryCode{
		"items": SocketItemsPageRequired, "item_delta": SocketItemsPageRequired, "delta": SocketItemsPageRequired, "revs": SocketItemsPageRequired,
		"machines": SocketSessionsPageRequired, "sessions": SocketSessionsPageRequired, "sessions_delta": SocketSessionsPageRequired,
		"sessions_list": SocketSessionsPageRequired, "session": SocketSessionsPageRequired,
		"hello": SocketHelloTooLarge, "terminal": SocketFrameUnavailable, "": SocketFrameUnavailable,
	} {
		if got := SocketRecoveryCodeFor(frameType); got != want {
			t.Errorf("%q: got %s, want %s", frameType, got, want)
		}
	}
}
