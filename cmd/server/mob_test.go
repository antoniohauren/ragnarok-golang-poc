package main

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadMobs(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "db", "pre-re", "mob_db.yml"), `
Header:
  Type: MOB_DB
  Version: 5
Body:
  - Id: 1002
    AegisName: PORING
    Name: Poring
    Level: 1
    Hp: 50
    Attack: 7
    Attack2: 10
    Luk: 30
    WalkSpeed: 400
    Drops:
      - Item: Jellopy
        Rate: 7000
  - Id: 1039
    AegisName: BAPHOMET
    Name: Baphomet
    Level: 81
    Hp: 668000
    MvpExp: 76025
`)
	writeFile(t, filepath.Join(root, "db", "import", "mob_db.yml"), "Body:\n  - Id: 1002\n    Hp: 55\n")
	writeFile(t, filepath.Join(root, "npc", "scripts_monsters.conf"), "npc: npc/mobs/towns.txt\n")
	writeFile(t, filepath.Join(root, "npc", "pre-re", "scripts_monsters.conf"), "npc: npc/pre-re/mobs/fields.txt\n// npc: npc/pre-re/mobs/off.txt\n")
	writeFile(t, filepath.Join(root, "npc", "mobs", "towns.txt"), "")
	writeFile(t, filepath.Join(root, "npc", "pre-re", "mobs", "fields.txt"),
		"// a comment\n"+
			"prt_fild08,0,0\tmonster\tPoring\t1002,40\n"+
			"prt_fild08,100,120,10,5\tmonster\t--en--\tPORING,3,60000,30000\n"+
			"prt_fild08,50,60\tboss_monster\tBaphomet\t1039,1,7200000,600000\n"+
			"prt_fild08,1,1\tmonster\tGhost\t9999,1\n"+ // unknown monster: skipped
			"/*\nprt_fild08,0,0\tmonster\tPoring\t1002,99\n*/\n"+
			"prt_fild08,0,0\twarp\tnot a mob\t1,1,x,1,1\n")

	db, err := LoadMobDB(root, "pre-re")
	if err != nil {
		t.Fatal(err)
	}
	if p := db[1002]; p == nil || p.HP != 55 || p.Atk2 != 10 || p.Stats[5] != 30 || p.Stats[0] != 1 || p.WalkSpeed != 400 ||
		len(p.Drops) != 1 || p.Drops[0] != (mobDrop{"Jellopy", 7000}) || p.MVP {
		t.Fatalf("poring %+v", p)
	}
	if !db[1039].MVP {
		t.Fatal("baphomet is an MVP")
	}

	spawns, err := LoadMobSpawns(root, "pre-re", db)
	if err != nil {
		t.Fatal(err)
	}
	list := spawns["prt_fild08"]
	if len(list) != 3 {
		t.Fatalf("spawns %+v", list)
	}
	if s := list[0]; s.X != -1 || s.Y != -1 || s.Num != 40 || s.MobID != 1002 || s.Delay1 != 5000 {
		t.Fatalf("map-wide %+v", s)
	}
	if s := list[1]; s.X != 100 || s.XS != 10 || s.YS != 5 || s.MobID != 1002 || s.Delay1 != 60000 || s.Delay2 != 0 || s.Name != "--en--" {
		t.Fatalf("area %+v", s)
	}
	if s := list[2]; !s.Boss || s.XS != 1 || s.YS != 1 || s.Delay2 != 600000 {
		t.Fatalf("boss %+v", s)
	}
}

func TestMobView(t *testing.T) {
	oldDB, oldSpawns := mobDB, mobSpawns
	t.Cleanup(func() { mobDB, mobSpawns = oldDB, oldSpawns })
	mobDB = map[int]*mobDef{1002: {Name: "Poring", Level: 1, HP: 50, WalkSpeed: 400}}
	mobSpawns = map[string][]mobSpawn{"nowhere": {
		{Map: "nowhere", X: 60, Y: 50, XS: 1, YS: 1, MobID: 1002, Name: "--en--", Num: 1},
		{Map: "nowhere", X: 80, Y: 50, XS: 1, YS: 1, MobID: 1002, Name: "Big Poring", Level: 5, Num: 1},
	}}
	s := NewMapServer(NewCharServer(nil))
	sess := &mapSession{char: &Character{Map: "nowhere"}}
	s.spawnMap("nowhere")
	s.spawnMap("nowhere") // only once
	if len(s.mobs["nowhere"]) != 2 {
		t.Fatalf("mobs %+v", s.mobs)
	}
	near, far := s.mobs["nowhere"][0], s.mobs["nowhere"][1]

	sess.stand(50, 50)
	b := s.viewPackets(sess)
	if len(b) != 108 || le.Uint16(b) != 0x9ff || b[4] != 5 || le.Uint32(b[5:]) != near.ID || le.Uint16(b[23:]) != 1002 ||
		le.Uint16(b[13:]) != 400 || le.Uint32(b[73:]) != 0xffffffff || cstr(b[84:]) != "Poring" {
		t.Fatalf("near % x", b)
	}
	if b := s.viewPackets(sess); len(b) != 0 {
		t.Fatal("shown twice")
	}
	sess.stand(70, 50)
	if b := s.viewPackets(sess); len(b) != 108 || le.Uint32(b[5:]) != far.ID || le.Uint16(b[69:]) != 5 || cstr(b[84:]) != "Big Poring" {
		t.Fatalf("far % x", b)
	}
	sess.stand(90, 50) // 30 from the near one
	if b := s.viewPackets(sess); len(b) != 7 || le.Uint16(b) != 0x80 || le.Uint32(b[2:]) != near.ID || b[6] != 0 {
		t.Fatalf("vanish % x", b)
	}

	srv, cli := net.Pipe()
	defer cli.Close()
	sess.conn = srv
	go s.reqName(sess, far.ID)
	if b := read(t, cli, 58); le.Uint16(b) != 0xadf || le.Uint32(b[2:]) != far.ID || cstr(b[10:]) != "Big Poring" {
		t.Fatalf("name % x", b)
	}
}

func TestMobModes(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "db", "pre-re", "mob_db.yml"), `
Body:
  - Id: 1
    Ai: 02
  - Id: 2
    Ai: 08
  - Id: 3
  - Id: 4
    Ai: 01
    Modes:
      NoRandomWalk: true
  - Id: 5
    Ai: 01
    Modes:
      CanMove: false
`)
	db, err := LoadMobDB(root, "pre-re")
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int]uint32{1: 0x83, 2: 0x7085, 3: 0, 4: 0x81 | mdNoRandomWalk, 5: 0x80} {
		if db[id].Mode != want {
			t.Errorf("mob %d mode %#x want %#x", id, db[id].Mode, want)
		}
	}
}

func TestMobRandomWalk(t *testing.T) {
	oldDB := mobDB
	t.Cleanup(func() { mobDB = oldDB })
	mobDB = map[int]*mobDef{1002: {Name: "Poring", HP: 50, WalkSpeed: 400, Mode: 0x83}, 1080: {Name: "Green Plant", HP: 10}}
	rows := make([]string, 30)
	for i := range rows {
		rows[i] = strings.Repeat(".", 30)
	}
	m := testMaps(t, map[string][]string{"field": rows})["field"]

	poring := &mob{ID: 7, Spawn: &mobSpawn{MobID: 1002}}
	poring.speed = 400
	poring.standAt(15, 15)
	now := time.Now()
	if poring.randomWalk(m, now) || poring.nextWalk.Sub(now) < 4*time.Second || poring.nextWalk.Sub(now) > 5*time.Second {
		t.Fatalf("first look only schedules: %v", poring.nextWalk.Sub(now))
	}
	if poring.randomWalk(m, now.Add(time.Second)) {
		t.Fatal("walked too early")
	}
	later := now.Add(6 * time.Second)
	if !poring.randomWalk(m, later) {
		t.Fatal("did not walk")
	}
	if abs(poring.toX-15) > 7 || abs(poring.toY-15) > 7 || (poring.toX == 15 && poring.toY == 15) || !poring.walking() {
		t.Fatalf("walk to %d,%d", poring.toX, poring.toY)
	}
	if walk := poring.times[len(poring.times)-1]; poring.nextWalk.Sub(later) < 4*time.Second+walk {
		t.Fatalf("next walk %v after a %v walk", poring.nextWalk.Sub(later), walk)
	}
	if poring.randomWalk(m, later.Add(time.Hour)) {
		t.Fatal("walked while walking")
	}

	plant := &mob{ID: 8, Spawn: &mobSpawn{MobID: 1080}}
	plant.standAt(5, 5)
	for i := range 3 {
		if plant.randomWalk(m, now.Add(time.Duration(i)*10*time.Second)) {
			t.Fatal("a plant walked")
		}
	}

	// mobAI sends the walk to whoever sees the monster
	s := NewMapServer(NewCharServer(nil))
	maps["mobfield"] = m
	t.Cleanup(func() { delete(maps, "mobfield") })
	walker := &mob{ID: 9, Spawn: &mobSpawn{MobID: 1002}}
	walker.speed = 400
	walker.standAt(15, 15)
	walker.nextWalk = now.Add(-time.Second)
	s.mobs["mobfield"] = []*mob{walker}
	srv, cli := net.Pipe()
	defer cli.Close()
	sess := &mapSession{conn: srv, char: &Character{Map: "mobfield"}, seen: map[uint32]bool{9: true}}
	sess.stand(15, 15)
	s.sessions[sess] = struct{}{}
	go func() {
		s.mu.Lock()
		s.mobAI(now)
		s.mu.Unlock()
	}()
	if b := read(t, cli, 16); le.Uint16(b) != 0x86 || le.Uint32(b[2:]) != 9 || string(b[6:12]) != string(encodeMove(15, 15, walker.toX, walker.toY)) {
		t.Fatalf("move % x", b)
	}
}

// TestRathenaMobs loads the real monster database and spawns.
func TestRathenaMobs(t *testing.T) {
	root := os.Getenv("RATHENA_DIR")
	if root == "" {
		t.Skip("set RATHENA_DIR to a rathena folder to run")
	}
	db, err := LoadMobDB(root, "pre-re")
	if err != nil {
		t.Fatal(err)
	}
	if p := db[1002]; p == nil || p.Name != "Poring" || p.HP != 50 || p.Level != 1 || p.WalkSpeed != 400 || p.Mode != 0x83 {
		t.Fatalf("poring %+v", p)
	}
	if p := db[1002]; p.Range != 1 || p.ViewRange != 10 || p.ChaseRange != 12 || p.Mode&mdAggressive != 0 {
		t.Fatalf("poring ranges %d/%d/%d mode %x", p.Range, p.ViewRange, p.ChaseRange, p.Mode)
	}
	if scorpion := db[1001]; scorpion == nil || scorpion.Mode&(mdAggressive|mdCanAttack) != mdAggressive|mdCanAttack {
		t.Fatalf("scorpion %+v", scorpion)
	}
	if plant := db[1080]; plant == nil || plant.Mode&mdCanMove != 0 {
		t.Fatalf("green plant %+v", plant)
	}
	spawns, err := LoadMobSpawns(root, "pre-re", db)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, list := range spawns {
		for _, s := range list {
			n += s.Num
		}
	}
	poring := 0
	for _, s := range spawns["prt_fild08"] {
		if s.MobID == 1002 {
			poring += s.Num
		}
	}
	if poring == 0 {
		t.Fatalf("no porings on prt_fild08: %+v", spawns["prt_fild08"])
	}
	t.Logf("%d monsters, %d spawned on %d maps; %d porings on prt_fild08", len(db), n, len(spawns), poring)
}
