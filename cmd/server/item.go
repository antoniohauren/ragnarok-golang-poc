package main

import "encoding/binary"

// Equip location bits, rathena pc.hpp enum equip_pos.
const (
	eqpHeadLow = 0x0001
	eqpHandR   = 0x0002
	eqpGarment = 0x0004
	eqpArmor   = 0x0010
	eqpHandL   = 0x0020
	eqpShoes   = 0x0040
	eqpHeadTop = 0x0100
	eqpHeadMid = 0x0200
)

// Client item types (rathena itemdb.hpp item_types as sent by clif itemtype()).
const (
	itArmor  = 4
	itWeapon = 5
)

type itemDef struct {
	Name     string
	Type     byte
	Loc      uint32 // where it can be worn
	Look     uint16 // weapon subtype or headgear/shield view id
	Atk, Def int
	Weight   int // tenths, like maxWeight
}

// itemDB holds a few novice items, values from rathena db/re/item_db_equip.yml.
// shortcut: hardcoded equipment only (no cards, refine, consumables); load the yml when more items are needed.
var itemDB = map[uint32]itemDef{
	1201: {"Knife", itWeapon, eqpHandR, 1, 17, 0, 400},
	1207: {"Main Gauche", itWeapon, eqpHandR, 1, 43, 0, 600},
	1213: {"Dagger", itWeapon, eqpHandR, 1, 73, 0, 600},
	1101: {"Sword", itWeapon, eqpHandR, 2, 25, 0, 500},
	2101: {"Guard", itArmor, eqpHandL, 1, 0, 20, 300},
	2220: {"Hat", itArmor, eqpHeadTop, 16, 0, 2, 200},
	2301: {"Cotton Shirt", itArmor, eqpArmor, 0, 0, 10, 100},
	2401: {"Sandals", itArmor, eqpShoes, 0, 0, 5, 200},
	2501: {"Hood", itArmor, eqpGarment, 0, 0, 4, 200},
}

const maxInventory = 100

// Item is one inventory entry; its client index is its slice index + 2.
type Item struct {
	ID    uint32
	Equip uint32 // location it is worn at, 0 = not worn
}

// equipBonus sums ATK and DEF of worn items.
func equipBonus(c *Character) (atk, def int) {
	for _, it := range c.Items {
		if it.Equip != 0 {
			atk += itemDB[it.ID].Atk
			def += itemDB[it.ID].Def
		}
	}
	return
}

func weight(c *Character) int32 {
	w := 0
	for _, it := range c.Items {
		w += itemDB[it.ID].Weight
	}
	return int32(w)
}

// look is the sprite value of what is worn at loc, like rathena update_look:
// weapons go by item ID (none in itemDB has a view id), shields and headgear by view id.
func look(c *Character, loc uint32) uint32 {
	for _, it := range c.Items {
		if it.Equip&loc != 0 {
			if itemDB[it.ID].Type == itWeapon {
				return it.ID
			}
			return uint32(itemDB[it.ID].Look)
		}
	}
	return 0
}

// inventoryPackets is clif_inventorylist: ZC_INVENTORY_START, ZC_EQUIPMENT_ITEMLIST (0xb39), ZC_INVENTORY_END.
func inventoryPackets(c *Character) []byte {
	le := binary.LittleEndian
	out := []byte{0x08, 0x0b, 6, 0, 0, 0} // start: len 6, invType 0, empty name
	if len(c.Items) > 0 {
		list := make([]byte, 5, 5+68*len(c.Items))
		le.PutUint16(list, 0x0b39)
		for i, it := range c.Items {
			def := itemDB[it.ID]
			e := make([]byte, 68) // EQUIPITEM_INFO
			le.PutUint16(e, uint16(i+2))
			le.PutUint32(e[2:], it.ID)
			e[6] = def.Type
			le.PutUint32(e[7:], def.Loc)
			le.PutUint32(e[11:], it.Equip)
			// 15 cards, 31 expire, 35 bind: 0
			le.PutUint16(e[37:], def.Look)
			// 39 option count + options, 65 refine, 66 grade: 0
			e[67] = 1 // identified
			list = append(list, e...)
		}
		le.PutUint16(list[2:], uint16(len(list)))
		out = append(out, list...)
	}
	return append(out, 0x0b, 0x0b, 0, 0) // end: invType 0, flag 0
}

// pickupAck is ZC_ITEM_PICKUP_ACK (0xb41) telling the client item i was added.
func pickupAck(c *Character, i int) []byte {
	le := binary.LittleEndian
	it, def := c.Items[i], itemDB[c.Items[i].ID]
	b := make([]byte, 70)
	le.PutUint16(b, 0x0b41)
	le.PutUint16(b[2:], uint16(i+2))
	le.PutUint16(b[4:], 1)
	le.PutUint32(b[6:], it.ID)
	b[10] = 1 // identified
	// 11 damaged, 12 cards: 0
	le.PutUint32(b[28:], def.Loc)
	b[32] = def.Type
	// 33 result 0 = ok, 34 expire, 38 bind, 40 options, 65 favorite: 0
	le.PutUint16(b[66:], def.Look)
	return b
}

// spriteChange is ZC_SPRITE_CHANGE2 (0x1d7, 15 bytes: val/val2 are uint32 since 2018) for whatever loc touches; nil if it has no sprite.
func spriteChange(c *Character, loc uint32) []byte {
	var typ byte
	var val, val2 uint32
	switch {
	case loc&(eqpHandR|eqpHandL) != 0:
		typ, val, val2 = 2, look(c, eqpHandR), look(c, eqpHandL) // LOOK_WEAPON carries weapon and shield
	case loc&eqpHeadLow != 0:
		typ, val = 3, look(c, eqpHeadLow)
	case loc&eqpHeadTop != 0:
		typ, val = 4, look(c, eqpHeadTop)
	case loc&eqpHeadMid != 0:
		typ, val = 5, look(c, eqpHeadMid)
	default:
		return nil
	}
	b := make([]byte, 15)
	binary.LittleEndian.PutUint16(b, 0x01d7)
	binary.LittleEndian.PutUint32(b[2:], c.AccountID)
	b[6] = typ
	binary.LittleEndian.PutUint32(b[7:], val)
	binary.LittleEndian.PutUint32(b[11:], val2)
	return b
}

// takeoffAck is ZC_REQ_TAKEOFF_EQUIP_ACK (0x99a).
func takeoffAck(idx int, loc uint32, ok bool) []byte {
	b := make([]byte, 9)
	binary.LittleEndian.PutUint16(b, 0x099a)
	binary.LittleEndian.PutUint16(b[2:], uint16(idx))
	binary.LittleEndian.PutUint32(b[4:], loc)
	if !ok {
		b[8] = 1
	}
	return b
}

// equip handles CZ_REQ_WEAR_EQUIP: wears item idx, taking off whatever sits at the same location.
func (s *MapServer) equip(sess *mapSession, idx int, want uint32) error {
	le := binary.LittleEndian
	s.Char.mu.Lock()
	c := sess.char
	ack := make([]byte, 11) // ZC_REQ_WEAR_EQUIP_ACK
	le.PutUint16(ack, 0x0999)
	le.PutUint16(ack[2:], uint16(idx))
	var out, sprite []byte
	i := idx - 2
	if i < 0 || i >= len(c.Items) || itemDB[c.Items[i].ID].Loc&want == 0 {
		ack[10] = 2 // ITEM_EQUIP_ACK_FAIL
		out = ack
	} else {
		def := itemDB[c.Items[i].ID]
		pos := def.Loc & want
		for j := range c.Items {
			if j != i && c.Items[j].Equip&pos != 0 {
				out = append(out, takeoffAck(j+2, c.Items[j].Equip, true)...)
				c.Items[j].Equip = 0
			}
		}
		c.Items[i].Equip = pos
		le.PutUint32(ack[4:], pos)
		le.PutUint16(ack[8:], def.Look)
		out = append(out, ack...)
		out = append(out, zcStatus(c)...)
		sprite = spriteChange(c, pos)
	}
	s.Char.mu.Unlock()
	return s.sendWithSprite(sess, out, sprite)
}

// unequip handles CZ_REQ_TAKEOFF_EQUIP.
func (s *MapServer) unequip(sess *mapSession, idx int) error {
	s.Char.mu.Lock()
	c := sess.char
	var out, sprite []byte
	i := idx - 2
	if i < 0 || i >= len(c.Items) || c.Items[i].Equip == 0 {
		out = takeoffAck(idx, 0, false)
	} else {
		pos := c.Items[i].Equip
		c.Items[i].Equip = 0
		out = append(takeoffAck(idx, pos, true), zcStatus(c)...)
		sprite = spriteChange(c, pos)
	}
	s.Char.mu.Unlock()
	return s.sendWithSprite(sess, out, sprite)
}

func (s *MapServer) sendWithSprite(sess *mapSession, out, sprite []byte) error {
	_, err := sess.conn.Write(append(out, sprite...))
	if sprite != nil {
		s.broadcast(sess, sprite)
	}
	return err
}
