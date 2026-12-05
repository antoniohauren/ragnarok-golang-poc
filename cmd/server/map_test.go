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
	st := read(t, m, 328)
	if le.Uint16(st) != 0xbd || le.Uint16(st[44:]) != 0x141 {
		t.Fatalf("status: % x", st[:6])
	}
	cs.mu.Lock()
	want := string(statusPackets(cs.chars[cid]))
	cs.mu.Unlock()
	if string(st) != want {
		t.Fatalf("status packets differ")
	}
	if b := read(t, m, 2); le.Uint16(b) != 0xb1b {
		t.Fatalf("actorinit: % x", b)
	}

	if b := read(t, m, 6); le.Uint16(b) != 0x7f {
		t.Fatalf("time: % x", b)
	}
	m.Write([]byte{0xbb, 0x00, spStr, 0x00, 1})
	if b := read(t, m, 6); le.Uint16(b) != 0xbc || b[4] != 1 || b[5] != 2 {
		t.Fatalf("status up: % x", b)
	}
	read(t, m, 44+3*8)
	m.Write([]byte{0xbb, 0x00, spZeny, 0x00, 1})
	if b := read(t, m, 6); le.Uint16(b) != 0xbc || b[4] != 0 {
		t.Fatalf("bad status up: % x", b)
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

func TestStatusPackets(t *testing.T) {
	c := &Character{Str: 1, Agi: 1, Vit: 1, Int: 1, Dex: 1, Luk: 1, BaseLevel: 1, JobLevel: 1,
		HP: 40, MaxHP: 40, SP: 11, MaxSP: 11, StatusPoint: 48}
	b := statusPackets(c)
	if len(b) != 328 || le.Uint16(b[2:]) != 48 || b[4] != 1 || b[5] != 2 {
		t.Fatalf("zc_status: % x", b[:16])
	}
	// walk every packet by its known length and pick out HP / MaxWeight
	lens := map[uint16]int{0xbd: 44, 0x141: 14, 0xb0: 8, 0xb1: 8, 0xacb: 12}
	got := map[uint16]int32{}
	for i := 0; i < len(b); {
		cmd := le.Uint16(b[i:])
		n, ok := lens[cmd]
		if !ok {
			t.Fatalf("unexpected 0x%04x at %d", cmd, i)
		}
		if cmd == 0xb0 {
			got[le.Uint16(b[i+2:])] = int32(le.Uint32(b[i+4:]))
		}
		i += n
	}
	if got[spHP] != 40 || got[spMaxSP] != 11 || got[spMaxWeight] != 20300 || got[spSpeed] != walkSpeed {
		t.Fatalf("par values %v", got)
	}
	if statCost(10) != 2 || statCost(11) != 3 || statCost(99) != 11 {
		t.Fatal("statCost")
	}
}

func TestStatusUp(t *testing.T) {
	cs := NewCharServer(nil)
	c := &Character{Str: 9, StatusPoint: 5}
	srv, cli := net.Pipe()
	defer cli.Close()
	sess := &mapSession{conn: srv, char: c}
	go NewMapServer(cs).statusUp(sess, spStr, 10) // costs 2,2,3 -> only 2 raises fit in 5 points
	if b := read(t, cli, 6); b[4] != 1 || b[5] != 11 {
		t.Fatalf("ack % x", b)
	}
	b := read(t, cli, 44+3*8) // ZC_STATUS + status point, ustr, max weight; no SP_BASELEVEL (level-up effect)
	if le.Uint16(b) != 0xbd || le.Uint16(b[44+2:]) != spStatusPoint || le.Uint16(b[52+2:]) != spUStr || le.Uint16(b[60+2:]) != spMaxWeight {
		t.Fatalf("update % x", b)
	}
	if c.Str != 11 || c.StatusPoint != 1 {
		t.Fatalf("str %d points %d", c.Str, c.StatusPoint)
	}
}
