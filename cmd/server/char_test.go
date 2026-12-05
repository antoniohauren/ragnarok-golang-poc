package main

import (
	"encoding/binary"
	"net"
	"testing"
)

var le = binary.LittleEndian

// loginAndEnter logs in as test/test and connects to the char server, returning the
// connection after the initial char list + pincode packets were consumed.
func loginAndEnter(t *testing.T) (*CharServer, net.Conn, uint32) {
	t.Helper()
	login, loginAddr := startServer(t)
	cs := NewCharServer(login)
	cs.MapIP, cs.MapPort = net.ParseIP("127.0.0.1"), 5121
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go cs.Serve(l)

	lc := roundTrip(t, loginAddr, caLogin("test", "test"))
	acc := read(t, lc, 224)
	id1, aid, id2 := le.Uint32(acc[4:]), le.Uint32(acc[8:]), le.Uint32(acc[12:])

	enter := make([]byte, 17)
	le.PutUint16(enter, 0x65)
	le.PutUint32(enter[2:], aid)
	le.PutUint32(enter[6:], id1)
	le.PutUint32(enter[10:], id2)
	enter[16] = 1
	c := roundTrip(t, l.Addr().String(), enter)
	if got := le.Uint32(read(t, c, 4)); got != aid {
		t.Fatalf("aid echo %d", got)
	}
	expectList(t, c, 0)
	if b := read(t, c, 12); le.Uint16(b) != 0x8b9 || le.Uint16(b[10:]) != 0 {
		t.Fatalf("pincode: % x", b)
	}
	return cs, c, aid
}

// expectList reads 0x82d, 0x6b (with n chars), 0x9a0, 0x20d.
func expectList(t *testing.T, c net.Conn, n int) []byte {
	t.Helper()
	if b := read(t, c, 29); le.Uint16(b) != 0x82d || b[4] != maxChars {
		t.Fatalf("0x82d: % x", b)
	}
	h := read(t, c, 27)
	if le.Uint16(h) != 0x6b || int(le.Uint16(h[2:])) != 27+n*charInfoSize {
		t.Fatalf("0x6b: % x", h[:4])
	}
	chars := read(t, c, n*charInfoSize)
	if b := read(t, c, 6); le.Uint16(b) != 0x9a0 {
		t.Fatalf("0x9a0: % x", b)
	}
	if b := read(t, c, 4); le.Uint16(b) != 0x20d {
		t.Fatalf("0x20d: % x", b)
	}
	return chars
}

func makeChar(name string, slot byte) []byte {
	p := make([]byte, 36)
	le.PutUint16(p, 0xa39)
	copy(p[2:26], name)
	p[26] = slot
	le.PutUint16(p[29:], 3) // hair style
	p[35] = 1
	return p
}

func TestCharFlow(t *testing.T) {
	cs, c, aid := loginAndEnter(t)

	c.Write(makeChar("Hero", 0))
	b := read(t, c, 177)
	if le.Uint16(b) != 0xb6f || cstr(b[2+108:2+132]) != "Hero" || cstr(b[2+142:2+158]) != "iz_int.gat" || b[2+174] != 1 {
		t.Fatalf("make char: % x", b[:8])
	}
	cid := le.Uint32(b[2:])

	// duplicate name, short name, bad slot
	for _, tc := range []struct {
		p    []byte
		code byte
	}{{makeChar("hero", 1), 0x00}, {makeChar("abc", 1), 0xff}, {makeChar("Other", maxChars), 0x03}} {
		c.Write(tc.p)
		if r := read(t, c, 3); le.Uint16(r) != 0x6e || r[2] != tc.code {
			t.Fatalf("refuse %q: % x", tc.p[2:8], r)
		}
	}

	c.Write([]byte{0xa1, 0x09})
	if p := read(t, c, 4+charInfoSize); le.Uint16(p) != 0xb72 || le.Uint32(p[4:]) != cid {
		t.Fatalf("page: % x", p[:8])
	}

	c.Write([]byte{0x66, 0x00, 0})
	z := read(t, c, 156)
	if le.Uint16(z) != 0xac5 || le.Uint32(z[2:]) != cid || cstr(z[6:22]) != "iz_int.gat" || le.Uint16(z[26:]) != 5121 {
		t.Fatalf("zone: % x", z[:28])
	}
	if a, ok := cs.TakeMapAuth(aid); !ok || a.CharID != cid {
		t.Fatalf("map auth: %+v", a)
	}

	del := func(cmd uint16) []byte {
		p := make([]byte, charPacketLen[cmd])
		le.PutUint16(p, cmd)
		le.PutUint32(p[2:], cid)
		return p
	}
	c.Write(del(0x829)) // not reserved yet
	if r := read(t, c, 10); le.Uint16(r) != 0x82a || le.Uint32(r[6:]) != 4 {
		t.Fatalf("early delete: % x", r)
	}
	c.Write(del(0x827))
	if r := read(t, c, 14); le.Uint16(r) != 0x828 || le.Uint32(r[6:]) != 1 {
		t.Fatalf("reserve: % x", r)
	}
	c.Write(del(0x829))
	expectList(t, c, 0)
	if r := read(t, c, 10); le.Uint16(r) != 0x82a || le.Uint32(r[6:]) != 1 {
		t.Fatalf("delete: % x", r)
	}
}

func TestCharEnterBadAuth(t *testing.T) {
	login, _ := startServer(t)
	cs := NewCharServer(login)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	t.Cleanup(func() { l.Close() })
	go cs.Serve(l)
	enter := make([]byte, 17)
	le.PutUint16(enter, 0x65)
	le.PutUint32(enter[2:], 2000000)
	c := roundTrip(t, l.Addr().String(), enter)
	read(t, c, 4)
	if b := read(t, c, 3); le.Uint16(b) != 0x6c {
		t.Fatalf("got % x", b)
	}
}
