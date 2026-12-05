package main

import (
	"net"
	"testing"
	"time"
)

func TestMapEnter(t *testing.T) {
	cs, c, aid := loginAndEnter(t)
	c.Write(makeChar("Hero", 0))
	cid := le.Uint32(read(t, c, 177)[2:])
	c.Write([]byte{0x66, 0x00, 0})
	read(t, c, 156)
	cs.mu.Lock()
	auth := cs.mapAuth[aid]
	cs.mu.Unlock()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go NewMapServer(cs).Serve(l)

	enter := make([]byte, 23)
	le.PutUint16(enter, 0x436)
	le.PutUint32(enter[2:], aid)
	le.PutUint32(enter[6:], cid)
	le.PutUint32(enter[10:], auth.LoginID1)
	enter[22] = auth.Sex
	m := roundTrip(t, l.Addr().String(), enter)
	if b := read(t, m, 6); le.Uint16(b) != 0x283 || le.Uint32(b[2:]) != aid {
		t.Fatalf("aid: % x", b)
	}
	b := read(t, m, 13)
	if le.Uint16(b) != 0x2eb {
		t.Fatalf("accept: % x", b)
	}
	if got := encodePosDir(startPointHuman.X, startPointHuman.Y, 4); string(b[6:9]) != string(got) {
		t.Fatalf("pos % x want % x", b[6:9], got)
	}
	m.Write([]byte{0x7d, 0x00, 0x60, 0x03, 1, 2, 3, 4}) // loaded + ping
	if b := read(t, m, 6); le.Uint16(b) != 0x7f {
		t.Fatalf("time: % x", b)
	}

	walk := []byte{0x5f, 0x03, 0, 0, 0}
	copy(walk[2:], encodePosDir(20, 30, 0))
	m.Write(walk)
	if b := read(t, m, 12); le.Uint16(b) != 0x87 || string(b[6:]) != string(encodeMove(18, 26, 20, 30)) {
		t.Fatalf("move: % x", b)
	}

	// auth is single-use
	m2 := roundTrip(t, l.Addr().String(), enter)
	if b := read(t, m2, 3); le.Uint16(b) != 0x74 {
		t.Fatalf("reuse: % x", b)
	}
}

func TestEncodePosDir(t *testing.T) {
	// x=18 y=26 dir=4 -> rathena WBUFPOS
	if got := encodePosDir(18, 26, 4); got[0] != 4 || got[1] != 0x81 || got[2] != 0xa4 {
		t.Fatalf("% x", got)
	}
}

func TestEncodeMove(t *testing.T) {
	// rathena WBUFPOS2(18,26 -> 20,30, 8,8)
	want := []byte{0x04, 0x81, 0xa0, 0x50, 0x1e, 0x88}
	if got := encodeMove(18, 26, 20, 30); string(got) != string(want) {
		t.Fatalf("% x want % x", got, want)
	}
}

func TestWalkPos(t *testing.T) {
	s := &mapSession{fromX: 10, fromY: 10, toX: 20, toY: 15, walkStart: time.Now().Add(-5 * walkSpeed * time.Millisecond)}
	if x, y := s.pos(); x != 15 || y != 12 {
		t.Fatalf("mid walk %d,%d", x, y)
	}
	s.walkStart = time.Now().Add(-time.Minute)
	if x, y := s.pos(); x != 20 || y != 15 {
		t.Fatalf("done %d,%d", x, y)
	}
}
