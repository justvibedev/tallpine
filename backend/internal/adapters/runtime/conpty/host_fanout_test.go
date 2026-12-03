package conpty

import (
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

// TestScrollbackReplay: seed the ring, connect a client; first frame must be
// MsgTerminalData containing the ring snapshot.
func TestScrollbackReplay(t *testing.T) {
	f := startServe(t, 100)
	defer f.cancel()

	// Seed ring directly before the client connects.
	f.ring.Append([]byte("line1\nline2\n"))
	snap := f.ring.Snapshot()

	c := newTestClient(t, f.addr)
	defer c.close()

	typ, payload := c.readFrame(t)
	if typ != MsgTerminalData {
		t.Fatalf("got type 0x%02x, want MsgTerminalData", typ)
	}
	if string(payload) != string(snap) {
		t.Fatalf("scrollback payload = %q, want %q", payload, snap)
	}
}

// TestScrollbackLiveOrdering_NoDrop is a regression test for the bug where the
// new-client handler took the ring Snapshot and registered the client in two
// separate h.mu acquisitions. A PTY chunk arriving in that gap landed in
// neither the snapshot nor that client's broadcast and was silently dropped,
// producing a hole in the middle of the client's stream.
//
// The PTY emits a long stream of numbered chunks continuously while a client
// connects. The fakePTY's WriteOutput blocks until pumpPTY consumes each chunk,
// so output is interleaved with the connect, exercising the race window. The
// guaranteed invariant is: the client's received byte stream must be a
// CONTIGUOUS suffix of the full PTY sequence, i.e. it may legitimately start
// late (the snapshot only captures whatever was written before the connect),
// but once it starts there must be NO internal gap. The old two-step code
// dropped a chunk between snapshot and registration, leaving an internal hole;
// this test detects that hole. Reliable under -race -count=20: the
// continuous-emit setup reliably lands a chunk in the race window, and it
// reliably fails against the old code.
func TestScrollbackLiveOrdering_NoDrop(t *testing.T) {
	f := startServe(t, 200)
	defer f.cancel()

	// Build the full byte sequence the PTY will ever have produced. Each chunk
	// is a complete line ("[NNNN]\n") so it lands in the ring's snapshot (the
	// ring only stores completed lines), exercising the snapshot-write path as
	// well as the live-broadcast boundary where the drop bug lived.
	const nChunks = 300
	chunk := func(i int) []byte { return []byte(fmt.Sprintf("[%04d]\n", i)) }

	// Emit continuously; each WriteOutput blocks until pumpPTY reads it.
	emitDone := make(chan struct{})
	go func() {
		defer close(emitDone)
		for i := 0; i < nChunks; i++ {
			if _, err := f.pty.WriteOutput(chunk(i)); err != nil {
				return
			}
		}
	}()

	// Connect mid-stream so the snapshot is taken while chunks are in flight.
	c := newTestClient(t, f.addr)
	defer c.close()

	// Collect frames until the client's stream contains the final chunk (the
	// last line the PTY emits), or until the overall deadline. The sentinel is
	// the last line's bytes; once we have seen it, the whole tail has arrived.
	sentinel := string(chunk(nChunks - 1))
	var got []byte
	deadline := time.After(5 * time.Second)
collect:
	for !strings.Contains(string(got), sentinel) {
		select {
		case fr, ok := <-c.frameC:
			if !ok {
				break collect
			}
			if fr.typ != MsgTerminalData {
				t.Fatalf("unexpected frame type 0x%02x", fr.typ)
			}
			got = append(got, fr.payload...)
		case <-deadline:
			break collect
		}
	}
	// Emitter must have finished (it produces the sentinel last).
	select {
	case <-emitDone:
	case <-time.After(time.Second):
		t.Fatal("emitter did not finish")
	}
	if !strings.Contains(string(got), sentinel) {
		t.Fatalf("client never received the final chunk %q; got %d bytes", sentinel, len(got))
	}

	// Parse the received bytes back into the ordered list of line indices.
	// Each line is "[NNNN]\n". The client may legitimately start late (the
	// snapshot only captures lines written before the connect). The DROP bug
	// produced a MISSING index in the middle. A line may not appear twice
	// either: record appends a chunk to the ring and queues it in one h.mu
	// hold, so a chunk is in the snapshot or broadcast after it, never both.
	// So the invariant is: the indices, in order, advance by exactly 1 each
	// step and reach the final index nChunks-1.
	lines := strings.Split(string(got), "\n")
	// Trailing "" after the final \n.
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	prev := -1
	for li, line := range lines {
		var idx int
		if _, err := fmt.Sscanf(line, "[%04d]", &idx); err != nil {
			t.Fatalf("unparseable line %d %q in client stream: %v", li, line, err)
		}
		if li == 0 {
			prev = idx
			continue
		}
		if idx == prev {
			t.Fatalf("line %d delivered twice at the snapshot/live seam", idx)
		}
		if idx != prev+1 {
			t.Fatalf("non-contiguous line indices (dropped chunk): %d followed by %d", prev, idx)
		}
		prev = idx
	}
	if prev != nChunks-1 {
		t.Fatalf("client stream did not reach the final chunk: last index %d, want %d", prev, nChunks-1)
	}
}

// TestFanOut: two clients receive the same PTY output.
func TestFanOut(t *testing.T) {
	f := startServe(t, 101)
	defer f.cancel()

	c1 := newTestClient(t, f.addr)
	defer c1.close()
	c2 := newTestClient(t, f.addr)
	defer c2.close()

	// Write PTY output after both clients have connected.
	// We need to give the server a moment to register both clients; use a
	// brief sync by sending a status req from each and waiting for responses.
	// ponytail: channel-based sync via status round-trip avoids sleeps.
	_ = c1.send(MsgStatusReq, nil)
	_ = c2.send(MsgStatusReq, nil)
	// Drain status responses.
	c1.readFrame(t)
	c2.readFrame(t)

	msg := []byte("hello from pty\n")
	if _, err := f.pty.WriteOutput(msg); err != nil {
		t.Fatalf("WriteOutput: %v", err)
	}

	// Both clients should receive a MsgTerminalData with msg.
	for _, c := range []*testClient{c1, c2} {
		typ, payload := c.readFrame(t)
		if typ != MsgTerminalData {
			t.Fatalf("got type 0x%02x, want MsgTerminalData", typ)
		}
		if string(payload) != string(msg) {
			t.Fatalf("payload = %q, want %q", payload, msg)
		}
	}
}

// TestSlowClientDoesNotBlockFanOut reproduces the macOS preview failure where
// one terminal connection stopped reading. The old host wrote to every socket
// while holding h.mu, so that one blocked Write froze status probes, attaches,
// and output for all clients; the UI stayed at a blinking empty terminal and
// timed-out probes accumulated in CLOSE_WAIT. Per-client writers must isolate
// that back-pressure and keep every fast viewer moving.
func TestSlowClientDoesNotBlockFanOut(t *testing.T) {
	slowHost, slowPeer := net.Pipe()
	fastHost, fastPeer := net.Pipe()

	h := &host{clients: make(map[net.Conn]*clientState)}
	slow := newClientState()
	fast := newClientState()
	h.clients[slowHost] = slow
	h.clients[fastHost] = fast
	go h.writeClient(slowHost, slow)
	go h.writeClient(fastHost, fast)
	t.Cleanup(func() {
		h.removeClient(slowHost, slow)
		h.removeClient(fastHost, fast)
		_ = slowPeer.Close()
		_ = fastPeer.Close()
	})

	frame, err := EncodeMessage(MsgTerminalData, []byte("still moving"))
	if err != nil {
		t.Fatalf("encode terminal data: %v", err)
	}
	broadcastDone := make(chan struct{})
	go func() {
		h.broadcast(frame)
		close(broadcastDone)
	}()

	select {
	case <-broadcastDone:
	case <-time.After(time.Second):
		t.Fatal("broadcast blocked behind a client that was not reading")
	}

	if err := fastPeer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatalf("set fast-client deadline: %v", err)
	}
	got := make([]byte, len(frame))
	if _, err := io.ReadFull(fastPeer, got); err != nil {
		t.Fatalf("fast client did not receive broadcast: %v", err)
	}
	if string(got) != string(frame) {
		t.Fatalf("fast client frame = %x, want %x", got, frame)
	}
}

// A viewer that reads slowly must still see every byte: output waits for its
// queue to drain (pausing the program) instead of dropping it and replaying a
// truncated ring on re-attach.
func TestBroadcastWaitsForASlowClientInsteadOfDroppingIt(t *testing.T) {
	hostEnd, peer := net.Pipe()
	h := &host{clients: make(map[net.Conn]*clientState), shutdownC: make(chan struct{})}
	client := newClientState()
	h.clients[hostEnd] = client
	go h.writeClient(hostEnd, client)
	t.Cleanup(func() { h.removeClient(hostEnd, client); _ = peer.Close() })

	const frames = hostClientWriteBuffer * 3
	go func() {
		for i := 0; i < frames; i++ {
			frame, _ := EncodeMessage(MsgTerminalData, []byte(fmt.Sprintf("%06d", i)))
			h.broadcast(frame)
		}
	}()

	var got []string
	parser := NewMessageParser(func(_ byte, payload []byte) { got = append(got, string(payload)) })
	buf := make([]byte, 512)
	_ = peer.SetReadDeadline(time.Now().Add(10 * time.Second))
	for len(got) < frames {
		n, err := peer.Read(buf)
		if err != nil {
			t.Fatalf("slow client lost its connection after %d of %d frames: %v", len(got), frames, err)
		}
		parser.Feed(buf[:n])
		time.Sleep(time.Millisecond) // a viewer slower than the producer
	}
	for i, payload := range got {
		if want := fmt.Sprintf("%06d", i); payload != want {
			t.Fatalf("frame %d = %q, want %q (out of order or lost)", i, payload, want)
		}
	}
	h.mu.Lock()
	_, stillAttached := h.clients[hostEnd]
	h.mu.Unlock()
	if !stillAttached {
		t.Fatal("slow client was dropped")
	}
}

// A viewer that stops reading must not hold the PTY: after slowClientGrace it is
// dropped and output keeps flowing to the others.
func TestBroadcastDropsAClientThatStopsReading(t *testing.T) {
	defer func(grace time.Duration) { slowClientGrace = grace }(slowClientGrace)
	slowClientGrace = 100 * time.Millisecond

	stalledHost, stalledPeer := net.Pipe()
	fastHost, fastPeer := net.Pipe()
	h := &host{clients: make(map[net.Conn]*clientState), shutdownC: make(chan struct{})}
	stalled, fast := newClientState(), newClientState()
	h.clients[stalledHost], h.clients[fastHost] = stalled, fast
	go h.writeClient(stalledHost, stalled)
	go h.writeClient(fastHost, fast)
	t.Cleanup(func() {
		h.removeClient(stalledHost, stalled)
		h.removeClient(fastHost, fast)
		_ = stalledPeer.Close()
		_ = fastPeer.Close()
	})
	go func() { _, _ = io.Copy(io.Discard, fastPeer) }()

	// The stalled writer can hold a full batch in flight plus a full queue
	// (2x the buffer), so send more than that to guarantee the queue fills.
	done := make(chan struct{})
	go func() {
		// writeClient batches up to one queue's worth of frames before it
		// blocks on the stalled socket. Send one additional queue length so the
		// broadcast path must observe a full queue and apply slowClientGrace.
		for i := 0; i < hostClientWriteBuffer*3; i++ {
			frame, _ := EncodeMessage(MsgTerminalData, []byte("x"))
			h.broadcast(frame)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("output stayed blocked behind a viewer that stopped reading")
	}
	h.mu.Lock()
	_, stalledAttached := h.clients[stalledHost]
	_, fastAttached := h.clients[fastHost]
	h.mu.Unlock()
	if stalledAttached || !fastAttached {
		t.Fatalf("attached after stall: stalled=%v fast=%v; want only the stalled viewer dropped", stalledAttached, fastAttached)
	}
}
