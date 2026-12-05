package main

import (
	"io"
	"net"
	"testing"
	"time"
)

func TestGainExp(t *testing.T) {
	c := &Character{AccountID: 2000000, Str: 1, Agi: 1, Vit: 1, Int: 1, Dex: 1, Luk: 1, BaseLevel: 1, JobLevel: 1, HP: 5}
	// novice: 9 base exp to level 2, 16 to 3; 10 job exp to job level 2, 18 to 3
	self, area := gainExp(c, 20, 5)
	// one level per gain: what is left stops one short of the next level (multi_level_up off)
	if c.BaseLevel != 2 || c.BaseExp != 8 || c.StatusPoint != 3 || c.JobLevel != 1 || c.JobExp != 5 {
		t.Fatalf("base: level %d exp %d points %d, job level %d exp %d", c.BaseLevel, c.BaseExp, c.StatusPoint, c.JobLevel, c.JobExp)
	}
	if c.HP != c.MaxHP || c.MaxHP != 45 {
		t.Fatalf("level up heals: hp %d/%d", c.HP, c.MaxHP)
	}
	if len(area) != 10 || le.Uint16(area) != 0x19b || le.Uint32(area[2:]) != 2000000 || le.Uint32(area[6:]) != effectBaseLevelUp {
		t.Fatalf("effect % x", area)
	}
	// the exp shown above the player comes last: base, then job
	tail := self[len(self)-36:]
	if le.Uint16(tail) != 0xacc || le.Uint64(tail[6:]) != 20 || le.Uint16(tail[14:]) != spBaseExp ||
		le.Uint16(tail[18:]) != 0xacc || le.Uint64(tail[24:]) != 5 || le.Uint16(tail[32:]) != spJobExp {
		t.Fatalf("display exp % x", tail)
	}

	_, area = gainExp(c, 3, 30)
	if c.BaseLevel != 2 || c.BaseExp != 11 || c.JobLevel != 2 || c.JobExp != 9 || c.SkillPoint != 1 {
		t.Fatalf("job: base %d/%d, job level %d exp %d skill %d", c.BaseLevel, c.BaseExp, c.JobLevel, c.JobExp, c.SkillPoint)
	}
	if len(area) != 10 || le.Uint32(area[6:]) != effectJobLevelUp {
		t.Fatalf("job effect % x", area)
	}
	c.BaseLevel = 99
	if self, _ := gainExp(c, 100, 0); len(self) != 0 || c.BaseExp != 11 {
		t.Fatalf("max level gains: % x exp %d", self, c.BaseExp)
	}
}

// drained is a session whose client discards everything it is sent.
func drained(t *testing.T, c *Character, x, y int) *mapSession {
	t.Helper()
	srv, cli := net.Pipe()
	t.Cleanup(func() { cli.Close() })
	go io.Copy(io.Discard, cli)
	sess := &mapSession{conn: srv, char: c, seen: map[uint32]bool{}}
	sess.stand(x, y)
	return sess
}

func TestMobRewards(t *testing.T) {
	withMobDB(t, map[int]*mobDef{1002: {Name: "Poring", Level: 1, HP: 4, BaseExp: 8, JobExp: 4,
		Stats: [6]int{1, 1, 1, 1, 1, 1}, ElementLevel: 1,
		Drops: []mobDrop{{"Red_Potion", 10000}, {"Knife", 10000}, {"Hat", 1}}}})
	fixRNG(t) // every roll is 0: everything drops, sub-cells 3
	s := NewMapServer(NewCharServer(nil))
	mb := &mob{ID: 5, Spawn: &mobSpawn{Map: "nowhere", MobID: 1002, Delay1: 5000}, HP: 4}
	mb.standAt(50, 50)
	s.mobs["nowhere"] = []*mob{mb}
	s.nextObjID = 6
	newChar := func(id uint32) *Character {
		return &Character{ID: id, AccountID: 2000000 + id, Map: "nowhere", Str: 1, Agi: 1, Vit: 1, Int: 1, Dex: 1, Luk: 1,
			BaseLevel: 1, JobLevel: 1}
	}
	a, b := drained(t, newChar(1), 50, 51), drained(t, newChar(2), 70, 50)
	s.sessions[a], s.sessions[b] = struct{}{}, struct{}{}

	// a hits first for 1, b finishes it for 3: exp by damage, +25% for the second attacker
	s.damageMob(a, mb, 1)
	s.damageMob(b, mb, 5) // overkill counts as the 3 HP it had
	if !mb.dead || mb.dmgLog != nil {
		t.Fatalf("dead %v log %v", mb.dead, mb.dmgLog)
	}
	// a: 8 * 1/4 * 1.25 = 2.5, b: 8 * 3/4 * 1.25 = 7.5; job 4 -> 1.25 and 3.75
	if a.char.BaseExp != 2 || b.char.BaseExp != 7 || a.char.JobExp != 1 || b.char.JobExp != 3 {
		t.Fatalf("exp a %d/%d b %d/%d", a.char.BaseExp, a.char.JobExp, b.char.BaseExp, b.char.JobExp)
	}

	// the potion on the monster's cell, the knife (unidentified) south-east of it; all rolls of 0 drop the hat too, west
	if len(s.items) != 3 {
		t.Fatalf("%d items on the ground", len(s.items))
	}
	potion, knife, hat := s.items[6], s.items[7], s.items[8]
	if potion.Item.ID != 501 || potion.X != 50 || potion.Y != 50 || potion.Item.Identify != 1 || potion.SubX != 3 ||
		knife.Item.ID != 1201 || knife.X != 51 || knife.Y != 49 || knife.Item.Identify != 0 || hat.X != 49 || hat.Y != 50 {
		t.Fatalf("drops %+v %+v %+v", *potion, *knife, *hat)
	}
	// b did 3 of 4, a 1 plus the 30% first attack bonus (1.2): b has the loot priority
	if potion.owners != [3]uint32{2, 1, 0} {
		t.Fatalf("owners %v", potion.owners)
	}
	// the one who sees it has it marked as seen; b, 20 cells away, does not
	if !a.seen[6] || b.seen[6] {
		t.Fatal("drop sight")
	}

	// a may not take it during b's priority time, and b is too far away
	s.pickup(a, 6)
	if s.items[6] == nil {
		t.Fatal("a took b's item early")
	}
	s.pickup(b, 6)
	if s.items[6] == nil {
		t.Fatal("b picked up from 20 cells away")
	}
	s.mu.Lock()
	b.stand(51, 50)
	s.mu.Unlock()
	s.pickup(b, 6)
	if s.items[6] != nil || len(b.char.Items) != 1 || b.char.Items[0].ID != 501 || a.seen[6] {
		t.Fatalf("b's pickup: items %v, a still sees it %v", b.char.Items, a.seen[6])
	}
	// after the first owner's time, the second may take it
	knife.getAt[0] = time.Now().Add(-time.Second)
	s.pickup(a, 7)
	if s.items[7] != nil || len(a.char.Items) != 1 || a.char.Items[0].Identify != 0 {
		t.Fatalf("a's pickup: %v", a.char.Items)
	}

	// items expire
	s.mu.Lock()
	s.expireItems(time.Now().Add(flooritemLifetime))
	s.mu.Unlock()
	if len(s.items) != 0 {
		t.Fatalf("%d items left after their lifetime", len(s.items))
	}
}

func TestFloorItemView(t *testing.T) {
	s := NewMapServer(NewCharServer(nil))
	sess := &mapSession{char: &Character{Map: "nowhere"}}
	sess.stand(10, 10)
	s.items[9] = &floorItem{ID: 9, Map: "nowhere", X: 20, Y: 12, Item: newItem(501, 3), SubX: 6, SubY: 9,
		expireAt: time.Now().Add(time.Minute)}
	b := s.viewPackets(sess)
	if len(b) != 19 || le.Uint16(b) != 0x9d || le.Uint32(b[2:]) != 9 || le.Uint32(b[6:]) != 501 || b[10] != 1 ||
		le.Uint16(b[11:]) != 20 || le.Uint16(b[13:]) != 12 || le.Uint16(b[15:]) != 3 || b[17] != 6 || b[18] != 9 {
		t.Fatalf("item entry % x", b)
	}
	if b := s.viewPackets(sess); len(b) != 0 {
		t.Fatalf("already seen, sent again: % x", b)
	}
	sess.stand(40, 10)
	if b := s.viewPackets(sess); len(b) != 6 || le.Uint16(b) != 0xa1 || le.Uint32(b[2:]) != 9 {
		t.Fatalf("out of sight % x", b)
	}
	fi := s.items[9]
	if d := dropFloorItem(fi); len(d) != 24 || le.Uint16(d) != 0xadd || le.Uint32(d[6:]) != 501 || le.Uint16(d[13:]) != 20 ||
		le.Uint16(d[19:]) != 3 {
		t.Fatalf("fall entry % x", d)
	}
}

func TestGiveCommandExp(t *testing.T) {
	c := &Character{AccountID: 2000000, Str: 1, Agi: 1, Vit: 1, Int: 1, Dex: 1, Luk: 1, BaseLevel: 1, JobLevel: 1, HP: 5}
	// novice: 9 + 16 base exp to level 3, then 25 to 4; 10 + 18 job exp to job level 3
	self, area := giveCommandExp(c, 30, 30)
	if c.BaseLevel != 3 || c.BaseExp != 5 || c.JobLevel != 3 || c.JobExp != 2 || c.SkillPoint != 2 {
		t.Fatalf("base %d (%d) job %d (%d) points %d", c.BaseLevel, c.BaseExp, c.JobLevel, c.JobExp, c.SkillPoint)
	}
	if len(self) == 0 || len(area) != 4*10 { // two base and two job level up effects
		t.Fatalf("self %d bytes, area %d bytes", len(self), len(area))
	}
}
