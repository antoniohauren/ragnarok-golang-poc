package main

import (
	"net"
	"path/filepath"
	"testing"
	"time"
)

// withSkillDB adds or replaces skills (and their implementations) for one test.
func withSkillDB(t *testing.T, defs map[uint16]*skillDef, impls map[uint16]*skillImpl) {
	t.Helper()
	oldDB, oldImpls := skillDB, skillImpls
	t.Cleanup(func() { skillDB, skillImpls = oldDB, oldImpls })
	skillDB, skillImpls = map[uint16]*skillDef{}, map[uint16]*skillImpl{}
	for id, d := range oldDB {
		skillDB[id] = d
	}
	for id, im := range oldImpls {
		skillImpls[id] = im
	}
	for id, d := range defs {
		skillDB[id] = d
	}
	for id, im := range impls {
		skillImpls[id] = im
	}
}

func TestSkillUsePackets(t *testing.T) {
	b := skillCasting(2000000, 5, 0, 0, skSMBash, elNeutral, 1500*time.Millisecond)
	if len(b) != 29 || le.Uint16(b) != 0x0b1a || le.Uint32(b[2:]) != 2000000 || le.Uint32(b[6:]) != 5 ||
		le.Uint16(b[14:]) != skSMBash || le.Uint32(b[16:]) != elNeutral || le.Uint32(b[20:]) != 1500 || b[24] != 0 {
		t.Fatalf("casting % x", b)
	}
	b = notifySkill(skSMBash, 2000000, 5, 1234, 253, 480, 160, 10, 1, dmgMultiHit)
	if len(b) != 33 || le.Uint16(b) != 0x01de || le.Uint16(b[2:]) != skSMBash || le.Uint32(b[4:]) != 2000000 ||
		le.Uint32(b[8:]) != 5 || le.Uint32(b[12:]) != 1234 || le.Uint32(b[16:]) != 253 || le.Uint32(b[20:]) != 480 ||
		le.Uint32(b[24:]) != 160 || le.Uint16(b[28:]) != 10 || le.Uint16(b[30:]) != 1 || b[32] != 8 {
		t.Fatalf("notify skill % x", b)
	}
	b = skillNoDamage(skNVFirstAid, 5, 2000000, 2000000, true)
	if len(b) != 17 || le.Uint16(b) != 0x09cb || le.Uint16(b[2:]) != skNVFirstAid || le.Uint32(b[4:]) != 5 ||
		le.Uint32(b[8:]) != 2000000 || le.Uint32(b[12:]) != 2000000 || b[16] != 1 {
		t.Fatalf("no damage % x", b)
	}
	if b := castCancelPacket(2000000); len(b) != 6 || le.Uint16(b) != 0x01b9 || le.Uint32(b[2:]) != 2000000 {
		t.Fatalf("cast cancel % x", b)
	}
}

func TestCastTimeAndDelay(t *testing.T) {
	d := &skillDef{CastTime: []int{1000, 2000}, Delay: []int{500, -100}}
	st := status{stats: [6]int{0, 0, 0, 0, 30, 0}, amotion: 400}
	// DEX 30 of 150 takes a fifth off
	if got := castTime(d, 2, st); got != 1600*time.Millisecond {
		t.Fatalf("cast %v", got)
	}
	st.bonus[4] = 120 // 150 DEX: instant
	if got := castTime(d, 1, st); got != 0 {
		t.Fatalf("150 dex cast %v", got)
	}
	d.CastNoDex = true
	if got := castTime(d, 1, st); got != time.Second {
		t.Fatalf("ignore dex cast %v", got)
	}
	// a negative delay is added to the attack motion
	if delayFix(d, 1, st) != 500*time.Millisecond || delayFix(d, 2, st) != 500*time.Millisecond || delayFix(d, 3, st) != 500*time.Millisecond {
		t.Fatalf("delays %v %v", delayFix(d, 1, st), delayFix(d, 2, st))
	}
	if !inSkillRange(10, 10, 11, 11, 1) || inSkillRange(10, 10, 12, 10, 1) || !inSkillRange(10, 10, 30, 30, 0) {
		t.Fatal("inSkillRange")
	}
}

func TestBashDamage(t *testing.T) {
	oldSize, oldAttr := sizeFix, attrFix
	t.Cleanup(func() { sizeFix, attrFix = oldSize, oldAttr })
	sizeFix[wDagger][szMedium] = 75
	withMobDB(t, map[int]*mobDef{
		1: {Level: 1, HP: 100, Def: 10, Stats: [6]int{1, 10, 20, 1, 1, 5}, Size: szMedium, Element: elNeutral, ElementLevel: 1},
	})
	attrFix[0][elNeutral][elNeutral] = 100
	mb := &mob{Spawn: &mobSpawn{MobID: 1}}
	st := status{stats: [6]int{0, 0, 0, 0, 30, 0}, weaponType: wDagger, weaponLevel: 1, watk: 73, batk: 20, hit: 25, cri: 500}
	impl := skillImpls[skSMBash]
	hit := func(rate int) int { return impl.hitRate(rate, 10) }

	// no critical roll for skills; hit rate 94 + 94*50% caps at 100, so 99 still hits; weapon 30 + 10 at 75% = 30,
	// + 20 = 50, at 400% = 200; DEF 10% = 180, - VIT 20 = 160
	fixRNG(t, 99, 10, 0)
	if dmg, typ := battleWeapon(st, mb, impl.ratio(10), hit); dmg != 160 || typ != dmgNormal {
		t.Fatalf("bash 10: %d type %d", dmg, typ)
	}
	// level 1: hit rate 94 + 4 = 98, so 98 misses
	fixRNG(t, 98)
	if dmg, _ := battleWeapon(st, mb, impl.ratio(1), func(r int) int { return impl.hitRate(r, 1) }); dmg != 0 {
		t.Fatalf("bash 1 miss: %d", dmg)
	}
}

// skillTestSession puts a novice with 40 HP and 10 SP on map "nowhere" next to a Poring.
func skillTestSession(t *testing.T) (*MapServer, *mapSession, *mob, net.Conn) {
	t.Helper()
	withMobDB(t, map[int]*mobDef{1002: {Name: "Poring", Level: 1, HP: 1000, WalkSpeed: 400, DamageMotion: 480,
		Stats: [6]int{1, 1, 1, 1, 1, 1}, ElementLevel: 1}})
	s := NewMapServer(NewCharServer(nil))
	mb := &mob{ID: 5, Spawn: &mobSpawn{MobID: 1002, Delay1: 5000}, HP: 1000}
	mb.standAt(51, 50)
	s.mobs["nowhere"] = []*mob{mb}
	srv, cli := net.Pipe()
	t.Cleanup(func() { cli.Close() })
	// AGI/DEX 99: novice bare-hand amotion 253 ms
	c := &Character{AccountID: 2000000, Map: "nowhere", Str: 1, Agi: 99, Vit: 1, Int: 1, Dex: 99, Luk: 1, BaseLevel: 1,
		JobLevel: 1, HP: 10, MaxHP: 40, SP: 10, MaxSP: 10, Skills: map[uint16]int{skNVFirstAid: 1}}
	sess := &mapSession{conn: srv, char: c, seen: map[uint32]bool{5: true}}
	sess.stand(50, 50)
	s.sessions[sess] = struct{}{}
	return s, sess, mb, cli
}

func TestUseFirstAid(t *testing.T) {
	s, sess, _, cli := skillTestSession(t)
	start := time.Now()
	go s.useSkill(sess, 1, skNVFirstAid, 12345) // a self skill targets the user whatever the client says
	if b := read(t, cli, 29); le.Uint16(b) != 0x0b1a || le.Uint32(b[2:]) != 2000000 || le.Uint32(b[6:]) != 2000000 ||
		le.Uint16(b[14:]) != skNVFirstAid || le.Uint32(b[20:]) != 0 {
		t.Fatalf("casting % x", b)
	}
	if b := read(t, cli, 8); le.Uint16(b) != 0xb0 || le.Uint16(b[2:]) != spSP || le.Uint32(b[4:]) != 7 {
		t.Fatalf("sp % x", b)
	}
	if b := read(t, cli, 17); le.Uint16(b) != 0x09cb || le.Uint32(b[4:]) != 5 || b[16] != 1 {
		t.Fatalf("first aid % x", b)
	}
	if b := read(t, cli, 8); le.Uint16(b[2:]) != spHP || le.Uint32(b[4:]) != 15 {
		t.Fatalf("hp % x", b)
	}
	s.mu.Lock()
	// act delay: the attack motion plus the fastest one (253 + 100 ms); no after-cast delay
	if d := sess.canActAt.Sub(start); d < 350*time.Millisecond || d > 450*time.Millisecond || sess.cast != nil {
		t.Fatalf("can act after %v, cast %v", d, sess.cast)
	}
	s.mu.Unlock()

	// right away again: still in the delay
	go s.useSkill(sess, 1, skNVFirstAid, 0)
	if b := read(t, cli, 14); le.Uint16(b) != 0x0110 || le.Uint16(b[2:]) != skNVFirstAid || b[13] != skillFailInterval {
		t.Fatalf("interval % x", b)
	}
	// out of SP once the delay is over
	s.mu.Lock()
	sess.canActAt = time.Time{}
	sess.char.SP = 2
	s.mu.Unlock()
	go s.useSkill(sess, 1, skNVFirstAid, 0)
	if b := read(t, cli, 14); le.Uint16(b) != 0x0110 || b[13] != skillFailSP {
		t.Fatalf("sp fail % x", b)
	}
	// not learned, or sitting: ignored
	s.mu.Lock()
	sess.char.SP = 10
	sess.sitting = true
	s.mu.Unlock()
	if err := s.useSkill(sess, 1, skNVFirstAid, 0); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	sess.sitting = false
	delete(sess.char.Skills, skNVFirstAid)
	s.mu.Unlock()
	if err := s.useSkill(sess, 1, skNVFirstAid, 0); err != nil { // nothing written: net.Pipe would block
		t.Fatal(err)
	}
}

func TestUseBash(t *testing.T) {
	s, sess, mb, cli := skillTestSession(t)
	withSkillDB(t, map[uint16]*skillDef{skSMBash: {ID: skSMBash, Name: "SM_BASH", MaxLevel: 10, Inf: infAttack,
		Type: skillTypeWeapon, Range: []int{-1}, HitCount: []int{1}, CastCancel: true, SP: []int{8, 8, 8, 8, 8, 15}}}, nil)
	fixRNG(t, 0, 0) // hit; bare hand: status ATK 1 + 99/5 = 20 at 250% = 50, - VIT 1 = 49
	start := time.Now()
	go func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.skillUse(sess, skSMBash, 5, 5)
	}()
	if b := read(t, cli, 29); le.Uint16(b) != 0x0b1a || le.Uint32(b[6:]) != 5 || le.Uint16(b[14:]) != skSMBash {
		t.Fatalf("casting % x", b)
	}
	if b := read(t, cli, 8); le.Uint16(b[2:]) != spSP || le.Uint32(b[4:]) != 10-8 {
		t.Fatalf("sp % x", b)
	}
	b := read(t, cli, 33)
	if le.Uint16(b) != 0x01de || le.Uint16(b[2:]) != skSMBash || le.Uint32(b[4:]) != 2000000 || le.Uint32(b[8:]) != 5 ||
		le.Uint32(b[16:]) != 253 || le.Uint32(b[20:]) != 480 || le.Uint32(b[24:]) != 49 || le.Uint16(b[28:]) != 5 ||
		le.Uint16(b[30:]) != 1 || b[32] != dmgMultiHit {
		t.Fatalf("bash % x", b)
	}
	// the damage lands after the attack motion
	if b := read(t, cli, 14); le.Uint16(b) != 0x977 || le.Uint32(b[6:]) != 1000-49 {
		t.Fatalf("hp bar % x", b)
	}
	if took := time.Since(start); took < 250*time.Millisecond {
		t.Fatalf("damage landed after %v", took)
	}
	s.mu.Lock()
	if mb.attackedBy != sess || sess.attackableAt.Sub(start) < 500*time.Millisecond {
		t.Fatalf("attacked by %v, attackable after %v", mb.attackedBy, sess.attackableAt.Sub(start))
	}
	// too far: nothing sent (the client walks up first)
	mb.standAt(53, 50)
	sess.canActAt = time.Time{}
	sess.char.SP = 10 // the requirements are checked before the range
	if s.skillUse(sess, skSMBash, 1, 5) {
		t.Fatal("bash from 3 cells away")
	}
	// a skill that needs a dagger, bare-handed
	skillDB[skSMBash].Weapons = 1 << wDagger
	mb.standAt(51, 50)
	s.mu.Unlock()
	go func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.skillUse(sess, skSMBash, 1, 5)
	}()
	if b := read(t, cli, 14); le.Uint16(b) != 0x0110 || b[13] != skillFailWeapon {
		t.Fatalf("weapon fail % x", b)
	}
}

func TestCastCancelOnHit(t *testing.T) {
	s, sess, mb, cli := skillTestSession(t)
	slow := *skillDB[skNVFirstAid]
	slow.CastTime = []int{3000}
	withSkillDB(t, map[uint16]*skillDef{skNVFirstAid: &slow}, nil)
	go s.useSkill(sess, 1, skNVFirstAid, 0)
	// DEX 99: 3000 * 51/150
	if b := read(t, cli, 29); le.Uint32(b[20:]) != 1020 {
		t.Fatalf("casting % x", b)
	}
	s.mu.Lock()
	if sess.cast == nil {
		t.Fatal("not casting")
	}
	s.mu.Unlock()
	// casting: walking and attacking are refused
	if err := s.walk(sess, []byte{0x5f, 0x03, 0, 0, 0}); err != nil {
		t.Fatal(err)
	}
	go s.damagePlayer(mb, sess, 1)
	if b := read(t, cli, 8); le.Uint16(b[2:]) != spHP || le.Uint32(b[4:]) != 9 {
		t.Fatalf("hp % x", b)
	}
	if b := read(t, cli, 6); le.Uint16(b) != 0x01b9 || le.Uint32(b[2:]) != 2000000 {
		t.Fatalf("dispel % x", b)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess.cast != nil || time.Until(sess.canActAt) > 0 || sess.char.SP != 10 {
		t.Fatalf("cast %v, can act in %v, sp %d", sess.cast, time.Until(sess.canActAt), sess.char.SP)
	}
}

func TestLoadSkillDBUse(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "db", "pre-re", "skill_db.yml"), `
Body:
  - Id: 5
    Name: SM_BASH
    MaxLevel: 10
    Type: Weapon
    TargetType: Attack
    HitCount: 1
    Requires:
      Weapon:
        Fist: true
        Dagger: true
        Bow: false
  - Id: 11
    Name: MG_NAPALMBEAT
    MaxLevel: 10
    Type: Magic
    TargetType: Attack
    HitCount:
      - Level: 1
        Count: 1
      - Level: 2
        Count: 2
    CastCancel: false
    CastTime: 1000
    AfterCastActDelay:
      - Level: 1
        Time: 1000
      - Level: 2
        Time: 900
    CastTimeFlags:
      IgnoreDex: true
  - Id: 142
    Name: NV_FIRSTAID
    MaxLevel: 1
    TargetType: Self
    DamageFlags:
      NoDamage: true
`)
	db, err := LoadSkillDB(root, "pre-re")
	if err != nil {
		t.Fatal(err)
	}
	bash, napalm, aid := db[5], db[11], db[142]
	if bash.Type != skillTypeWeapon || !bash.CastCancel || bash.hits(3) != 1 || !bash.weaponOK(wFist) ||
		!bash.weaponOK(wDagger) || bash.weaponOK(wBow) || bash.weaponOK(w1hSword) || bash.NoDamage {
		t.Fatalf("bash %+v", bash)
	}
	if napalm.Type != skillTypeMagic || napalm.CastCancel || napalm.castTime(5) != 1000 || napalm.delay(1) != 1000 ||
		napalm.delay(2) != 900 || napalm.hits(2) != 2 || !napalm.CastNoDex || !napalm.weaponOK(wBow) {
		t.Fatalf("napalm %+v", napalm)
	}
	if !aid.NoDamage || aid.Inf != infSelf {
		t.Fatalf("first aid %+v", aid)
	}

	writeFile(t, filepath.Join(root, "db", "import", "skill_db.yml"), `
Body:
  - Id: 5
    Name: SM_BASH
    MaxLevel: 10
    Requires:
      Weapon:
        Lance: true
`)
	if _, err := LoadSkillDB(root, "pre-re"); err == nil {
		t.Fatal("bad weapon accepted")
	}
	writeFile(t, filepath.Join(root, "db", "import", "skill_db.yml"), `
Body:
  - Id: 5
    Name: SM_BASH
    MaxLevel: 10
    Type: Holy
`)
	if _, err := LoadSkillDB(root, "pre-re"); err == nil {
		t.Fatal("bad type accepted")
	}
}
