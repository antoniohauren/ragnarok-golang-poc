package main

import (
	"encoding/binary"
	"log"
	"math/rand/v2"
	"strings"
	"time"
)

// mob is a spawned monster (mob_data). Its walk and fields are guarded by MapServer.mu.
type mob struct {
	ID    uint32
	Spawn *mobSpawn
	HP    int
	walker
	nextWalk  time.Time // next random walk; zero until a player first sees it
	dead      bool
	respawnAt time.Time
	dmgLog    []dmgEntry // who hurt it since it spawned, for exp and loot
}

func (mb *mob) def() *mobDef { return mobDB[mb.Spawn.MobID] }

func (mb *mob) level() int {
	if mb.Spawn.Level > 0 {
		return mb.Spawn.Level
	}
	return mb.def().Level
}

const (
	areaSize    = 14 // rathena AREA_SIZE: how far units are seen
	mapEdgeSize = 15 // battle_config map_edge_size: map-wide spawns keep off the border
	firstObjID  = 2  // rathena MIN_FLOORITEM: monster and floor item IDs, below the account IDs
)

// spawnMap spawns a map's monsters the first time a player arrives, like battle_config dynamic_mobs.
// Caller holds s.mu.
// shortcut: monsters are never removed again when the map empties (rathena: after mob_remove_delay).
func (s *MapServer) spawnMap(mapName string) {
	if _, done := s.mobs[mapName]; done {
		return
	}
	m := lookupMap(mapName)
	var list []*mob
	spawns := mobSpawns[mapName]
	for i := range spawns {
		for range spawns[i].Num {
			d := mobDB[spawns[i].MobID]
			mb := &mob{ID: s.nextObjID, Spawn: &spawns[i], HP: d.HP}
			mb.speed = d.WalkSpeed
			s.nextObjID++
			mb.standAt(spawnCell(m, mb.Spawn))
			list = append(list, mb)
		}
	}
	s.mobs[mapName] = list
	if len(list) > 0 {
		log.Printf("map: spawned %d monsters on %s", len(list), mapName)
	}
}

// spawnCell picks where a monster appears, like mob_spawn: 8 tries in the spawn area, then the center, then
// anywhere on the map. Without cell data the center is used.
func spawnCell(m *gameMap, sp *mobSpawn) (int, int) {
	if m == nil {
		return max(sp.X, 0), max(sp.Y, 0)
	}
	if sp.X >= 0 {
		rx, ry := sp.XS-1, sp.YS-1
		if rx > 0 || ry > 0 {
			for range 8 {
				x, y := sp.X-rx+rand.IntN(2*rx+1), sp.Y-ry+rand.IntN(2*ry+1)
				if m.walkable(x, y) {
					return x, y
				}
			}
		}
		if m.walkable(sp.X, sp.Y) {
			return sp.X, sp.Y
		}
	}
	if m.W > 2*mapEdgeSize && m.H > 2*mapEdgeSize {
		for range 50 {
			x := mapEdgeSize + rand.IntN(m.W-2*mapEdgeSize)
			y := mapEdgeSize + rand.IntN(m.H-2*mapEdgeSize)
			if m.walkable(x, y) {
				return x, y
			}
		}
	}
	x, y, _ := m.randomCell()
	return x, y
}

// mobUnit is ZC_NOTIFY_STANDENTRY (0x09ff) for a monster, like clif_set_unit_idle (objecttype 5, NPC_MOB_TYPE).
func mobUnit(mb *mob) []byte {
	le := binary.LittleEndian
	d := mb.def()
	b := make([]byte, 108)
	le.PutUint16(b, 0x09ff)
	le.PutUint16(b[2:], 108)
	b[4] = 5
	le.PutUint32(b[5:], mb.ID)
	le.PutUint16(b[13:], uint16(d.WalkSpeed))
	le.PutUint16(b[23:], uint16(mb.Spawn.MobID))
	x, y := mb.pos()
	copy(b[63:66], encodePosDir(x, y, 0))
	le.PutUint16(b[69:], uint16(mb.level()))
	// battle_config monster_hp_bars_info: the bar shows once the monster is hurt; -1 hides it
	maxHP, hp := int32(-1), int32(-1)
	if mb.HP < d.HP {
		maxHP, hp = int32(d.HP), int32(mb.HP)
	}
	le.PutUint32(b[73:], uint32(maxHP))
	le.PutUint32(b[77:], uint32(hp))
	switch { // get_bosstype
	case d.MVP:
		b[81] = 2
	case mb.Spawn.Boss:
		b[81] = 1
	}
	copy(b[84:107], mb.Spawn.displayName())
	return b
}

// viewPackets brings what sess sees up to date: monsters that came within areaSize of it appear, those that
// left vanish (CLR_OUTSIGHT). Caller holds s.mu.
// shortcut: checked on a timer (UnitLoop) rather than on every step, so units show up to one tick late.
func (s *MapServer) viewPackets(sess *mapSession) []byte {
	if sess.warping {
		return nil
	}
	if sess.seen == nil {
		sess.seen = map[uint32]bool{}
	}
	x, y := sess.pos()
	var out []byte
	for _, mb := range s.mobs[sess.char.Map] {
		mx, my := mb.pos()
		in := !mb.dead && abs(mx-x) <= areaSize && abs(my-y) <= areaSize
		switch {
		case in && !sess.seen[mb.ID]:
			out = append(out, mobUnit(mb)...)
			if mb.walking() { // the client finishes the walk from where it is told it started
				out = append(out, s.moveUnit(mb.ID, &mb.walker)...)
			}
			sess.seen[mb.ID] = true
		case !in && sess.seen[mb.ID]:
			out = append(out, vanish(mb.ID, 0)...)
			delete(sess.seen, mb.ID)
		}
	}
	return append(out, s.itemViewPackets(sess)...)
}

// UnitLoop runs the monsters and refreshes every player's view each interval (MIN_MOBTHINKTIME, 100 ms).
func (s *MapServer) UnitLoop(interval time.Duration) {
	for now := range time.Tick(interval) {
		s.mu.Lock()
		for name := range s.mobs {
			s.respawn(name, now)
		}
		s.mobAI(now)
		s.expireItems(now)
		for sess := range s.sessions {
			if b := s.viewPackets(sess); len(b) > 0 {
				sess.conn.Write(b) // a dead peer's own read loop will clean it up
			}
		}
		s.mu.Unlock()
	}
}

// mobAI runs the monsters players can see: idle ones walk somewhere random now and then, and whoever sees
// them gets the move. Monsters out of every player's sight stay put. Caller holds s.mu.
// shortcut: only random walking; no targets, chasing, attacks or skills yet (mob_ai_sub_hard).
func (s *MapServer) mobAI(now time.Time) {
	viewers := map[uint32][]*mapSession{}
	maps := map[string]bool{}
	for sess := range s.sessions {
		if sess.warping {
			continue
		}
		maps[sess.char.Map] = true
		for id := range sess.seen {
			viewers[id] = append(viewers[id], sess)
		}
	}
	for name := range maps {
		m := lookupMap(name)
		for _, mb := range s.mobs[name] {
			if len(viewers[mb.ID]) == 0 || !mb.randomWalk(m, now) {
				continue
			}
			move := s.moveUnit(mb.ID, &mb.walker)
			for _, v := range viewers[mb.ID] {
				v.conn.Write(move)
			}
		}
	}
}

const (
	minRandomWalkTime = 4000 * time.Millisecond // rathena MIN_RANDOMWALKTIME
	randomWalkRange   = 7                       // mob_randomwalk's d: up to 7 cells each way
)

// randomWalk is mob_randomwalk: once its time comes, an idle monster that can move walks to a random reachable
// cell within 7 cells, and waits 4-5 s after arriving before the next one. It reports whether a walk started.
func (mb *mob) randomWalk(m *gameMap, now time.Time) bool {
	d := mb.def()
	if m == nil || d.Mode&mdCanMove == 0 || d.Mode&mdNoRandomWalk != 0 {
		return false
	}
	if mb.nextWalk.IsZero() {
		mb.nextWalk = now.Add(minRandomWalkTime + rand.N(time.Second))
		return false
	}
	if now.Before(mb.nextWalk) || mb.walking() {
		return false
	}
	const r, n = randomWalkRange, 2*randomWalkRange + 1
	x0, y0 := mb.pos()
	dx, dy := rand.IntN(n)-r, rand.IntN(n)-r
	dir := rand.IntN(4) // which way to look on, so monsters do not drift into one corner
	for range n * n {
		x, y := x0+dx, y0+dy
		if (x != x0 || y != y0) && m.walkable(x, y) {
			if path, ok := m.findPath(x0, y0, x, y); ok && len(path) > 0 {
				mb.walkTo(path)
				mb.nextWalk = now.Add(minRandomWalkTime + rand.N(time.Second) + mb.times[len(mb.times)-1])
				return true
			}
		}
		// try the cell 7 further on, wrapping around the square, rather than the next one (sticks to walls)
		a, b := &dx, &dy
		if dir >= 2 {
			a, b = &dy, &dx
		}
		if dir%2 == 0 {
			if *a += r; *a > r {
				*a -= n
				if *b += r; *b > r {
					*b -= n
				}
			}
		} else {
			if *a -= r; *a < -r {
				*a += n
				if *b -= r; *b < -r {
					*b += n
				}
			}
		}
	}
	return false
}

// mobAt finds a monster on a map by ID. Caller holds s.mu.
func (s *MapServer) mobAt(mapName string, id uint32) *mob {
	for _, mb := range s.mobs[mapName] {
		if mb.ID == id {
			return mb
		}
	}
	return nil
}

// reqName answers CZ_REQNAME2 (hovering a unit), like clif_name.
func (s *MapServer) reqName(sess *mapSession, id uint32) error {
	le := binary.LittleEndian
	s.mu.Lock()
	mapName := sess.char.Map
	var out []byte
	npcName := func(name string) { // ZC_ACK_REQNAMEALL_NPC
		out = make([]byte, 58)
		le.PutUint16(out, 0x0adf)
		le.PutUint32(out[2:], id)
		copy(out[10:33], name)
	}
	if mb := s.mobAt(mapName, id); mb != nil && !mb.dead {
		npcName(mb.Spawn.displayName())
	}
	for _, w := range warps[mapName] {
		if w.ID == id {
			name, _, _ := strings.Cut(w.Name, "#")
			npcName(name)
		}
	}
	for o := range s.sessions {
		if o.char.AccountID == id && o.char.Map == mapName {
			out = make([]byte, 106) // ZC_ACK_REQNAMEALL2: name, party, guild, position, title
			le.PutUint16(out, 0x0a30)
			le.PutUint32(out[2:], id)
			s.Char.mu.Lock()
			copy(out[6:29], o.char.Name)
			s.Char.mu.Unlock()
		}
	}
	s.mu.Unlock()
	if out == nil {
		return nil
	}
	_, err := sess.conn.Write(out)
	return err
}
