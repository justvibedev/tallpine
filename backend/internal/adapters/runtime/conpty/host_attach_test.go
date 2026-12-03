package conpty

import (
	"bytes"
	"fmt"
	"net"
	"testing"
	"time"
)

// TestLateAttachReceivesNegotiatedModes is the #5039 regression: a full-screen
// program prints its alternate-screen / mouse / bracketed-paste handshake once,
// then produces more than MaxOutputLines lines, so the ring no longer holds the
// handshake by the time a client attaches. The client (the phone, or a desktop
// pane after a relaunch) must still be told the modes, ahead of the replay,
// or it renders the replay in its normal buffer with mouse reporting off and
// its scrolling never reaches the program.
func TestLateAttachReceivesNegotiatedModes(t *testing.T) {
	f := startServe(t, 300)
	defer f.cancel()

	handshake := "\x1b[?2004h\x1b[?1049h\x1b[?25l\x1b[?1003h\x1b[?1006h"
	if _, err := f.pty.WriteOutput([]byte(handshake + "welcome\n")); err != nil {
		t.Fatalf("write handshake: %v", err)
	}
	// Overflow the ring by a wide margin, in PTY-sized chunks, the way a TUI
	// repainting on every keystroke does.
	var frame bytes.Buffer
	for i := 0; i < 50; i++ {
		fmt.Fprintf(&frame, "\x1b[2K\x1b[1Aframe line %d\n", i)
	}
	for i := 0; i < 2*MaxOutputLines/50+2; i++ {
		if _, err := f.pty.WriteOutput(frame.Bytes()); err != nil {
			t.Fatalf("write frame %d: %v", i, err)
		}
	}
	// Wait until pumpPTY has consumed everything: the ring is full and the
	// handshake has scrolled out of it.
	deadline := time.Now().Add(2 * time.Second)
	for {
		snap := f.ring.Replay()
		if bytes.Count(snap, []byte("\n")) == MaxOutputLines && !bytes.Contains(snap, []byte("\x1b[?1049h")) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("ring never overflowed: %d lines, handshake present=%v",
				bytes.Count(snap, []byte("\n")), bytes.Contains(snap, []byte("\x1b[?1049h")))
		}
		time.Sleep(10 * time.Millisecond)
	}

	c := newTestClient(t, f.addr)
	defer c.close()

	typ, payload := c.readFrame(t)
	if typ != MsgTerminalData {
		t.Fatalf("got type 0x%02x, want MsgTerminalData", typ)
	}
	// Alternate buffer first, then by mode number: hidden cursor, mouse
	// protocol and encoding, bracketed paste; then the replay exactly as the
	// ring holds it.
	wantPrefix := "\x1b[?1049h\x1b[?25l\x1b[?1003h\x1b[?1006h\x1b[?2004h"
	if !bytes.HasPrefix(payload, []byte(wantPrefix)) {
		t.Fatalf("first frame does not start with the negotiated modes:\n got %q\nwant prefix %q", payload[:min(len(payload), 60)], wantPrefix)
	}
	if rest := payload[len(wantPrefix):]; !bytes.Equal(rest, f.ring.Replay()) {
		t.Fatalf("bytes after the mode prefix are not the ring replay (len %d vs %d)", len(rest), len(f.ring.Replay()))
	}
}

// TestAttachAfterProgramLeftAltScreen: once the program has restored the
// normal buffer and turned reporting off, a late attacher gets the replay
// alone, so a finished TUI does not pull a new client into an empty alternate
// screen.
func TestAttachAfterProgramLeftAltScreen(t *testing.T) {
	f := startServe(t, 301)
	defer f.cancel()

	out := "\x1b[?1049h\x1b[?1003h\x1b[?1006h" + "tui frame\n" + "\x1b[?1003l\x1b[?1006l\x1b[?1049l" + "$ back at the prompt\n"
	if _, err := f.pty.WriteOutput([]byte(out)); err != nil {
		t.Fatalf("write: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for bytes.Count(f.ring.Replay(), []byte("\n")) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("pump did not consume the output")
		}
		time.Sleep(10 * time.Millisecond)
	}

	c := newTestClient(t, f.addr)
	defer c.close()
	typ, payload := c.readFrame(t)
	if typ != MsgTerminalData {
		t.Fatalf("got type 0x%02x, want MsgTerminalData", typ)
	}
	if !bytes.Equal(payload, f.ring.Replay()) {
		t.Fatalf("payload = %q, want the bare ring replay %q", payload, f.ring.Replay())
	}
}

// TestEarlyAttachGetsTheBareReplay: while the ring still holds the program's
// own handshake, the attacher receives the ring alone, so what scrolled by
// before the program switched buffers stays in the client's normal buffer.
func TestEarlyAttachGetsTheBareReplay(t *testing.T) {
	f := startServe(t, 302)
	defer f.cancel()

	out := "$ htop\n\x1b[?1049h\x1b[?1003h\x1b[?1006h\x1b[?2004h\x1b[?25l" + "tui frame\n"
	if _, err := f.pty.WriteOutput([]byte(out)); err != nil {
		t.Fatalf("write: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for bytes.Count(f.ring.Replay(), []byte("\n")) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("pump did not consume the output")
		}
		time.Sleep(10 * time.Millisecond)
	}

	c := newTestClient(t, f.addr)
	defer c.close()
	typ, payload := c.readFrame(t)
	if typ != MsgTerminalData {
		t.Fatalf("got type 0x%02x, want MsgTerminalData", typ)
	}
	if !bytes.Equal(payload, f.ring.Replay()) {
		t.Fatalf("payload = %q, want the bare ring replay %q", payload, f.ring.Replay())
	}
}

// waitRecorded returns once the ring ends with out, checked under h.mu. record
// holds h.mu from the ring append until the chunk is queued, so by then the
// mode tracker has seen out too, and the pump takes h.mu again only for new
// output.
func waitRecorded(t *testing.T, f *serveFixture, out []byte) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		f.host.mu.Lock()
		done := bytes.HasSuffix(f.ring.Replay(), out)
		f.host.mu.Unlock()
		if done {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("host did not record %q", out)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestOutputWaitsForAnAttachInProgress replays the interleaving from the #5445
// review: an attach takes its ring snapshot, the program then switches to the
// alternate screen, and only after that does the attach restore modes. The
// output has to wait until the attach lets go of h.mu. Recorded straight away,
// the switch reaches the mode tracker but not the snapshot, so Restore prefixes
// ?1049h and the shell lines in the snapshot are painted into the alternate
// buffer.
//
// The test holds h.mu itself, standing in for handleConn between its snapshot
// and its Restore, so the pump's write lands inside that window on every run.
// A real attach parked there (on the tracker's lock) would make an unlocked
// pump wait on that same lock, leaving the order to the scheduler.
// TestOutputDuringAttachIsDeliveredOnce drives a real attach.
func TestOutputWaitsForAnAttachInProgress(t *testing.T) {
	f := startServe(t, 303)
	defer f.cancel()

	shell := []byte("$ ls\nnotes.txt\n$ qwen\n")
	if _, err := f.pty.WriteOutput(shell); err != nil {
		t.Fatalf("write shell output: %v", err)
	}
	waitRecorded(t, f, shell)

	tui := []byte("\x1b[?1049h\x1b[?1003h\x1b[?1006h\x1b[H\x1b[2J> ")
	read := make(chan struct{})
	f.host.mu.Lock()
	snap := f.ring.Replay()
	go func() {
		_, _ = f.pty.WriteOutput(tui) // returns once the pump has read the chunk
		close(read)
	}()
	pumpRead := false
	select {
	case <-read:
		pumpRead = true
		// Long enough for a pump that records without h.mu to get the chunk
		// into the ring and the tracker. A pump that waits for h.mu cannot,
		// however long this is, so the wait cannot make the test flaky.
		time.Sleep(100 * time.Millisecond)
	case <-time.After(2 * time.Second):
	}
	prefix := f.host.modes.Restore(snap)
	ringMoved := !bytes.Equal(f.ring.Replay(), snap)
	f.host.mu.Unlock()

	if !pumpRead {
		t.Fatal("pump did not read the program's output")
	}
	if len(prefix) > 0 {
		t.Fatalf("Restore prefixed %q onto a snapshot taken before the program started", prefix)
	}
	if ringMoved {
		t.Fatal("the ring took PTY output while an attach held h.mu")
	}

	// Once the attach lets go, the chunk is recorded, and its modes with it.
	waitRecorded(t, f, tui)
	if got, want := f.host.modes.Restore(shell), "\x1b[?1049h\x1b[?1003h\x1b[?1006h"; string(got) != want {
		t.Fatalf("modes after the chunk = %q, want %q", got, want)
	}
}

// TestOutputDuringAttachIsDeliveredOnce: a real attach and PTY output both wait
// for h.mu (held here, as a status probe or another attach would), the attach
// first. Whichever gets the lock first, the new client must receive every
// byte exactly once: in its snapshot or live after it. Appended to the ring
// before the snapshot but queued after registration, the output would arrive
// twice.
func TestOutputDuringAttachIsDeliveredOnce(t *testing.T) {
	f := startServe(t, 304)
	defer f.cancel()

	shell := []byte("$ ls\nnotes.txt\n")
	if _, err := f.pty.WriteOutput(shell); err != nil {
		t.Fatalf("write shell output: %v", err)
	}
	waitRecorded(t, f, shell)

	f.host.mu.Lock()
	locked := true
	defer func() {
		if locked {
			f.host.mu.Unlock()
		}
	}()
	c := newTestClient(t, f.addr)
	defer c.close()
	time.Sleep(50 * time.Millisecond) // let the attach queue on h.mu first

	more := []byte("$ make\nok\n")
	read := make(chan struct{})
	go func() {
		_, _ = f.pty.WriteOutput(more) // returns once the pump has read the chunk
		close(read)
	}()
	select {
	case <-read:
	case <-time.After(2 * time.Second):
		t.Fatal("pump did not read the output")
	}
	time.Sleep(50 * time.Millisecond) // time for a pump that appends without h.mu
	f.host.mu.Unlock()
	locked = false

	want := append(append([]byte{}, shell...), more...)
	var got []byte
	for len(got) < len(want) {
		typ, payload := c.readFrame(t)
		if typ != MsgTerminalData {
			t.Fatalf("got type 0x%02x, want MsgTerminalData", typ)
		}
		got = append(got, payload...)
	}
	// A duplicate would follow straight after; give it the chance to show.
	select {
	case fr, ok := <-c.frameC:
		if ok {
			got = append(got, fr.payload...)
		}
	case <-time.After(200 * time.Millisecond):
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("client received %q, want %q exactly once", got, want)
	}
}

// TestOutputHeldForASlowViewerReachesANewAttachOnce: output waits for a viewer
// whose queue is full (see broadcast). A client that attaches during that wait
// must get the waiting chunk exactly once, live, and a snapshot whose restored
// modes do not include it. Recorded into the ring and the tracker before the
// wait, the chunk would reach the new client twice: in its snapshot, and again
// once the wait ends.
func TestOutputHeldForASlowViewerReachesANewAttachOnce(t *testing.T) {
	f := startServe(t, 305)
	defer f.cancel()

	// A viewer that never reads: its writer blocks on the pipe and its queue
	// fills as output is recorded.
	stalledHost, stalledPeer := net.Pipe()
	stalled := newClientState()
	f.host.mu.Lock()
	f.host.clients[stalledHost] = stalled
	f.host.mu.Unlock()
	go f.host.writeClient(stalledHost, stalled)
	defer func() { _ = stalledPeer.Close() }()

	full := func() bool {
		f.host.mu.Lock()
		defer f.host.mu.Unlock()
		return !stalled.hasRoom()
	}
	for i := 0; !full(); i++ {
		if i > hostClientWriteBuffer*2 {
			t.Fatal("the stalled viewer's queue never filled")
		}
		line := []byte(fmt.Sprintf("fill %04d\n", i))
		if _, err := f.pty.WriteOutput(line); err != nil {
			t.Fatalf("write fill: %v", err)
		}
		waitRecorded(t, f, line)
	}

	held := []byte("\x1b[?1049h\x1b[?1006hheld\n")
	if _, err := f.pty.WriteOutput(held); err != nil { // returns once the pump has read it
		t.Fatalf("write held chunk: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	f.host.mu.Lock()
	recorded := bytes.Contains(f.ring.Replay(), held)
	f.host.mu.Unlock()
	if recorded {
		t.Fatal("the chunk was recorded while a viewer's queue was full")
	}

	c := newTestClient(t, f.addr)
	defer c.close()
	typ, snap := c.readFrame(t)
	if typ != MsgTerminalData {
		t.Fatalf("first frame type 0x%02x, want the snapshot", typ)
	}
	if bytes.Contains(snap, []byte("\x1b[?1049h")) || bytes.Contains(snap, []byte("held")) {
		t.Fatalf("snapshot taken during the wait carries the held chunk or its modes: %q", snap[:min(len(snap), 80)])
	}

	_ = stalledPeer.Close() // the stalled viewer goes away; output resumes

	var live []byte
	for len(live) < len(held) {
		typ, payload := c.readFrame(t)
		if typ != MsgTerminalData {
			t.Fatalf("got type 0x%02x, want MsgTerminalData", typ)
		}
		live = append(live, payload...)
	}
	select {
	case fr, ok := <-c.frameC:
		if ok {
			live = append(live, fr.payload...)
		}
	case <-time.After(200 * time.Millisecond):
	}
	if !bytes.Equal(live, held) {
		t.Fatalf("new client received %q live, want %q exactly once", live, held)
	}
}
