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

const commandHelp = "Commands: @warp <map> [x y], @go <town or number>, @item <id or AegisName> [amount], @damage [n], @heal [n], @levelup [n], @exp <base> [job]"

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
	if f[0] == "@go" { // changeMap takes the locks itself
		t, ok := goTown(f)
		if !ok {
			_, err := sess.conn.Write(goHelp())
			return err
		}
		return s.changeMap(sess, t.Map, t.X, t.Y)
	}
	if f[0] == "@warp" {
		if len(f) < 2 {
			_, err := sess.conn.Write(playerChat("Usage: @warp <map> [x y], e.g. @warp prontera 156 191"))
			return err
		}
		name := strings.ToLower(strings.TrimSuffix(f[1], ".gat"))
		if len(maps) > 0 && lookupMap(name) == nil {
			_, err := sess.conn.Write(playerChat(fmt.Sprintf("Map %q not found.", name)))
			return err
		}
		x, y := arg(2, -1), arg(3, -1)                  // -1 is never walkable, so changeMap picks a random cell
		if lookupMap(name) == nil && (x < 0 || y < 0) { // no map cache: no cells to pick from
			t, ok := goTown([]string{"@go", name})
			if !ok {
				_, err := sess.conn.Write(playerChat("No map cache loaded (start with -rathena), give x y: @warp " + name + " <x> <y>"))
				return err
			}
			x, y = t.X, t.Y
		}
		return s.changeMap(sess, name, x, y)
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

type town struct {
	Name, Map string
	X, Y      int
}

// goTowns is rathena's @go list (atcommand.cpp, pre-renewal Izlude), indexed by @go number.
var goTowns = []town{
	{"prontera", "prontera", 156, 191}, {"morroc", "morocc", 156, 93}, {"geffen", "geffen", 119, 59},
	{"payon", "payon", 162, 233}, {"alberta", "alberta", 192, 147}, {"izlude", "izlude", 128, 114},
	{"aldebaran", "aldebaran", 140, 131}, {"lutie", "xmas", 147, 134}, {"comodo", "comodo", 209, 143},
	{"juno", "yuno", 157, 51}, {"amatsu", "amatsu", 198, 84}, {"kunlun", "gonryun", 160, 120},
	{"umbala", "umbala", 89, 157}, {"niflheim", "niflheim", 21, 153}, {"luoyang", "louyang", 217, 40},
	{"training", "new_1-1", 53, 111}, {"prison", "sec_pri", 23, 61}, {"jawaii", "jawaii", 249, 127},
	{"ayothaya", "ayothaya", 151, 117}, {"einbroch", "einbroch", 64, 200}, {"lighthalzen", "lighthalzen", 158, 92},
	{"einbech", "einbech", 70, 95}, {"hugel", "hugel", 96, 145}, {"rachel", "rachel", 130, 110},
	{"veins", "veins", 216, 123}, {"moscovia", "moscovia", 223, 184}, {"midcamp", "mid_camp", 180, 240},
	{"manuk", "manuk", 282, 138}, {"splendide", "splendide", 197, 176}, {"brasilis", "brasilis", 182, 239},
	{"dicastes", "dicastes01", 198, 187}, {"mora", "mora", 44, 151}, {"dewata", "dewata", 200, 180},
	{"malangdo", "malangdo", 140, 114}, {"malaya", "malaya", 242, 211}, {"eclage", "eclage", 110, 39},
	{"lasagna", "lasagna", 193, 182},
}

// goTown finds f[1] in goTowns by number, town name or map name.
func goTown(f []string) (town, bool) {
	if len(f) < 2 {
		return town{}, false
	}
	if n, err := strconv.Atoi(f[1]); err == nil {
		if n >= 0 && n < len(goTowns) {
			return goTowns[n], true
		}
		return town{}, false
	}
	name := strings.ToLower(strings.TrimSuffix(f[1], ".gat"))
	for _, t := range goTowns {
		if name == t.Name || name == t.Map {
			return t, true
		}
	}
	return town{}, false
}

// goHelp lists the towns, 10 per chat line so the client does not cut the line.
func goHelp() []byte {
	out := playerChat("Usage: @go <town or number>")
	for i := 0; i < len(goTowns); i += 10 {
		var b strings.Builder
		for j, t := range goTowns[i:min(i+10, len(goTowns))] {
			fmt.Fprintf(&b, "%d=%s ", i+j, t.Name)
		}
		out = append(out, playerChat(b.String())...)
	}
	return out
}
