package main

import (
	"net"
	"os"
	"testing"
	"time"
)

// fixRNG makes rng return the given values in order (capped to n-1), then 0.
func fixRNG(t *testing.T, values ...int) {
	t.Helper()
	old := rng
	t.Cleanup(func() { rng = old })
	rng = func(n int) int {
		if len(values) == 0 {
			return 0
		}
		v := values[0]
		values = values[1:]
		return min(v, n-1)
	}
}

func withMobDB(t *testing.T, db map[int]*mobDef) {
	t.Helper()
	old := mobDB
	t.Cleanup(func() { mobDB = old })
	mobDB = db
}

func TestWeaponAttack(t *testing.T) {
	oldSize, oldAttr := sizeFix, attrFix
	t.Cleanup(func() { sizeFix, attrFix = oldSize, oldAttr })
	sizeFix[wDagger][szMedium] = 75
	attrFix[0][elNeutral][elGhost] = 25
	withMobDB(t, map[int]*mobDef{
		1: {Level: 1, HP: 100, Def: 10, Stats: [6]int{1, 10, 20, 1, 1, 5}, Size: szMedium, Element: elWater, ElementLevel: 1},
		2: {Level: 1, HP: 100, Stats: [6]int{1, 1, 1, 1, 1, 1}, Element: elGhost, ElementLevel: 1},
		3: {Level: 1, HP: 100, Def: 100, Stats: [6]int{1, 1, 1, 1, 1, 1}, ElementLevel: 1},
	})
	mob1 := &mob{Spawn: &mobSpawn{MobID: 1}}
	// DEX 30, dagger (wlv 1, ATK 73), status ATK 20, HIT 25, crit 1.0%
	st := status{stats: [6]int{0, 0, 0, 0, 30, 0}, weaponType: wDagger, weaponLevel: 1, watk: 73, batk: 20, hit: 25, cri: 10}

	// hit rate 80 + 25 - (1 + 10) = 94: weapon 30 + 10 of 30..73, size 75% = 30, + 20 = 50; DEF 10% = 45, - VIT 20 = 25
	fixRNG(t, 999, 0, 10, 0)
	if dmg, typ := weaponAttack(st, mob1); dmg != 25 || typ != dmgNormal {
		t.Fatalf("hit: %d type %d", dmg, typ)
	}
	fixRNG(t, 999, 94)
	if dmg, _ := weaponAttack(st, mob1); dmg != 0 {
		t.Fatalf("miss: %d", dmg)
	}
	// critical (crit 50% - LUK 5*2): max weapon ATK, no DEF: 73*75/100 + 20 = 74
	st.cri = 500
	fixRNG(t, 0)
	if dmg, typ := weaponAttack(st, mob1); dmg != 74 || typ != dmgCritical {
		t.Fatalf("critical: %d type %d", dmg, typ)
	}
	st.cri = 10
	// ghost armor takes a quarter of a neutral hit: (30 + 20 - 1) * 25%
	fixRNG(t, 999, 0, 0)
	if dmg, _ := weaponAttack(st, &mob{Spawn: &mobSpawn{MobID: 2}}); dmg != 49*25/100 {
		t.Fatalf("ghost: %d", dmg)
	}
	// 100 DEF leaves the minimum of 1
	fixRNG(t, 999, 0, 0)
	if dmg, _ := weaponAttack(st, &mob{Spawn: &mobSpawn{MobID: 3}}); dmg != 1 {
		t.Fatalf("min damage: %d", dmg)
	}
	if distanceClient(1, 1) != 1 || distanceClient(2, 1) != 2 || distanceClient(0, 1) != 0 {
		t.Fatal("distanceClient")
	}
}

func TestAttackMob(t *testing.T) {
	withMobDB(t, map[int]*mobDef{1002: {Name: "Poring", Level: 1, HP: 3, WalkSpeed: 400, DamageMotion: 480,
		Stats: [6]int{1, 1, 1, 1, 1, 1}, ElementLevel: 1}})
	s := NewMapServer(NewCharServer(nil))
	near := &mob{ID: 5, Spawn: &mobSpawn{MobID: 1002, Delay1: 5000}, HP: 3}
	far := &mob{ID: 6, Spawn: &mobSpawn{MobID: 1002, Delay1: 5000}, HP: 3}
	near.standAt(51, 51)
	far.standAt(60, 50)
	s.mobs["nowhere"] = []*mob{near, far}

	srv, cli := net.Pipe()
	defer cli.Close()
	// AGI/DEX 99: novice bare-hand amotion 500 - 500*495/1000 = 253 ms
	c := &Character{AccountID: 2000000, Map: "nowhere", Str: 1, Agi: 99, Vit: 1, Int: 1, Dex: 99, Luk: 1, BaseLevel: 1}
	sess := &mapSession{conn: srv, char: c, seen: map[uint32]bool{5: true, 6: true}}
	sess.stand(50, 50)
	s.sessions[sess] = struct{}{}

	go s.requestAct(sess, 6, 0)
	if b := read(t, cli, 16); le.Uint16(b) != 0x139 || le.Uint32(b[2:]) != 6 || le.Uint16(b[6:]) != 60 || le.Uint16(b[14:]) != 1 {
		t.Fatalf("out of range % x", b)
	}

	fixRNG(t, 999, 0) // no critical, hit; bare hand: status ATK 1 + 99/5 = 20, - VIT 1 = 19
	start := time.Now()
	go s.requestAct(sess, 5, 0)
	b := read(t, cli, 34)
	if le.Uint16(b) != 0x8c8 || le.Uint32(b[2:]) != 2000000 || le.Uint32(b[6:]) != 5 || le.Uint32(b[14:]) != 253 ||
		le.Uint32(b[18:]) != 480 || le.Uint32(b[22:]) != 19 || le.Uint16(b[27:]) != 1 || b[29] != dmgNormal {
		t.Fatalf("act % x", b)
	}
	// the hit kills it once the attack motion is over
	if b := read(t, cli, 7); le.Uint16(b) != 0x80 || le.Uint32(b[2:]) != 5 || b[6] != 1 {
		t.Fatalf("death % x", b)
	}
	if took := time.Since(start); took < 250*time.Millisecond {
		t.Fatalf("damage landed after %v, before the attack motion", took)
	}
	s.mu.Lock()
	if !near.dead || sess.seen[5] || sess.attackableAt.Sub(start) < 500*time.Millisecond {
		t.Fatalf("dead %v seen %v delay %v", near.dead, sess.seen[5], sess.attackableAt.Sub(start))
	}
	if b := s.viewPackets(sess); len(b) != 0 {
		t.Fatalf("a dead monster is shown: % x", b)
	}
	s.respawn("nowhere", time.Now())
	if !near.dead {
		t.Fatal("respawned before its delay")
	}
	s.respawn("nowhere", time.Now().Add(6*time.Second))
	if near.dead || near.HP != 3 {
		t.Fatalf("not respawned: %+v", near)
	}
	s.mu.Unlock()

	// a hurt monster shows its HP bar
	s.mu.Lock()
	sess.seen[5] = true
	s.mu.Unlock()
	go s.damageMob(sess, near, 1)
	if b := read(t, cli, 14); le.Uint16(b) != 0x977 || le.Uint32(b[2:]) != 5 || le.Uint32(b[6:]) != 2 || le.Uint32(b[10:]) != 3 {
		t.Fatalf("hp bar % x", b)
	}
	if u := mobUnit(near); le.Uint32(u[73:]) != 3 || le.Uint32(u[77:]) != 2 {
		t.Fatalf("hurt unit hp % x", u[73:81])
	}
}

// TestRathenaBattleDB loads the real size and element tables.
func TestRathenaBattleDB(t *testing.T) {
	root := os.Getenv("RATHENA_DIR")
	if root == "" {
		t.Skip("set RATHENA_DIR to a rathena folder to run")
	}
	size, attr, err := LoadBattleDB(root, "pre-re")
	if err != nil {
		t.Fatal(err)
	}
	if size[wDagger] != [3]int{100, 75, 50} || size[wFist] != [3]int{100, 100, 100} || size[w2hSword] != [3]int{75, 75, 100} {
		t.Fatalf("size fix dagger %v fist %v 2hsword %v", size[wDagger], size[wFist], size[w2hSword])
	}
	if attr[0][elNeutral][elGhost] != 25 || attr[3][elNeutral][elGhost] != 0 || attr[0][elWater][elFire] != 150 || attr[0][elNeutral][elWater] != 100 {
		t.Fatalf("attr fix: neutral vs ghost %d/%d, water vs fire %d", attr[0][elNeutral][elGhost], attr[3][elNeutral][elGhost], attr[0][elWater][elFire])
	}
}
