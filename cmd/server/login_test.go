package main

import (
	"crypto/md5"
	"encoding/binary"
	"io"
	"net"
	"testing"
)

func startServer(t *testing.T) (*LoginServer, string) {
	t.Helper()
	s := NewLoginServer()
	s.CharServers = []ServerEntry{{IP: net.ParseIP("127.0.0.1"), Port: 6121, Name: "Test"}}
	s.AddAccount("test", "test", 'M')
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go s.Serve(l)
	return s, l.Addr().String()
}

func caLogin(user, pass string) []byte {
	p := make([]byte, 55)
	binary.LittleEndian.PutUint16(p, 0x64)
	copy(p[6:30], user)
	copy(p[30:54], pass)
	return p
}

func roundTrip(t *testing.T, addr string, pkts ...[]byte) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	for _, p := range pkts {
		c.Write(p)
	}
	return c
}

func read(t *testing.T, c net.Conn, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := io.ReadFull(c, b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLoginOK(t *testing.T) {
	s, addr := startServer(t)
	c := roundTrip(t, addr, caLogin("test", "test"))
	b := read(t, c, 224)
	le := binary.LittleEndian
	if le.Uint16(b) != 0xac4 || le.Uint16(b[2:]) != 224 {
		t.Fatalf("bad header % x", b[:4])
	}
	aid := le.Uint32(b[8:])
	node, ok := s.TakeAuthNode(aid)
	if aid != 2000000 || !ok || node.LoginID1 != le.Uint32(b[4:]) || b[46] != 1 {
		t.Fatalf("bad accept: aid=%d node=%+v", aid, node)
	}
	if string(b[64:68]) != "\x7f\x00\x00\x01" || le.Uint16(b[68:]) != 6121 || cstr(b[70:90]) != "Test" {
		t.Fatalf("bad char server entry % x", b[64:96])
	}
}

func TestLoginRefused(t *testing.T) {
	_, addr := startServer(t)
	for user, code := range map[string]uint32{"nobody": 0, "test": 1} {
		c := roundTrip(t, addr, caLogin(user, "wrong"))
		b := read(t, c, 26)
		if binary.LittleEndian.Uint16(b) != 0x83e || binary.LittleEndian.Uint32(b[2:]) != code {
			t.Fatalf("%s: got % x", user, b[:6])
		}
	}
}

func TestLoginMD5(t *testing.T) {
	_, addr := startServer(t)
	req := []byte{0xdb, 0x01}
	c := roundTrip(t, addr, req)
	h := read(t, c, 4)
	key := read(t, c, int(binary.LittleEndian.Uint16(h[2:]))-4)
	sum := md5.Sum(append(key, "test"...))
	p := make([]byte, 47)
	binary.LittleEndian.PutUint16(p, 0x1dd)
	copy(p[6:30], "test")
	copy(p[30:46], sum[:])
	c.Write(p)
	if b := read(t, c, 4); binary.LittleEndian.Uint16(b) != 0xac4 {
		t.Fatalf("got % x", b)
	}
}

func TestRegister(t *testing.T) {
	s, addr := startServer(t)
	c := roundTrip(t, addr, caLogin("newbie_f", "secret"))
	if b := read(t, c, 224); binary.LittleEndian.Uint16(b) != 0xac4 || b[46] != 0 {
		t.Fatalf("create: got % x", b[:4])
	}
	if a := s.accounts["newbie"]; a == nil || a.Sex != 'F' || a.Password != "secret" {
		t.Fatalf("account not stored: %+v", a)
	}
	// existing account, too short name/password: refused with code 1
	for _, tc := range [][2]string{{"newbie_M", "secret"}, {"abc_M", "secret"}, {"abcd_M", "abc"}} {
		c := roundTrip(t, addr, caLogin(tc[0], tc[1]))
		if b := read(t, c, 26); binary.LittleEndian.Uint16(b) != 0x83e || binary.LittleEndian.Uint32(b[2:]) != 1 {
			t.Fatalf("%v: got % x", tc, b[:6])
		}
	}
	// normal login afterwards
	c = roundTrip(t, addr, caLogin("newbie", "secret"))
	if b := read(t, c, 4); binary.LittleEndian.Uint16(b) != 0xac4 {
		t.Fatalf("login: got % x", b)
	}
}
