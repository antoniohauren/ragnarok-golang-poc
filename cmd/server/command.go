package main

import (
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
)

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

const commandHelp = "Commands: @warp <map> [x y], @item <id or AegisName> [amount], @damage [n], @heal [n], @levelup [n], @exp <base> [job], @useskill <skill> [level], @job <id or name>"

// useSkillCommand is like rathena's @useskill: sess uses a skill at the level given, learned or not, on itself
// (self skills) or on the nearest monster. Tests skills a class cannot learn yet.
func (s *MapServer) useSkillCommand(sess *mapSession, f []string, lv int) string {
	if len(f) < 2 {
		return "Usage: @useskill <skill name or id> [level], e.g. @useskill SM_BASH 10 or @useskill 142"
	}
	id, ok := skillByName[strings.ToUpper(f[1])]
	if n, err := strconv.Atoi(f[1]); err == nil {
		id, ok = uint16(n), skillDB[uint16(n)] != nil
	}
	if !ok {
		return fmt.Sprintf("Skill %q not found.", f[1])
	}
	d := skillDB[id]
	lv = min(max(lv, 1), d.MaxLevel)
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess.dead || sess.warping {
		return "Not now."
	}
	target, name := sess.char.AccountID, "yourself"
	if d.Inf&infSelf == 0 {
		x, y := sess.pos()
		var best *mob
		bestDist := 0
		for _, mb := range s.mobs[sess.char.Map] {
			if mb.dead {
				continue
			}
			mx, my := mb.pos()
			if dist := chebyshev(mx-x, my-y); best == nil || dist < bestDist {
				best, bestDist = mb, dist
			}
		}
		if best == nil {
			return "No monster on this map."
		}
		target, name = best.ID, best.def().Name
	}
	if !s.skillUse(sess, id, lv, target) {
		return fmt.Sprintf("%s level %d on %s did not start (too far, already casting or a requirement failed).", d.Name, lv, name)
	}
	return fmt.Sprintf("%s level %d on %s.", d.Name, lv, name)
}

// giveCommandExp gives c base and job exp as gainExp does, but in steps of at most one level so a large
// amount gives every level it is worth (multi_level_up only limits exp from monsters). Caller holds Char.mu.
func giveCommandExp(c *Character, base, jobExp int64) (self, area []byte) {
	j := job(c.Class)
	step := func(rest *int64, table []int64, lv uint16, maxLv int, have int64) int64 {
		next := nextExp(table, int(lv), maxLv)
		if next == 0 {
			*rest = 0
			return 0
		}
		give := min(*rest, max(next-have, 1))
		*rest -= give
		return give
	}
	for base > 0 {
		give := step(&base, j.BaseExp, c.BaseLevel, j.MaxBaseLevel, c.BaseExp)
		if give == 0 {
			break
		}
		s, a := gainExp(c, give, 0)
		self, area = append(self, s...), append(area, a...)
	}
	for jobExp > 0 {
		give := step(&jobExp, j.JobExp, c.JobLevel, j.MaxJobLevel, c.JobExp)
		if give == 0 {
			break
		}
		s, a := gainExp(c, 0, give)
		self, area = append(self, s...), append(area, a...)
	}
	return self, area
}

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
	if f[0] == "@warp" || f[0] == "@go" { // changeMap takes the locks itself
		if len(f) < 2 {
			_, err := sess.conn.Write(playerChat("Usage: @warp <map> [x y], e.g. @warp prontera 156 191"))
			return err
		}
		name := strings.ToLower(strings.TrimSuffix(f[1], ".gat"))
		if len(maps) > 0 && lookupMap(name) == nil {
			_, err := sess.conn.Write(playerChat(fmt.Sprintf("Map %q not found.", name)))
			return err
		}
		return s.changeMap(sess, name, arg(2, 0), arg(3, 0))
	}
	if f[0] == "@useskill" { // takes the locks itself
		_, err := sess.conn.Write(playerChat(s.useSkillCommand(sess, f, arg(2, 1))))
		return err
	}
	if f[0] == "@job" || f[0] == "@jobchange" { // takes the locks itself
		if reply := s.jobCommand(sess, f); reply != "" {
			_, err := sess.conn.Write(playerChat(reply))
			return err
		}
		return nil
	}
	s.Char.mu.Lock()
	c := sess.char
	var out []byte
	reply := ""
	switch f[0] {
	case "@item":
		id := uint32(arg(1, 0))
		if id == 0 && len(f) > 1 {
			id = itemByName[strings.ToLower(f[1])]
		}
		def, ok := itemDB[id]
		if !ok {
			reply = fmt.Sprintf("Usage: @item <id or AegisName> [amount], e.g. @item 501 10 or @item Red_Potion 10 (%d items known).", len(itemDB))
			break
		}
		var n int
		out, n = addItem(c, id, min(max(arg(2, 1), 1), maxAmount))
		if n == 0 {
			reply = "Inventory full."
			break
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
		n := min(max(arg(1, 1), 1), job(c.Class).MaxBaseLevel-int(c.BaseLevel))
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
	case "@exp":
		if len(f) < 2 {
			reply = "Usage: @exp <base exp> [job exp], e.g. @exp 0 500"
			break
		}
		var area []byte
		out, area = giveCommandExp(c, int64(max(arg(1, 0), 0)), int64(max(arg(2, 0), 0)))
		out = append(out, area...) // the level up effect, for the player too
		if len(area) > 0 {
			defer s.broadcast(sess, area) // after Char.mu is released: broadcast takes s.mu
		}
		reply = fmt.Sprintf("Base level %d (%d exp), job level %d (%d exp), %d skill points.",
			c.BaseLevel, c.BaseExp, c.JobLevel, c.JobExp, c.SkillPoint)
	default:
		reply = commandHelp
	}
	s.Char.mu.Unlock()
	_, err := sess.conn.Write(append(out, playerChat(reply)...))
	return err
}
