package main

import (
	"encoding/binary"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

const maxBaseLevel = 99 // shortcut: no exp tables past level 1; raise with db/re/job_exp.yml.

// chat handles CZ_REQUEST_CHAT: "@" lines run a command, anything else goes to the map.
func (s *MapServer) chat(sess *mapSession, p []byte) error {
	// the client sends "Name : message"; rebuild it with the server's name so nobody can speak as someone else
	text := cstr(p[4:])
	_, msg, ok := strings.Cut(text, " : ")
	if !ok {
		msg = text
	}
	if strings.HasPrefix(msg, "@") {
		return s.command(sess, msg)
	}
	line := sess.char.Name + " : " + msg
	other := make([]byte, 8, 9+len(line)) // ZC_NOTIFY_CHAT
	binary.LittleEndian.PutUint16(other, 0x008d)
	binary.LittleEndian.PutUint32(other[4:], sess.char.AccountID)
	other = append(append(other, line...), 0)
	binary.LittleEndian.PutUint16(other[2:], uint16(len(other)))
	s.broadcast(sess, other)
	_, err := sess.conn.Write(playerChat(line))
	return err
}

// playerChat is ZC_NOTIFY_PLAYERCHAT (0x8e), a line in the sender's own chat box.
func playerChat(msg string) []byte {
	b := make([]byte, 4, 5+len(msg))
	b[0] = 0x8e
	b = append(append(b, msg...), 0)
	binary.LittleEndian.PutUint16(b[2:], uint16(len(b)))
	return b
}

const commandHelp = "Commands: @item <id> [amount], @damage [n], @heal [n], @levelup [n]"

// command runs a test command for sess's char.
// shortcut: every player may use every command; add account GM levels before this faces real players.
func (s *MapServer) command(sess *mapSession, line string) error {
	f := strings.Fields(line)
	arg := func(i, def int) int {
		if i < len(f) {
			if v, err := strconv.Atoi(f[i]); err == nil {
				return v
			}
		}
		return def
	}
	s.Char.mu.Lock()
	c := sess.char
	var out []byte
	reply := ""
	switch f[0] {
	case "@item":
		def, ok := itemDB[uint32(arg(1, 0))]
		if !ok {
			ids := make([]int, 0, len(itemDB))
			for id := range itemDB {
				ids = append(ids, int(id))
			}
			sort.Ints(ids)
			reply = "Usage: @item <id> [amount]. Items:"
			for _, id := range ids {
				reply += fmt.Sprintf(" %d %s,", id, itemDB[uint32(id)].Name)
			}
			reply = strings.TrimSuffix(reply, ",")
			break
		}
		n := min(max(arg(2, 1), 1), maxInventory-len(c.Items))
		for range n {
			c.Items = append(c.Items, Item{ID: uint32(arg(1, 0))})
			out = append(out, pickupAck(c, len(c.Items)-1)...)
		}
		out = append(out, parChange(spWeight, weight(c))...)
		reply = fmt.Sprintf("Got %d x %s.", n, def.Name)
	case "@damage":
		d := max(arg(1, 10), 0)
		c.HP = max(c.HP-int64(d), 1) // shortcut: no death or respawn yet, HP stops at 1
		out = parChange(spHP, int32(c.HP))
		reply = fmt.Sprintf("Took %d damage, HP %d/%d.", d, c.HP, c.MaxHP)
	case "@heal":
		if h := arg(1, -1); h < 0 {
			c.HP, c.SP = c.MaxHP, c.MaxSP
		} else {
			c.HP = min(c.HP+int64(h), c.MaxHP)
		}
		out = append(parChange(spHP, int32(c.HP)), parChange(spSP, int32(c.SP))...)
		reply = fmt.Sprintf("HP %d/%d, SP %d/%d.", c.HP, c.MaxHP, c.SP, c.MaxSP)
	case "@levelup":
		n := min(max(arg(1, 1), 1), maxBaseLevel-int(c.BaseLevel))
		for range n {
			c.BaseLevel++
			c.StatusPoint += (c.BaseLevel + 14) / 5 // classic pc_gets_status_point
		}
		if n <= 0 {
			reply = "Already at max level."
			break
		}
		c.MaxHP, c.MaxSP = maxHPSP(c)
		c.HP, c.SP = c.MaxHP, c.MaxSP // rathena heals fully on level up
		out = zcStatus(c)
		for _, p := range [][2]int64{{spBaseLevel, int64(c.BaseLevel)}, {spStatusPoint, int64(c.StatusPoint)},
			{spMaxHP, c.MaxHP}, {spHP, c.HP}, {spMaxSP, c.MaxSP}, {spSP, c.SP}} {
			out = append(out, parChange(uint16(p[0]), int32(p[1]))...)
		}
		reply = fmt.Sprintf("Base level %d.", c.BaseLevel)
	default:
		reply = commandHelp
	}
	s.Char.mu.Unlock()
	_, err := sess.conn.Write(append(out, playerChat(reply)...))
	return err
}
