package main

import (
	"net"
	"testing"
)

func TestEquipAmmo(t *testing.T) {
	old := itemDB
	t.Cleanup(func() { itemDB = old })
	itemDB = map[uint32]itemDef{}
	for id, d := range old {
		itemDB[id] = d
	}
	itemDB[13200] = itemDef{AegisName: "Bullet", Name: "Bullet", Type: itAmmo, Loc: eqpAmmo, Atk: 10, Weight: 1}
	itemDB[13201] = itemDef{AegisName: "Silver_Bullet", Name: "Silver Bullet", Type: itAmmo, Loc: eqpAmmo, Atk: 15, Weight: 1}

	s := NewMapServer(NewCharServer(nil))
	srv, cli := net.Pipe()
	defer cli.Close()
	c := &Character{AccountID: 2000000, BaseLevel: 10, Str: 1, Agi: 1, Vit: 1, Int: 1, Dex: 1, Luk: 1,
		Items: []Item{{ID: 13200, Amount: 100, Identify: 1}, {ID: 13201, Amount: 50, Identify: 1}}}
	sess := &mapSession{conn: srv, char: c}

	// equipping ammo: the icon, ZC_EQUIP_ARROW with its index and "ammunition equipped"; no wear ack
	go s.equip(sess, 2, eqpAmmo)
	b := read(t, cli, 29+4+4)
	if le.Uint16(b) != 0x0983 || le.Uint16(b[2:]) != efstEquipArrow || le.Uint32(b[4:]) != 2000000 || b[8] != 1 {
		t.Fatalf("icon % x", b[:29])
	}
	if le.Uint16(b[29:]) != 0x013c || le.Uint16(b[31:]) != 2 || le.Uint16(b[33:]) != 0x013b || le.Uint16(b[35:]) != arrowFailSuccess {
		t.Fatalf("arrow % x", b[29:])
	}
	if c.Items[0].Equip != eqpAmmo {
		t.Fatalf("equip %x", c.Items[0].Equip)
	}
	// other ammo takes the slot
	go s.equip(sess, 3, eqpAmmo)
	if b := read(t, cli, 9); le.Uint16(b) != 0x099a || le.Uint16(b[2:]) != 2 {
		t.Fatalf("old ammo off % x", b)
	}
	if b := read(t, cli, 37); le.Uint16(b[29:]) != 0x013c || le.Uint16(b[31:]) != 3 {
		t.Fatalf("new ammo % x", b)
	}
	if c.Items[0].Equip != 0 || c.Items[1].Equip != eqpAmmo {
		t.Fatalf("equips %x %x", c.Items[0].Equip, c.Items[1].Equip)
	}

	// the inventory list shows it equipped, after the normal items
	inv := inventoryPackets(c)
	at := -1
	for i := 0; i+1 < len(inv); i++ {
		if le.Uint16(inv[i:]) == 0x013c && le.Uint16(inv[i+2:]) == 3 {
			at = i
		}
	}
	if at < 0 || le.Uint16(inv[6:]) != 0x0b09 || at < 6+int(le.Uint16(inv[8:])) {
		t.Fatalf("no ZC_EQUIP_ARROW after the normal list: % x", inv)
	}

	// taking it off removes the icon
	go s.unequip(sess, 3)
	b = read(t, cli, 9)
	if le.Uint16(b) != 0x099a || le.Uint32(b[4:]) != eqpAmmo {
		t.Fatalf("takeoff % x", b)
	}
	st := read(t, cli, len(zcStatus(c)))
	if le.Uint16(st) != 0x00bd {
		t.Fatalf("status % x", st[:2])
	}
	if b := read(t, cli, 9); le.Uint16(b) != 0x0196 || le.Uint16(b[2:]) != efstEquipArrow || b[8] != 0 {
		t.Fatalf("icon off % x", b)
	}
}
