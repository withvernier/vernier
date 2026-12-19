package delivery

import "testing"

func TestAcknowledgementTracksDeliveredSnapshot(t *testing.T) {
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	scope := InboxScope("demo", "reader")
	send := func(rev int64, hash string, want int) string {
		t.Helper()
		items, cursor, err := DeliverInboxEvents(scope, rev, []Notice{{Key: "task", Hash: hash, Item: object{"status": hash}}})
		if err != nil || len(items) != want {
			t.Fatalf("revision %d returned %v, %v", rev, items, err)
		}
		return cursor
	}
	first := send(1, "open", 1)
	second := send(2, "closed", 2)
	if _, err := Acknowledge(scope, first, object{}); err == nil {
		t.Fatal("accepted superseded cursor")
	}
	if got := send(2, "closed", 2); got != second {
		t.Fatal("retry changed pending cursor")
	}
	for range 2 {
		out, err := Acknowledge(scope, second, object{})
		if err != nil || out["rev"] != int64(2) {
			t.Fatalf("ack returned %v, %v", out, err)
		}
	}
	send(3, "closed", 0)
}
