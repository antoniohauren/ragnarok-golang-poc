package main

import (
	"net"
	"os"
	"path/filepath"
	"testing"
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
		le.Uint16(b[13:]) != 400 || le.Uint32(b[73:]) != 50 || cstr(b[84:]) != "Poring" {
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
	if p := db[1002]; p == nil || p.Name != "Poring" || p.HP != 50 || p.Level != 1 || p.WalkSpeed != 400 {
		t.Fatalf("poring %+v", p)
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
