package main

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"time"
)

// Map-server packets for PACKETVER 20211103 (no shuffle), from rathena src/map/clif_shuffle.hpp / clif_packetdb.hpp.
var mapPacketLen = map[uint16]int{
	0x0436: 23, // CZ_ENTER2
	0x007d: 2,  // CZ_NOTIFY_ACTORINIT (map loaded)
	0x0360: 6,  // CZ_REQUEST_TIME2
	0x0b1c: 2,  // CZ_PING_LIVE
	0x035f: 5,  // CZ_REQUEST_MOVE2
	0x0361: 5,  // CZ_CHANGE_DIRECTION2
	0x0368: 6,  // CZ_REQNAME2
	0x0437: 7,  // CZ_REQUEST_ACT2
	0x0447: 2,  // CZ_BLOCKING_PLAY_CANCEL
	0x018a: 4,  // CZ_REQ_DISCONNECT
	0x00b2: 3,  // CZ_RESTART
	0x00bb: 5,  // CZ_STATUS_CHANGE
}

type MapServer struct {
	Char  *CharServer
	start time.Time
}

func NewMapServer(char *CharServer) *MapServer {
	return &MapServer{Char: char, start: time.Now()}
}

func (s *MapServer) Serve(l net.Listener) error {
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		go s.handle(c)
	}
}

// tick is the server clock the client syncs to, in milliseconds.
func (s *MapServer) tick() uint32 { return uint32(time.Since(s.start).Milliseconds()) }

func (s *MapServer) handle(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	sess := &mapSession{conn: c}
	for {
		pkt, err := readPacket(r, mapPacketLen)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return
			}
			if sess.char == nil {
				log.Printf("map %s: %v", c.RemoteAddr(), err)
				return
			}
			// shortcut: unknown packet length, drop what is buffered and hope framing recovers; add lengths to mapPacketLen as they show up.
			log.Printf("map %s: %v (skipping %d buffered bytes)", c.RemoteAddr(), err, r.Buffered())
			r.Discard(r.Buffered())
			continue
		}
		if err := s.dispatch(sess, pkt); err != nil {
			log.Printf("map %s: %v", c.RemoteAddr(), err)
			return
		}
	}
}

type mapSession struct {
	conn net.Conn
	char *Character
	// current walk; the client pathfinds and animates it, the server only tracks position.
	fromX, fromY, toX, toY int
	walkStart              time.Time
}

// pos estimates where the char is now along its last walk.
// shortcut: straight-line interpolation at walkSpeed ms/cell, no map cell data; replace with real pathfinding when collision/other players matter.
func (sess *mapSession) pos() (int, int) {
	dx, dy := sess.toX-sess.fromX, sess.toY-sess.fromY
	n := max(abs(dx), abs(dy))
	steps := int(time.Since(sess.walkStart).Milliseconds() / walkSpeed)
	if steps >= n {
		return sess.toX, sess.toY
	}
	return sess.fromX + dx*steps/n, sess.fromY + dy*steps/n
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (s *MapServer) dispatch(sess *mapSession, p []byte) error {
	le := binary.LittleEndian
	cmd := le.Uint16(p)
	if sess.char == nil {
		if cmd != 0x0436 {
			return fmt.Errorf("packet 0x%04x before CZ_ENTER2", cmd)
		}
		char, err := s.enter(sess.conn, p)
		if err != nil {
			return err
		}
		sess.char = char
		sess.fromX, sess.fromY, sess.toX, sess.toY = char.X, char.Y, char.X, char.Y
		return nil
	}
	switch cmd {
	case 0x007d:
		log.Printf("map: %q loaded %s", sess.char.Name, sess.char.Map)
		s.Char.mu.Lock()
		out := statusPackets(sess.char)
		s.Char.mu.Unlock()
		// ZC_NOTIFY_ACTORINIT: 2019+ clients keep the UI (hotkeys like alt+a) locked until this arrives.
		_, err := sess.conn.Write(append(out, 0x1b, 0x0b))
		return err
	case 0x0360: // ZC_NOTIFY_TIME
		out := make([]byte, 6)
		le.PutUint16(out, 0x007f)
		le.PutUint32(out[2:], s.tick())
		_, err := sess.conn.Write(out)
		return err
	case 0x035f:
		return s.walk(sess, p)
	case 0x00bb:
		return s.statusUp(sess, le.Uint16(p[2:]), int(p[4]))
	case 0x018a:
		return errors.New("client quit")
	}
	return nil
}

// walk accepts any destination and replies ZC_NOTIFY_PLAYERMOVE; the client walks there itself.
func (s *MapServer) walk(sess *mapSession, p []byte) error {
	x := int(p[2])<<2 | int(p[3]>>6)
	y := int(p[3]&0x3f)<<4 | int(p[4]>>4)
	sess.fromX, sess.fromY = sess.pos()
	sess.toX, sess.toY, sess.walkStart = x, y, time.Now()
	s.Char.mu.Lock()
	sess.char.X, sess.char.Y = x, y // shortcut: saved as destination, so relogging mid-walk spawns at the target.
	s.Char.mu.Unlock()

	out := make([]byte, 12)
	binary.LittleEndian.PutUint16(out, 0x0087)
	binary.LittleEndian.PutUint32(out[2:], s.tick())
	copy(out[6:], encodeMove(sess.fromX, sess.fromY, x, y))
	_, err := sess.conn.Write(out)
	return err
}

// encodeMove packs src/dst like rathena WBUFPOS2, with sub-cell offsets 8,8 (cell center).
func encodeMove(x0, y0, x1, y1 int) []byte {
	return []byte{byte(x0 >> 2), byte(x0<<6) | byte(y0>>4&0x3f), byte(y0<<4) | byte(x1>>6&0x0f),
		byte(x1<<2) | byte(y1>>8&0x03), byte(y1), 8<<4 | 8}
}

// enter verifies the client against the auth left by char select and sends the spawn point.
func (s *MapServer) enter(c net.Conn, p []byte) (*Character, error) {
	le := binary.LittleEndian
	aid, cid, loginID1, sex := le.Uint32(p[2:]), le.Uint32(p[6:]), le.Uint32(p[10:]), p[22]
	a, ok := s.Char.TakeMapAuth(aid)
	if !ok || a.CharID != cid || a.LoginID1 != loginID1 || a.Sex != sex {
		c.Write([]byte{0x74, 0x00, 1}) // ZC_REFUSE_ENTER: ID mismatch
		return nil, fmt.Errorf("auth failed for aid %d cid %d", aid, cid)
	}
	s.Char.mu.Lock()
	char := s.Char.chars[cid]
	s.Char.mu.Unlock()
	if char == nil {
		c.Write([]byte{0x74, 0x00, 1})
		return nil, fmt.Errorf("char %d gone", cid)
	}

	aidPkt := make([]byte, 6) // ZC_AID
	le.PutUint16(aidPkt, 0x0283)
	le.PutUint32(aidPkt[2:], aid)

	accept := make([]byte, 13) // ZC_ACCEPT_ENTER2
	le.PutUint16(accept, 0x02eb)
	le.PutUint32(accept[2:], s.tick())
	copy(accept[6:9], encodePosDir(char.X, char.Y, 4)) // dir 4 = facing south
	accept[9], accept[10] = 5, 5                       // x/y size, ignored by client
	// 11..12 font: 0

	log.Printf("map: %q entering %s (%d,%d)", char.Name, char.Map, char.X, char.Y)
	_, err := c.Write(append(aidPkt, accept...))
	return char, err
}

// encodePosDir packs x, y (10 bits each) and dir (4 bits) like rathena WBUFPOS.
func encodePosDir(x, y int, dir byte) []byte {
	return []byte{byte(x >> 2), byte(x<<6) | byte(y>>4&0x3f), byte(y<<4) | dir&0xf}
}
