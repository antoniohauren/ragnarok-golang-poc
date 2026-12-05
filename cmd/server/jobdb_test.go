package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLoadJobDB(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "db", "job_stats.yml"), `
Header:
  Type: JOB_STATS
  Version: 3
Body:
  - Jobs:
      Novice: true
      Swordman: true
    MaxWeight: 20000
    HpFactor: 70
    HpIncrease: 500
    SpIncrease: 200
Footer:
  Imports:
  - Path: db/pre-re/job_stats.yml
    Mode: Prerenewal
  - Path: db/re/job_stats.yml
    Mode: Renewal
  - Path: db/import/job_stats.yml
`)
	writeFile(t, filepath.Join(root, "db", "pre-re", "job_stats.yml"), `
Body:
  - Jobs:
      Novice: true
    MaxJobLevel: 3
    BaseASPD:
      Fist: 500
      Dagger: 650
    BaseExp:
      - Level: 1
        Exp: 9
      - Level: 2
        Exp: 16
    JobExp:
      - Level: 1
        Exp: 10
    BaseHp:
      - Level: 1
        Hp: 40
    BonusStats:
      - Level: 2
        Luk: 1
      - Level: 3
        Dex: 1
        Luk: 1
`)
	writeFile(t, filepath.Join(root, "db", "re", "job_stats.yml"), "Body:\n  - Jobs:\n      Novice: true\n    MaxWeight: 1\n")
	db, err := LoadJobDB(root, "pre-re")
	if err != nil {
		t.Fatal(err)
	}
	n := db[jobNovice]
	if n.MaxWeight != 20000 || n.BaseASPD[wDagger] != 650 || n.BaseASPD[w2hSword] != amotionZeroASPD {
		t.Fatalf("novice %+v", n)
	}
	if n.baseHP(1) != 40 || n.baseHP(2) != 35+10+1 || n.baseSP(1) != 12 || len(n.BaseHP) != 99 {
		t.Fatalf("hp %v sp %v", n.BaseHP[:3], n.BaseSP[:3])
	}
	if b := n.bonus(3); b != [6]int{0, 0, 0, 0, 1, 2} {
		t.Fatalf("bonus %v", b)
	}
	if nextExp(n.BaseExp, 2, n.MaxBaseLevel) != 16 || nextExp(n.JobExp, 3, n.MaxJobLevel) != 0 {
		t.Fatal("nextExp")
	}
	if db[1] == nil || db[1].HPFactor != 70 {
		t.Fatal("swordman")
	}

	writeFile(t, filepath.Join(root, "db", "import", "job_stats.yml"), "Body:\n  - Jobs:\n      Nobody: true\n")
	if _, err := LoadJobDB(root, "pre-re"); err == nil {
		t.Fatal("unknown job accepted")
	}
}

// TestCalcStatus checks the pre-renewal formulas against values worked out from rathena status.cpp.
func TestCalcStatus(t *testing.T) {
	c := &Character{Str: 20, Agi: 30, Vit: 10, Int: 15, Dex: 25, Luk: 9, BaseLevel: 10, JobLevel: 10}
	st := calcStatus(c) // job 10 novice bonus: +1 every stat
	if st.batk != 21+4+26/5+10/5 || st.matkMin != 16+4 || st.matkMax != 16+9 || st.hit != 10+26 || st.flee != 10+31 {
		t.Fatalf("%+v", st)
	}
	if st.def2 != 11 || st.mdef2 != 16+11/2 || st.cri != 10+10*10/3 || st.flee2 != 20 {
		t.Fatalf("%+v", st)
	}
	if want := 500 - 500*(4*31+26)/1000; st.amotion != want {
		t.Fatalf("amotion %d want %d", st.amotion, want)
	}
	c.Items = []Item{{ID: 1201, Amount: 1, Equip: eqpHandR}}
	if st := calcStatus(c); st.weaponType != wDagger || st.watk != itemDB[1201].Atk || st.amotion != 650-650*150/1000 {
		t.Fatalf("with knife %+v", st)
	}
	if hp, sp := maxHPSP(c); hp != 85*111/100 || sp != 20*116/100 {
		t.Fatalf("hp %d sp %d", hp, sp)
	}
}

// TestRathenaJobDB loads the real job database and checks the built-in Novice matches it.
func TestRathenaJobDB(t *testing.T) {
	root := os.Getenv("RATHENA_DIR")
	if root == "" {
		t.Skip("set RATHENA_DIR to a rathena folder to run")
	}
	db, err := LoadJobDB(root, "pre-re")
	if err != nil {
		t.Fatal(err)
	}
	got, want := db[jobNovice], builtinNovice()
	if got.MaxWeight != want.MaxWeight || got.BaseASPD != want.BaseASPD || got.MaxBaseLevel != want.MaxBaseLevel ||
		got.MaxJobLevel != want.MaxJobLevel || !reflect.DeepEqual(got.Bonus, want.Bonus) ||
		!reflect.DeepEqual(got.JobExp, want.JobExp) || !reflect.DeepEqual(got.BaseExp[:10], want.BaseExp) ||
		!reflect.DeepEqual(got.BaseHP, want.BaseHP) || !reflect.DeepEqual(got.BaseSP, want.BaseSP) {
		t.Fatalf("novice differs:\n got %+v\nwant %+v", got, want)
	}
	t.Logf("%d classes; swordman lv99 hp %d, knight max weight %d", len(db), db[1].baseHP(99), db[7].MaxWeight)
}
