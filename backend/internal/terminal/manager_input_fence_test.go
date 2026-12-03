package terminal

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestServeRejectsTerminalInputWhileSessionGateIsClosed(t *testing.T) {
	pty := newFakePTY()
	src := &fakeSource{alive: true, spawner: &fakeSpawner{ptys: []*fakePTY{pty}}}
	mgr := NewManager(src, nil, testLogger(), WithHeartbeat(0))
	mgr.SetSessionInputLease(fixedSessionInputLease(false))
	defer mgr.Close()

	conn := newFakeConn()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go mgr.Serve(ctx, conn)

	conn.in <- clientMsg{Ch: chTerminal, ID: "worker-1", Type: msgOpen}
	recv(t, conn, chTerminal, msgOpened, time.Second)
	conn.in <- clientMsg{Ch: chTerminal, ID: "worker-1", Type: msgData, Data: base64.StdEncoding.EncodeToString([]byte("unsafe\n"))}
	errFrame := recv(t, conn, chTerminal, msgError, time.Second)
	if errFrame.ID != "worker-1" || errFrame.Error == "" {
		t.Fatalf("error frame = %#v", errFrame)
	}
	time.Sleep(20 * time.Millisecond)
	if got := string(pty.writtenBytes()); got != "" {
		t.Fatalf("blocked input reached PTY: %q", got)
	}
}

func TestServeHoldsSessionInputLeaseThroughPTYWrite(t *testing.T) {
	pty := newFakePTY()
	pty.writeStarted = make(chan struct{}, 1)
	pty.writeUnblock = make(chan struct{})
	src := &fakeSource{alive: true, spawner: &fakeSpawner{ptys: []*fakePTY{pty}}}
	mgr := NewManager(src, nil, testLogger(), WithHeartbeat(0))
	lease := &observedTerminalInputLease{acquired: make(chan struct{}), released: make(chan struct{})}
	mgr.SetSessionInputLease(lease)
	defer mgr.Close()

	conn := newFakeConn()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go mgr.Serve(ctx, conn)

	conn.in <- clientMsg{Ch: chTerminal, ID: "worker-1", Type: msgOpen}
	recv(t, conn, chTerminal, msgOpened, time.Second)
	conn.in <- clientMsg{Ch: chTerminal, ID: "worker-1", Type: msgData, Data: base64.StdEncoding.EncodeToString([]byte("status\n"))}

	select {
	case <-lease.acquired:
	case <-time.After(time.Second):
		t.Fatal("input lease was not acquired")
	}
	select {
	case <-pty.writeStarted:
	case <-time.After(time.Second):
		t.Fatal("PTY write did not start")
	}
	select {
	case <-lease.released:
		t.Fatal("input lease released before PTY write returned")
	default:
	}
	close(pty.writeUnblock)
	select {
	case <-lease.released:
	case <-time.After(time.Second):
		t.Fatal("input lease was not released after PTY write")
	}
	eventually(t, time.Second, func() bool { return string(pty.writtenBytes()) == "status\n" })
}

func TestServeBuffersInputUntilAttachReady(t *testing.T) {
	pty := newFakePTY()
	spawnStarted := make(chan struct{})
	releaseSpawn := make(chan struct{})
	src := &fakeSource{alive: true, attachFn: func(context.Context, uint16, uint16) (ports.Stream, error) {
		close(spawnStarted)
		<-releaseSpawn
		return pty, nil
	}}
	mgr := NewManager(src, nil, testLogger(), WithHeartbeat(0))
	lease := &observedTerminalInputLease{acquired: make(chan struct{}), released: make(chan struct{})}
	mgr.SetSessionInputLease(lease)
	defer mgr.Close()

	conn := newFakeConn()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go mgr.Serve(ctx, conn)

	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgOpen}
	select {
	case <-spawnStarted:
	case <-time.After(time.Second):
		t.Fatal("spawn was not reached")
	}
	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgData, Data: base64.StdEncoding.EncodeToString([]byte("status\n"))}
	select {
	case <-lease.acquired:
	case <-time.After(time.Second):
		t.Fatal("buffered input did not acquire a lease")
	}
	select {
	case <-lease.released:
		t.Fatal("buffered input released its lease before the pending PTY write")
	default:
	}
	close(releaseSpawn)

	recv(t, conn, chTerminal, msgOpened, time.Second)
	eventually(t, time.Second, func() bool { return string(pty.writtenBytes()) == "status\n" })
	select {
	case <-lease.released:
	case <-time.After(time.Second):
		t.Fatal("buffered input lease was not released after PTY write")
	}
}

func TestBeginInputDrainBlocksMuxWritesUntilReleased(t *testing.T) {
	pty := newFakePTY()
	mgr := NewManager(&fakeSource{alive: true, spawner: &fakeSpawner{ptys: []*fakePTY{pty}}}, nil, testLogger(), WithHeartbeat(0))
	defer mgr.Close()

	conn := newFakeConn()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go mgr.Serve(ctx, conn)

	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgOpen}
	recv(t, conn, chTerminal, msgOpened, time.Second)
	_, release := mgr.BeginInputDrain("t1")
	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgData, Data: base64.StdEncoding.EncodeToString([]byte("lost work\n"))}
	// The pong proves the sequential read loop has already handled the data frame.
	conn.in <- clientMsg{Ch: chSystem, Type: msgPing}
	recv(t, conn, chSystem, msgPong, time.Second)
	if got := string(pty.writtenBytes()); got != "" {
		t.Fatalf("blocked terminal wrote %q", got)
	}

	release()
	release() // release is safe under duplicate cleanup paths.
	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgData, Data: base64.StdEncoding.EncodeToString([]byte("allowed\n"))}
	eventually(t, time.Second, func() bool { return string(pty.writtenBytes()) == "allowed\n" })
}

func TestHoldInputFencesInputBufferedDuringAttach(t *testing.T) {
	// A keystroke typed while the attach is still in flight is buffered and
	// replayed by setPTY. That replay is a pane write like any other: it must
	// wait for a held fence, or a draft lands after the guard's final empty-frame
	// proof and concatenates with Tallpine's paste (#5711).
	pty := newFakePTY()
	attached := make(chan struct{})
	src := &fakeSource{alive: true, attachFn: func(ctx context.Context, _, _ uint16) (ports.Stream, error) {
		select {
		case <-attached:
			return pty, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}
	mgr := NewManager(src, nil, testLogger(), WithHeartbeat(0))
	defer mgr.Close()

	conn := newFakeConn()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go mgr.Serve(ctx, conn)

	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgOpen}
	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgData, Data: base64.StdEncoding.EncodeToString([]byte("draft"))}
	eventually(t, time.Second, func() bool { return !mgr.LastInputAt("t1").IsZero() })

	lastInputAt, release := mgr.HoldInput("t1")
	defer release()
	if lastInputAt.IsZero() {
		t.Fatal("HoldInput did not report the buffered keystroke")
	}
	close(attached)
	recv(t, conn, chTerminal, msgOpened, time.Second)
	time.Sleep(100 * time.Millisecond)
	if got := string(pty.writtenBytes()); got != "" {
		t.Fatalf("buffered input reached the pane while the fence was held: %q", got)
	}

	release()
	eventually(t, time.Second, func() bool { return string(pty.writtenBytes()) == "draft" })
}

func TestBufferedInputReplayUpdatesLastInputAt(t *testing.T) {
	for _, tc := range []struct {
		name  string
		data  string
		typed bool
	}{
		{name: "human draft", data: "human draft", typed: true},
		{name: "terminal report", data: "\x1b[I"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pty := newFakePTY()
			attached := make(chan struct{})
			src := &fakeSource{alive: true, attachFn: func(ctx context.Context, _, _ uint16) (ports.Stream, error) {
				select {
				case <-attached:
					return pty, nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}}
			mgr := NewManager(src, nil, testLogger(), WithHeartbeat(0))
			defer mgr.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c := &connState{mgr: mgr, conn: newFakeConn(), ctx: ctx, cancel: cancel, out: newOutQueue(), terms: map[string]*attachment{}, writers: map[string]*inputWriter{}}
			defer c.cleanup()
			c.openTerminal("t1", 24, 80, "")
			mgr.writeInput("t1", c.lookup("t1"), []byte(tc.data), func() {})
			replayedAt := time.Now()
			close(attached)
			eventually(t, time.Second, func() bool { return string(pty.writtenBytes()) == tc.data })
			lastInputAt, release := mgr.HoldInput("t1")
			defer release()
			if tc.typed && lastInputAt.Before(replayedAt) {
				t.Fatalf("last input at %v predates replay at %v; freshly replayed typing must get a new settle window", lastInputAt, replayedAt)
			}
			if !tc.typed && !lastInputAt.IsZero() {
				t.Fatalf("terminal report changed human input timestamp to %v", lastInputAt)
			}
		})
	}
}

func TestHeldFenceDoesNotStallTheConnectionsOtherTerminals(t *testing.T) {
	// HoldInput fences Tallpine's composer check and write against human keystrokes
	// without dropping them (unlike BeginInputDrain): t1's keys wait on its fence
	// and land in order on release (#5711). The desktop app multiplexes every
	// terminal over one connection, so the wait must not stall the connection's
	// read loop: typing in t2, and pings, keep flowing.
	p1, p2 := newFakePTY(), newFakePTY()
	mgr := NewManager(&fakeSource{alive: true, spawner: &fakeSpawner{ptys: []*fakePTY{p1, p2}}}, nil, testLogger(), WithHeartbeat(0))
	defer mgr.Close()

	conn := newFakeConn()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go mgr.Serve(ctx, conn)

	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgOpen}
	recv(t, conn, chTerminal, msgOpened, time.Second)
	conn.in <- clientMsg{Ch: chTerminal, ID: "t2", Type: msgOpen}
	recv(t, conn, chTerminal, msgOpened, time.Second)

	_, release := mgr.HoldInput("t1")
	defer release()
	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgData, Data: base64.StdEncoding.EncodeToString([]byte("he"))}
	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgData, Data: base64.StdEncoding.EncodeToString([]byte("ld"))}
	conn.in <- clientMsg{Ch: chTerminal, ID: "t2", Type: msgData, Data: base64.StdEncoding.EncodeToString([]byte("typed"))}
	eventually(t, time.Second, func() bool { return string(p2.writtenBytes()) == "typed" })
	conn.in <- clientMsg{Ch: chSystem, Type: msgPing}
	recv(t, conn, chSystem, msgPong, time.Second)
	if got := string(p1.writtenBytes()); got != "" {
		t.Fatalf("t1's keystrokes passed its held fence: %q", got)
	}
	release()
	release() // idempotent
	eventually(t, time.Second, func() bool { return string(p1.writtenBytes()) == "held" })
}

func TestClosingATerminalStillWritesKeysQueuedBehindItsFence(t *testing.T) {
	// The client may switch away (close) right after typing. Keys it sent first
	// still reach the pane once the fence releases, as they did when writes were
	// synchronous.
	pty := newFakePTY()
	mgr := NewManager(&fakeSource{alive: true, spawner: &fakeSpawner{ptys: []*fakePTY{pty}}}, nil, testLogger(), WithHeartbeat(0))
	defer mgr.Close()

	conn := newFakeConn()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go mgr.Serve(ctx, conn)

	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgOpen}
	recv(t, conn, chTerminal, msgOpened, time.Second)

	_, release := mgr.HoldInput("t1")
	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgData, Data: base64.StdEncoding.EncodeToString([]byte("ls\r"))}
	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgClose}
	conn.in <- clientMsg{Ch: chSystem, Type: msgPing}
	recv(t, conn, chSystem, msgPong, time.Second)
	release()
	eventually(t, time.Second, func() bool { return string(pty.writtenBytes()) == "ls\r" })
}

func TestClosedTerminalsDoNotKeepInputWriters(t *testing.T) {
	// One long-lived desktop connection opens and closes many terminals. Each
	// terminal's writer must be retired once it is closed and drained, not kept
	// until the connection ends.
	const terminals = 20
	ptys := make([]*fakePTY, terminals)
	for i := range ptys {
		ptys[i] = newFakePTY()
	}
	mgr := NewManager(&fakeSource{alive: true, spawner: &fakeSpawner{ptys: ptys}}, nil, testLogger(), WithHeartbeat(0))
	defer mgr.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Drive the connection's read-loop handlers directly so the test can see
	// its writers.
	c := &connState{mgr: mgr, conn: newFakeConn(), ctx: ctx, cancel: cancel, out: newOutQueue(), terms: map[string]*attachment{}, writers: map[string]*inputWriter{}}
	defer c.cleanup()

	for i := range terminals {
		id := fmt.Sprintf("t%d", i)
		c.handle(clientMsg{Ch: chTerminal, ID: id, Type: msgOpen})
		c.handle(clientMsg{Ch: chTerminal, ID: id, Type: msgData, Data: base64.StdEncoding.EncodeToString([]byte("x"))})
		eventually(t, time.Second, func() bool { return string(ptys[i].writtenBytes()) == "x" })
		c.handle(clientMsg{Ch: chTerminal, ID: id, Type: msgClose})
	}
	eventually(t, time.Second, func() bool {
		c.closeTerminal("none") // any close sweeps writers that finished draining
		return len(c.writers) == 0
	})
}

func TestReopenedTerminalsWriterWaitsForTheRetiredOne(t *testing.T) {
	// After a close and reopen, keys the retired writer still holds (behind a
	// fence or a slow write) must reach the pane before keys typed after the
	// reopen, so the new writer starts only once the old one has drained.
	pty := newFakePTY()
	mgr := NewManager(&fakeSource{alive: true, spawner: &fakeSpawner{ptys: []*fakePTY{pty}}}, nil, testLogger(), WithHeartbeat(0))
	defer mgr.Close()
	conn := newFakeConn()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go mgr.Serve(ctx, conn)
	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgOpen}
	recv(t, conn, chTerminal, msgOpened, time.Second)
	var a *attachment
	eventually(t, time.Second, func() bool {
		mgr.mu.Lock()
		defer mgr.mu.Unlock()
		for att := range mgr.attachments {
			a = att
		}
		return a != nil
	})

	retired := &inputWriter{queue: make(chan queuedInput), done: make(chan struct{}), retired: true}
	next := &inputWriter{queue: make(chan queuedInput, 1), done: make(chan struct{})}
	go next.run(mgr, "t1", retired)
	next.queue <- queuedInput{a: a, raw: []byte("after"), release: func() {}}
	time.Sleep(50 * time.Millisecond)
	if got := string(pty.writtenBytes()); got != "" {
		t.Fatalf("new writer wrote %q while the retired one was still draining", got)
	}
	close(retired.done)
	eventually(t, time.Second, func() bool { return string(pty.writtenBytes()) == "after" })
	close(next.queue)
	<-next.done
}

func TestKeystrokeReceivedDuringADrainIsDroppedEvenIfWrittenLater(t *testing.T) {
	// A drain refuses input received while it is held. A keystroke that also
	// waits on a held fence must not slip through once the drain has ended.
	pty := newFakePTY()
	mgr := NewManager(&fakeSource{alive: true, spawner: &fakeSpawner{ptys: []*fakePTY{pty}}}, nil, testLogger(), WithHeartbeat(0))
	defer mgr.Close()

	conn := newFakeConn()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go mgr.Serve(ctx, conn)

	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgOpen}
	recv(t, conn, chTerminal, msgOpened, time.Second)

	_, releaseHold := mgr.HoldInput("t1")
	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgData, Data: base64.StdEncoding.EncodeToString([]byte("queued\n"))}
	conn.in <- clientMsg{Ch: chSystem, Type: msgPing}
	recv(t, conn, chSystem, msgPong, time.Second)
	drained := make(chan func())
	go func() {
		_, release := mgr.BeginInputDrain("t1")
		drained <- release
	}()
	// The drain waits on the held fence; the next keystroke arrives meanwhile.
	time.Sleep(20 * time.Millisecond)
	releaseHold()
	releaseDrain := <-drained
	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgData, Data: base64.StdEncoding.EncodeToString([]byte("during\n"))}
	conn.in <- clientMsg{Ch: chSystem, Type: msgPing}
	recv(t, conn, chSystem, msgPong, time.Second)
	releaseDrain()
	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgData, Data: base64.StdEncoding.EncodeToString([]byte("after\n"))}
	eventually(t, time.Second, func() bool { return strings.HasSuffix(string(pty.writtenBytes()), "after\n") })
	if got := string(pty.writtenBytes()); strings.Contains(got, "during") {
		t.Fatalf("a keystroke received during the drain reached the pane: %q", got)
	}
}

func TestBeginInputDrainReturnsTheLastAcceptedWriteBarrier(t *testing.T) {
	pty := newFakePTY()
	mgr := NewManager(&fakeSource{alive: true, spawner: &fakeSpawner{ptys: []*fakePTY{pty}}}, nil, testLogger(), WithHeartbeat(0))
	defer mgr.Close()

	conn := newFakeConn()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go mgr.Serve(ctx, conn)

	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgOpen}
	recv(t, conn, chTerminal, msgOpened, time.Second)
	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgData, Data: base64.StdEncoding.EncodeToString([]byte("before\n"))}
	eventually(t, time.Second, func() bool { return string(pty.writtenBytes()) == "before\n" })

	first, release := mgr.BeginInputDrain("t1")
	if first.IsZero() {
		t.Fatal("accepted input did not produce a drain barrier")
	}
	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgData, Data: base64.StdEncoding.EncodeToString([]byte("blocked\n"))}
	conn.in <- clientMsg{Ch: chSystem, Type: msgPing}
	recv(t, conn, chSystem, msgPong, time.Second)
	release()

	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgData, Data: base64.StdEncoding.EncodeToString([]byte("after\n"))}
	eventually(t, time.Second, func() bool { return string(pty.writtenBytes()) == "before\nafter\n" })
	second, releaseSecond := mgr.BeginInputDrain("t1")
	defer releaseSecond()
	if !second.After(first) {
		t.Fatalf("second barrier = %s, want after first %s", second, first)
	}
}

func TestLastInputAtReadsWithoutBlockingInput(t *testing.T) {
	pty := newFakePTY()
	mgr := NewManager(&fakeSource{alive: true, spawner: &fakeSpawner{ptys: []*fakePTY{pty}}}, nil, testLogger(), WithHeartbeat(0))
	defer mgr.Close()

	conn := newFakeConn()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go mgr.Serve(ctx, conn)

	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgOpen}
	recv(t, conn, chTerminal, msgOpened, time.Second)
	if got := mgr.LastInputAt("t1"); !got.IsZero() {
		t.Fatalf("LastInputAt before any input = %s, want zero", got)
	}
	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgData, Data: base64.StdEncoding.EncodeToString([]byte("first\n"))}
	eventually(t, time.Second, func() bool { return string(pty.writtenBytes()) == "first\n" })

	first := mgr.LastInputAt("t1")
	if first.IsZero() {
		t.Fatal("accepted input was not recorded")
	}
	// Reading must not close input: the next keystroke is still written.
	conn.in <- clientMsg{Ch: chTerminal, ID: "t1", Type: msgData, Data: base64.StdEncoding.EncodeToString([]byte("second\n"))}
	eventually(t, time.Second, func() bool { return string(pty.writtenBytes()) == "first\nsecond\n" })
	if !mgr.LastInputAt("t1").After(first) {
		t.Fatal("LastInputAt did not advance with the next accepted keystroke")
	}
}
