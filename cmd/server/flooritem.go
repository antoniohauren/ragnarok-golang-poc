package main

import (
	"encoding/binary"
	"sort"
	"strings"
	"time"
)

// battle_config drops.conf defaults.
const (
	flooritemLifetime    = 60 * time.Second // flooritem_lifetime
	firstAttackLootBonus = 30               // first_attack_loot_bonus, percent of the total damage
	pickupRange          = 2                // pc_takeitem: check_distance_bl(fitem, sd, 2)
	failPickup           = 6                // ADDITEM_REFUSED_TIME, what clif_parse_TakeItem answers on failure
	failOverweight       = 2                // ADDITEM_OVERWEIGHT
	failOverItem         = 4                // ADDITEM_OVERITEM: no free inventory slot
	failOverAmount       = 5                // ADDITEM_OVERAMOUNT: the stack would pass MAX_AMOUNT
	dmgPickupItem        = 1                // DMG_PICKUP_ITEM, the ZC_NOTIFY_ACT pickup animation
)

// lootTimes are battle_config item_first/second/third_get_time and, for boss and MVP drops, the mvp_ ones:
// how long only the top, then the top two, then the top three attackers can pick an item up.
var (
	lootTimes    = [3]time.Duration{3000 * time.Millisecond, 2000 * time.Millisecond, 2000 * time.Millisecond}
	mvpLootTimes = [3]time.Duration{10000 * time.Millisecond, 10000 * time.Millisecond, 2000 * time.Millisecond}
)

// floorItem is an item on the ground (flooritem_data), guarded by MapServer.mu.
type floorItem struct {
	ID         uint32
	Map        string
	X, Y       int
	SubX, SubY byte
	Item       Item
	owners     [3]uint32    // char IDs with loot priority: top, second and third attacker
	getAt      [3]time.Time // until when only the first 1, 2, 3 owners may take it
	expireAt   time.Time
}

// rathena dirx/diry, by direction (0 north, counterclockwise).
var dirX, dirY = [8]int{0, -1, -1, -1, 0, 1, 1, 1}, [8]int{1, 1, 0, -1, -1, -1, 0, 1}

const (
	dirCenter    = -1
	dirNorth     = 0
	dirWest      = 2
	dirSouthEast = 5
)

// dropItems is mob_dead's item drop: each drop of the monster rolls its rate (mob_getdroprate, with the default
// rates), and what drops lands around the monster (mob_process_drop_list), owned by the top attackers.
// Caller holds s.mu.
// shortcut: no looted items, card/equipment rate groups, pet eggs (pet_create_egg), map drops or autoloot.
func (s *MapServer) dropItems(mb *mob, mapName string, x, y int) {
	d := mb.def()
	owners := s.lootOwners(mb, mapName)
	times := lootTimes
	if d.MVP || mb.Spawn.Boss {
		times = mvpLootTimes
	}
	m := lookupMap(mapName)
	dir := dirCenter
	for _, drop := range d.Drops {
		id, ok := itemByName[strings.ToLower(drop.Item)]
		def, known := itemDB[id]
		if !ok || !known || def.Type == itPetEgg {
			continue
		}
		rate := min(max(drop.Rate, 1), 10000)
		if rng(10000) >= rate {
			continue
		}
		it := newItem(id, 1)
		if !def.stackable() {
			it.Identify = 0 // itemdb_isidentified: equipment drops unidentified
		}
		fx, fy := dropCell(m, x, y, dir)
		fi := &floorItem{ID: s.nextObjID, Map: mapName, X: fx, Y: fy, Item: it, owners: owners,
			SubX: byte(1+rng(4)) * 3, SubY: byte(1+rng(4)) * 3}
		s.nextObjID++
		now := time.Now()
		fi.getAt[0] = now.Add(times[0])
		fi.getAt[1] = fi.getAt[0].Add(times[1])
		fi.getAt[2] = fi.getAt[1].Add(times[2])
		fi.expireAt = now.Add(flooritemLifetime)
		s.items[fi.ID] = fi
		// clif_dropflooritem to the area; the ones who see it now will not get ZC_ITEM_ENTRY again
		for sess := range s.sessions {
			if sess.char.Map == mapName && !sess.warping && s.inSight(sess, fx, fy) {
				sess.conn.Write(dropFloorItem(fi))
				if sess.seen == nil {
					sess.seen = map[uint32]bool{}
				}
				sess.seen[fi.ID] = true
			}
		}
		// the drops after the first go around it: SE, W, N, SE, ...
		switch dir {
		case dirCenter, dirNorth:
			dir = dirSouthEast
		case dirSouthEast:
			dir = dirWest
		default:
			dir = dirNorth
		}
	}
}

// dropCell is map_addflooritem's cell: the monster's cell, or the one next to it in dir, or if that one cannot
// be walked on a random walkable cell around it.
// shortcut: cells are not checked for units standing on them.
func dropCell(m *gameMap, x, y, dir int) (int, int) {
	if dir == dirCenter {
		return x, y
	}
	x, y = x+dirX[dir], y+dirY[dir]
	if m == nil || m.walkable(x, y) {
		return x, y
	}
	var free [][2]int
	for dy := -1; dy <= 1; dy++ {
		for dx := -1; dx <= 1; dx++ {
			if m.walkable(x+dx, y+dy) {
				free = append(free, [2]int{x + dx, y + dy})
			}
		}
	}
	if len(free) == 0 {
		return x - dirX[dir], y - dirY[dir]
	}
	c := free[rng(len(free))]
	return c[0], c[1]
}

// lootOwners is mob_dead's loot priority: the damage log's players on the map, the first attacker counting 30%
// of the total damage extra, sorted by damage; the top three get priority. Caller holds s.mu.
func (s *MapServer) lootOwners(mb *mob, mapName string) (owners [3]uint32) {
	sessions, dmg := s.attackers(mb, mapName)
	if len(sessions) == 0 {
		return
	}
	total := 0
	for _, e := range mb.dmgLog {
		total += e.dmg
	}
	type entry struct {
		charID uint32
		dmg    int
	}
	list := make([]entry, len(sessions))
	for i, sess := range sessions {
		list[i] = entry{sess.char.ID, dmg[i]}
	}
	list[0].dmg += total * firstAttackLootBonus / 100
	sort.SliceStable(list, func(i, j int) bool { return list[i].dmg > list[j].dmg })
	for i := 0; i < len(list) && i < 3; i++ {
		owners[i] = list[i].charID
	}
	return owners
}

// inSight tells whether (x, y) is within sess's view. Caller holds s.mu.
func (s *MapServer) inSight(sess *mapSession, x, y int) bool {
	px, py := sess.pos()
	return abs(px-x) <= areaSize && abs(py-y) <= areaSize
}

// itemViewPackets is viewPackets for floor items: ZC_ITEM_ENTRY for those that came into sight, ZC_ITEM_DISAPPEAR
// for those that left it. Caller holds s.mu.
func (s *MapServer) itemViewPackets(sess *mapSession) []byte {
	var out []byte
	for _, fi := range s.items {
		if fi.Map != sess.char.Map {
			continue
		}
		in := s.inSight(sess, fi.X, fi.Y)
		switch {
		case in && !sess.seen[fi.ID]:
			out = append(out, itemEntry(fi)...)
			sess.seen[fi.ID] = true
		case !in && sess.seen[fi.ID]:
			out = append(out, itemDisappear(fi.ID)...)
			delete(sess.seen, fi.ID)
		}
	}
	return out
}

// expireItems removes the floor items whose lifetime is over (map_clearflooritem_timer). Caller holds s.mu.
func (s *MapServer) expireItems(now time.Time) {
	for id, fi := range s.items {
		if now.Before(fi.expireAt) {
			continue
		}
		s.clearItem(fi)
		delete(s.items, id)
	}
}

// clearItem tells whoever sees the item that it is gone (clif_clearflooritem). Caller holds s.mu.
func (s *MapServer) clearItem(fi *floorItem) {
	b := itemDisappear(fi.ID)
	for sess := range s.sessions {
		if sess.seen[fi.ID] {
			sess.conn.Write(b)
			delete(sess.seen, fi.ID)
		}
	}
}

// pickup handles CZ_ITEM_PICKUP2 like clif_parse_TakeItem and pc_takeitem: an item within 2 cells that the player
// has the right to take yet goes to the inventory, with the pickup animation for everyone around.
// shortcut: no parties (party_share_loot).
func (s *MapServer) pickup(sess *mapSession, id uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fi := s.items[id]
	if fi == nil || fi.Map != sess.char.Map || sess.warping || sess.dead {
		_, err := sess.conn.Write(pickupFail(failPickup))
		return err
	}
	x, y := sess.pos()
	if abs(x-fi.X) > pickupRange || abs(y-fi.Y) > pickupRange || !fi.canTake(sess.char.ID, time.Now()) {
		_, err := sess.conn.Write(pickupFail(failPickup))
		return err
	}
	s.Char.mu.Lock()
	c := sess.char
	def := itemDB[fi.Item.ID]
	var out []byte
	if fail := canAdd(c, fi.Item); fail != 0 {
		s.Char.mu.Unlock()
		_, err := sess.conn.Write(pickupFail(fail)) // the item stays on the ground
		return err
	}
	out = addFloorItem(c, fi.Item, def)
	out = append(out, parChange(spWeight, weight(c))...)
	s.Char.mu.Unlock()

	sess.stopAttack()
	act := notifyAct(c.AccountID, fi.ID, s.tick(), 0, 0, 0, dmgPickupItem)
	binary.LittleEndian.PutUint16(act[27:], 0) // no hits
	_, err := sess.conn.Write(append(out, act...))
	s.broadcastLocked(sess, act)
	s.clearItem(fi)
	delete(s.items, fi.ID)
	return err
}

// canTake is pc_takeitem's loot priority: the top attacker (or anyone, for items without owners) at once, the
// second after the first's time, the third after the second's, everyone else after the third's.
func (fi *floorItem) canTake(charID uint32, now time.Time) bool {
	switch {
	case fi.owners[0] == 0 || fi.owners[0] == charID:
		return true
	case fi.owners[1] == charID:
		return !now.Before(fi.getAt[0])
	case fi.owners[2] == charID:
		return !now.Before(fi.getAt[1])
	}
	return !now.Before(fi.getAt[2])
}

// canAdd is pc_checkadditem plus the weight check of pc_additem: 0 if it fits, else the ADDITEM_* failure.
func canAdd(c *Character, it Item) byte {
	def := itemDB[it.ID]
	if weight(c)+int32(def.Weight*it.Amount) > maxWeight(c) {
		return failOverweight
	}
	if def.stackable() {
		for _, have := range c.Items {
			if have.ID == it.ID && have.Equip == 0 && have.Cards == it.Cards && have.Identify == it.Identify {
				if have.Amount+it.Amount > maxAmount {
					return failOverAmount
				}
				return 0
			}
		}
	}
	for _, have := range c.Items {
		if have.ID == 0 {
			return 0
		}
	}
	if len(c.Items) >= maxInventory {
		return failOverItem
	}
	return 0
}

// addFloorItem puts a floor item in the inventory as it is (identified or not), after canAdd said it fits.
func addFloorItem(c *Character, it Item, def itemDef) []byte {
	if def.stackable() {
		for i := range c.Items {
			have := &c.Items[i]
			if have.ID == it.ID && have.Equip == 0 && have.Cards == it.Cards && have.Identify == it.Identify {
				have.Amount += it.Amount
				return pickupAck(c, i, it.Amount)
			}
		}
	}
	i := freeSlot(c)
	c.Items[i] = it
	return pickupAck(c, i, it.Amount)
}

// pickupFail is ZC_ITEM_PICKUP_ACK_V7 (0xb41) with a failure result, as clif_additem sends it.
func pickupFail(result byte) []byte {
	b := make([]byte, 70)
	binary.LittleEndian.PutUint16(b, 0x0b41)
	binary.LittleEndian.PutUint16(b[2:], 2) // client_index(0)
	b[33] = result
	return b
}

// dropFloorItem is ZC_ITEM_FALL_ENTRY (0xadd, packet_dropflooritem): an item falls to the ground.
func dropFloorItem(fi *floorItem) []byte {
	le := binary.LittleEndian
	b := make([]byte, 24)
	le.PutUint16(b, 0x0add)
	le.PutUint32(b[2:], fi.ID)
	le.PutUint32(b[6:], fi.Item.ID)
	le.PutUint16(b[10:], uint16(itemDB[fi.Item.ID].clientType()))
	b[12] = fi.Item.Identify & 1
	le.PutUint16(b[13:], uint16(fi.X))
	le.PutUint16(b[15:], uint16(fi.Y))
	b[17], b[18] = fi.SubX, fi.SubY
	le.PutUint16(b[19:], uint16(fi.Item.Amount))
	// 21 showdropeffect, 22 dropeffectmode: 0
	return b
}

// itemEntry is ZC_ITEM_ENTRY (0x9d): an item already on the ground comes into sight.
func itemEntry(fi *floorItem) []byte {
	le := binary.LittleEndian
	b := make([]byte, 19)
	le.PutUint16(b, 0x009d)
	le.PutUint32(b[2:], fi.ID)
	le.PutUint32(b[6:], fi.Item.ID)
	b[10] = fi.Item.Identify & 1
	le.PutUint16(b[11:], uint16(fi.X))
	le.PutUint16(b[13:], uint16(fi.Y))
	le.PutUint16(b[15:], uint16(fi.Item.Amount))
	b[17], b[18] = fi.SubX, fi.SubY
	return b
}

// itemDisappear is ZC_ITEM_DISAPPEAR (0xa1).
func itemDisappear(id uint32) []byte {
	b := make([]byte, 6)
	binary.LittleEndian.PutUint16(b, 0x00a1)
	binary.LittleEndian.PutUint32(b[2:], id)
	return b
}
