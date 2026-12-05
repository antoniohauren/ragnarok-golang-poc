package main

import "encoding/binary"

const (
	maxInventory = 100   // rathena MAX_INVENTORY: entries, a stack counts once
	maxAmount    = 30000 // rathena MAX_AMOUNT per stack
)

// Item is one inventory entry; its client index is its slice index + 2. Like rathena's inventory array, an entry
// whose ID is 0 is an empty slot, so removing an item does not move the ones after it.
type Item struct {
	ID       uint32
	Amount   int    // stack size; 1 for equipment
	Equip    uint32 // location it is worn at, 0 = not worn
	Refine   byte
	Cards    [4]uint32
	Identify byte
	// extra holds the inventory columns this server does not use (invExtraColumns), comma-joined as read,
	// so a save writes back what rathena stored; empty for items made here.
	extra string
}

// newItem is a fresh, identified item as rathena's @item makes it.
func newItem(id uint32, amount int) Item {
	return Item{ID: id, Amount: amount, Identify: 1}
}

func weight(c *Character) int32 {
	w := 0
	for _, it := range c.Items {
		w += itemDB[it.ID].Weight * max(it.Amount, 1)
	}
	return int32(w)
}

// look is the sprite value of what is worn at loc, like rathena update_look and clif_get_weapon_view:
// weapons show their view id or else their item ID; shields and headgear their view id.
func look(c *Character, loc uint32) uint32 {
	for _, it := range c.Items {
		if it.Equip&loc != 0 {
			def := itemDB[it.ID]
			if def.clientType() == itWeapon && def.View == 0 {
				return it.ID
			}
			return uint32(def.View)
		}
	}
	return 0
}

// spriteNumber is the view id sent with equipment in item packets, only for locations that have a sprite.
func spriteNumber(def itemDef) uint16 {
	if def.Loc&eqpVisible != 0 {
		return def.View
	}
	return 0
}

func putCards(b []byte, it Item) {
	for k, card := range it.Cards {
		binary.LittleEndian.PutUint32(b[4*k:], card)
	}
}

// inventoryPackets is clif_inventorylist: ZC_INVENTORY_START, ZC_INVENTORY_ITEMLIST_NORMAL_V5 (0xb09) for stackable
// items, ZC_INVENTORY_ITEMLIST_EQUIP_V6 (0xb39) for equipment, ZC_INVENTORY_END.
func inventoryPackets(c *Character) []byte {
	le := binary.LittleEndian
	out := []byte{0x08, 0x0b, 6, 0, 0, 0} // start: len 6, invType 0, empty name
	normal := []byte{0x09, 0x0b, 0, 0, 0} // invType 0
	equip := []byte{0x39, 0x0b, 0, 0, 0}
	for i, it := range c.Items {
		if it.ID == 0 {
			continue
		}
		def := itemDB[it.ID]
		if def.stackable() {
			e := make([]byte, 34) // NORMALITEM_INFO
			le.PutUint16(e, uint16(i+2))
			le.PutUint32(e[2:], it.ID)
			e[6] = def.clientType()
			le.PutUint16(e[7:], uint16(it.Amount))
			le.PutUint32(e[9:], def.Loc) // WearState carries where it can go, e.g. arrows
			putCards(e[13:], it)
			// 29 expire: 0
			e[33] = it.Identify & 1
			normal = append(normal, e...)
			continue
		}
		e := make([]byte, 68) // EQUIPITEM_INFO
		le.PutUint16(e, uint16(i+2))
		le.PutUint32(e[2:], it.ID)
		e[6] = def.clientType()
		le.PutUint32(e[7:], def.Loc)
		le.PutUint32(e[11:], it.Equip)
		putCards(e[15:], it)
		// 31 expire, 35 bind: 0
		le.PutUint16(e[37:], spriteNumber(def))
		// 39 option count + options: 0
		e[65] = it.Refine
		// 66 grade: 0
		e[67] = it.Identify & 1
		equip = append(equip, e...)
	}
	if len(normal) > 5 {
		le.PutUint16(normal[2:], uint16(len(normal)))
		out = append(out, normal...)
	}
	for i, it := range c.Items { // clif_inventorylist: the equipped ammo comes after the normal items
		if it.ID != 0 && it.Equip&eqpAmmo != 0 {
			out = append(out, arrowEquip(c.AccountID, i+2)...)
		}
	}
	if len(equip) > 5 {
		le.PutUint16(equip[2:], uint16(len(equip)))
		out = append(out, equip...)
	}
	return append(out, 0x0b, 0x0b, 0, 0) // end: invType 0, flag 0
}

// efstEquipArrow is EFST_CLIENT_ONLY_EQUIP_ARROW, the status icon 2012-11+ clients show for equipped ammo.
const efstEquipArrow = 695

// Ammo results of ZC_ACTION_FAILURE (rathena e_action_failure).
const arrowFailSuccess = 3 // ARROWFAIL_SUCCESS: "the ammunition has been equipped"

// arrowEquip is clif_arrowequip: the ammo icon and ZC_EQUIP_ARROW (0x13c) with the ammo's inventory index.
// Ammo is not shown on the character, only in the equipment window's ammo slot.
func arrowEquip(aid uint32, idx int) []byte {
	b := statusIcon(efstEquipArrow, aid, true)
	p := make([]byte, 4)
	binary.LittleEndian.PutUint16(p, 0x013c)
	binary.LittleEndian.PutUint16(p[2:], uint16(idx))
	return append(b, p...)
}

// actionFailure is ZC_ACTION_FAILURE (0x13b): an ammo message (clif_arrow_fail).
func actionFailure(typ uint16) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint16(b, 0x013b)
	binary.LittleEndian.PutUint16(b[2:], typ)
	return b
}

// statusIcon is clif_status_change for an icon with no duration: ZC_MSG_STATE_CHANGE3 (0x983, display_status_timers
// on, an infinite tick sent as 9999) to show it, ZC_MSG_STATE_CHANGE (0x196) to remove it.
func statusIcon(typ uint16, id uint32, on bool) []byte {
	le := binary.LittleEndian
	if !on {
		b := make([]byte, 9)
		le.PutUint16(b, 0x0196)
		le.PutUint16(b[2:], typ)
		le.PutUint32(b[4:], id)
		return b
	}
	b := make([]byte, 29)
	le.PutUint16(b, 0x0983)
	le.PutUint16(b[2:], typ)
	le.PutUint32(b[4:], id)
	b[8] = 1
	le.PutUint32(b[9:], 9999)  // total
	le.PutUint32(b[13:], 9999) // remaining
	// 17 val1, 21 val2, 25 val3: 0
	return b
}

// pickupAck is ZC_ITEM_PICKUP_ACK_V7 (0xb41) telling the client amount of item i were added.
func pickupAck(c *Character, i, amount int) []byte {
	le := binary.LittleEndian
	it, def := c.Items[i], itemDB[c.Items[i].ID]
	b := make([]byte, 70)
	le.PutUint16(b, 0x0b41)
	le.PutUint16(b[2:], uint16(i+2))
	le.PutUint16(b[4:], uint16(amount))
	le.PutUint32(b[6:], it.ID)
	b[10] = it.Identify & 1
	// 11 damaged: 0
	putCards(b[12:], it)
	le.PutUint32(b[28:], def.Loc)
	b[32] = def.clientType()
	// 33 result 0 = ok, 34 expire, 38 bind, 40 options, 65 favorite: 0
	le.PutUint16(b[66:], def.View)
	b[68] = it.Refine
	// 69 grade: 0
	return b
}

// addItem puts amount of id in c's inventory like pc_additem: stackable items join an existing stack,
// equipment takes one entry each. It returns the pickup packets and how many were added.
// shortcut: no weight limit yet.
func addItem(c *Character, id uint32, amount int) (out []byte, added int) {
	if itemDB[id].stackable() {
		for i := range c.Items {
			it := &c.Items[i]
			if it.ID == id && it.Equip == 0 && it.Cards == [4]uint32{} {
				n := min(amount, maxAmount-it.Amount)
				if n <= 0 {
					return nil, 0
				}
				it.Amount += n
				return pickupAck(c, i, n), n
			}
		}
		i := freeSlot(c)
		if i < 0 {
			return nil, 0
		}
		n := min(amount, maxAmount)
		c.Items[i] = newItem(id, n)
		return pickupAck(c, i, n), n
	}
	for added < amount {
		i := freeSlot(c)
		if i < 0 {
			break
		}
		c.Items[i] = newItem(id, 1)
		out = append(out, pickupAck(c, i, 1)...)
		added++
	}
	return out, added
}

// freeSlot returns the first empty inventory slot, growing c.Items if needed, or -1 when the inventory is full.
func freeSlot(c *Character) int {
	for i, it := range c.Items {
		if it.ID == 0 {
			return i
		}
	}
	if len(c.Items) >= maxInventory {
		return -1
	}
	c.Items = append(c.Items, Item{})
	return len(c.Items) - 1
}

// removeItem takes amount of item i away like pc_delitem, emptying the slot when none are left.
func removeItem(c *Character, i, amount int) {
	c.Items[i].Amount -= amount
	if c.Items[i].Amount <= 0 {
		c.Items[i] = Item{}
		for len(c.Items) > 0 && c.Items[len(c.Items)-1].ID == 0 {
			c.Items = c.Items[:len(c.Items)-1]
		}
	}
}

// useItemAck is ZC_USE_ITEM_ACK2 (0x1c8): amount is what is left of item i.
func useItemAck(c *Character, i int, id uint32, amount int, ok bool) []byte {
	b := make([]byte, 15)
	binary.LittleEndian.PutUint16(b, 0x01c8)
	binary.LittleEndian.PutUint16(b[2:], uint16(i+2))
	binary.LittleEndian.PutUint32(b[4:], id)
	binary.LittleEndian.PutUint32(b[8:], c.AccountID)
	binary.LittleEndian.PutUint16(b[12:], uint16(amount))
	if ok {
		b[14] = 1
	}
	return b
}

// useItem handles CZ_USE_ITEM2 like pc_useitem: consumes one and runs its effect.
// shortcut: only items whose script is a plain itemheal work (potions, herbs, fruits); others are refused,
// and there is no item use delay (battle_config item_use_interval) yet.
func (s *MapServer) useItem(sess *mapSession, idx int) error {
	s.Char.mu.Lock()
	c := sess.char
	i := idx - 2
	var it Item
	if i >= 0 && i < len(c.Items) {
		it = c.Items[i]
	}
	def := itemDB[it.ID]
	if it.ID == 0 || it.Amount <= 0 || !def.Heal.On || c.HP <= 0 {
		s.Char.mu.Unlock()
		_, err := sess.conn.Write(useItemAck(c, i, it.ID, 0, false))
		return err
	}
	ack := useItemAck(c, i, it.ID, it.Amount-1, true)
	removeItem(c, i, 1)
	out := append([]byte(nil), ack...)
	hp, sp := def.Heal.roll()
	hp, sp = itemHealBonus(c, hp, sp)
	if hp > 0 && c.HP < c.MaxHP {
		c.HP = min(c.HP+int64(hp), c.MaxHP)
		out = append(out, parChange(spHP, int32(c.HP))...)
	}
	if sp > 0 && c.SP < c.MaxSP {
		c.SP = min(c.SP+int64(sp), c.MaxSP)
		out = append(out, parChange(spSP, int32(c.SP))...)
	}
	out = append(out, parChange(spWeight, weight(c))...)
	s.Char.mu.Unlock()
	_, err := sess.conn.Write(out)
	s.broadcast(sess, ack) // others see the potion effect
	return err
}

// itemHealBonus is pc_itemheal without skills and item bonuses: VIT and INT add 2% each to HP and SP healing.
func itemHealBonus(c *Character, hp, sp int) (int, int) {
	return hp * (100 + 2*int(c.Vit)) / 100, sp * (100 + 2*int(c.Int)) / 100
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
	case loc&eqpGarment != 0:
		typ, val = 12, look(c, eqpGarment) // LOOK_ROBE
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
// shortcut: checks only the location and EquipLevelMin; rathena also checks job, gender and more (pc_isequip).
func (s *MapServer) equip(sess *mapSession, idx int, want uint32) error {
	le := binary.LittleEndian
	s.Char.mu.Lock()
	c := sess.char
	ack := make([]byte, 11) // ZC_REQ_WEAR_EQUIP_ACK
	le.PutUint16(ack, 0x0999)
	le.PutUint16(ack[2:], uint16(idx))
	var out, sprite []byte
	i := idx - 2
	switch {
	case i < 0 || i >= len(c.Items) || itemDB[c.Items[i].ID].Loc&want == 0:
		ack[10] = 2 // ITEM_EQUIP_ACK_FAIL
		out = ack
	case int(c.BaseLevel) < itemDB[c.Items[i].ID].EquipLevel:
		ack[10] = 1 // ITEM_EQUIP_ACK_FAILLEVEL
		out = ack
	default:
		def := itemDB[c.Items[i].ID]
		pos := def.Loc & want
		for j := range c.Items {
			if j != i && c.Items[j].Equip&pos != 0 {
				out = append(out, takeoffAck(j+2, c.Items[j].Equip, true)...)
				c.Items[j].Equip = 0
			}
		}
		c.Items[i].Equip = pos
		if pos == eqpAmmo { // pc_equipitem: ammo gets clif_arrowequip and clif_arrow_fail(ARROWFAIL_SUCCESS), no ack
			out = append(out, arrowEquip(c.AccountID, idx)...)
			out = append(out, actionFailure(arrowFailSuccess)...)
			break
		}
		le.PutUint32(ack[4:], pos)
		le.PutUint16(ack[8:], spriteNumber(def))
		out = append(out, ack...)
		out = append(out, zcStatus(c)...)
		if def.Type == itWeapon { // the reach may change (clif_attackrange)
			out = append(out, attackRange(calcStatus(c).attackRange)...)
		}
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
		if pos&eqpAmmo != 0 { // pc_unequipitem: the ammo icon goes away
			out = append(out, statusIcon(efstEquipArrow, c.AccountID, false)...)
		}
		if itemDB[c.Items[i].ID].Type == itWeapon {
			out = append(out, attackRange(calcStatus(c).attackRange)...)
		}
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
