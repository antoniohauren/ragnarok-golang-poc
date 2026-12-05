package main

import (
	"testing"
	"time"
)

func TestRegenAmounts(t *testing.T) {
	// HP 10/5 + 1000/200, SP 1 + 12/6 + 300/100
	c := &Character{Str: 1, Agi: 1, Vit: 10, Int: 12, Dex: 1, Luk: 1, BaseLevel: 1, JobLevel: 1, MaxHP: 1000, MaxSP: 300}
	if hp, sp := regenAmounts(c); hp != 7 || sp != 6 {
		t.Fatalf("regen %d/%d", hp, sp)
	}
	// at least 1 HP; INT 120+ adds more SP
	c.Vit, c.Int, c.MaxHP, c.MaxSP = 1, 130, 40, 0
	if hp, sp := regenAmounts(c); hp != 1 || sp != 1+130/6+(130-120)/2+4 {
		t.Fatalf("regen %d/%d", hp, sp)
	}
}

func TestNaturalHeal(t *testing.T) {
	c := &Character{Str: 1, Agi: 1, Vit: 10, Int: 12, Dex: 1, Luk: 1, BaseLevel: 1, JobLevel: 1,
		HP: 10, MaxHP: 1000, SP: 0, MaxSP: 300}
	sess := &mapSession{char: c}
	sess.stand(10, 10)
	t0 := time.Now()
	at := func(d time.Duration) []byte { return sess.regen(t0.Add(d)) }

	if out := at(0); len(out) != 0 {
		t.Fatalf("healed at once: % x", out)
	}
	// HP every 6 s (the closest 500 ms tick counts), SP every 8 s
	if out := at(5700 * time.Millisecond); len(out) != 0 {
		t.Fatal("healed early")
	}
	if out := at(5750 * time.Millisecond); len(out) != 8 || le.Uint16(out[2:]) != spHP || c.HP != 17 {
		t.Fatalf("hp regen % x hp %d", out, c.HP)
	}
	if out := at(7750 * time.Millisecond); len(out) != 8 || le.Uint16(out[2:]) != spSP || c.SP != 6 {
		t.Fatalf("sp regen % x sp %d", out, c.SP)
	}
	// sitting halves the interval
	sess.sitting = true
	if out := at(5750*time.Millisecond + 2750*time.Millisecond); c.HP != 24 || len(out) != 8 {
		t.Fatalf("sitting hp %d", c.HP)
	}
	sess.sitting = false

	// walking: no HP, and the wait starts over; SP goes on
	sess.fromX, sess.fromY, sess.toX, sess.toY = 10, 10, 30, 10
	sess.path, sess.walkStart = nil, t0.Add(time.Hour)
	at(20 * time.Second)
	sess.stand(10, 10)
	if at(20*time.Second + 5700*time.Millisecond); c.HP != 24 || c.SP != 12 {
		t.Fatalf("walking: hp %d sp %d", c.HP, c.SP)
	}
	if at(20*time.Second + 5750*time.Millisecond); c.HP != 31 {
		t.Fatalf("after walking: hp %d", c.HP)
	}

	// carrying half the weight limit or more stops both
	c.Items = []Item{newItem(501, 2000)} // 2000 * 7 = 14000 of 20300
	if out := at(time.Hour); len(out) != 0 {
		t.Fatalf("overweight regen % x", out)
	}
	c.Items = nil
	sess.dead = true
	if out := at(2 * time.Hour); len(out) != 0 {
		t.Fatalf("dead regen % x", out)
	}
}

func TestSitStand(t *testing.T) {
	s := NewMapServer(NewCharServer(nil))
	c := &Character{AccountID: 2000001, Map: "nowhere", HP: 10, MaxHP: 10}
	sess := drained(t, c, 10, 10)
	s.sessions[sess] = struct{}{}
	if err := s.requestAct(sess, 0, dmgSitDown); err != nil || sess.sitting {
		t.Fatalf("sat down without Basic Skill 3: %v", err)
	}
	c.Skills = map[uint16]int{skNVBasic: 3}
	if err := s.requestAct(sess, 0, dmgSitDown); err != nil || !sess.sitting {
		t.Fatalf("sit: %v %v", err, sess.sitting)
	}
	s.walk(sess, []byte{0x5f, 0x03, 5, 0, 0x50}) // walking is refused while sitting
	s.mu.Lock()
	walking := sess.walking()
	unit := s.idleUnit(sess)
	s.mu.Unlock()
	if walking || unit[68] != 2 {
		t.Fatalf("sitting: walking %v state %d", walking, unit[68])
	}
	if b := sitAct(2000001, dmgSitDown); len(b) != 34 || le.Uint32(b[2:]) != 2000001 || b[29] != dmgSitDown || le.Uint16(b[27:]) != 0 {
		t.Fatalf("sit act % x", b)
	}
	s.requestAct(sess, 0, dmgStandUp)
	if sess.sitting {
		t.Fatal("still sitting")
	}
}
