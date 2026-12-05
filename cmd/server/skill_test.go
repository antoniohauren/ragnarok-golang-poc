package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLoadSkillDB(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "db", "pre-re", "skill_db.yml"), `
Body:
  - Id: 1
    Name: NV_BASIC
    Description: Basic Skill
    MaxLevel: 9
  - Id: 2
    Name: SM_SWORD
    MaxLevel: 10
  - Id: 5
    Name: SM_BASH
    MaxLevel: 10
    TargetType: Attack
    Range: -1
    Requires:
      SpCost:
        - Level: 1
          Amount: 8
        - Level: 6
          Amount: 15
  - Id: 7
    Name: SM_MAGNUM
    MaxLevel: 10
    TargetType: Self
    Requires:
      SpCost: 30
  - Id: 143
    Name: NV_TRICKDEAD
    MaxLevel: 1
    TargetType: Self
    Flags:
      IsQuest: true
Footer:
  Imports:
  - Path: db/import/skill_db.yml
`)
	writeFile(t, filepath.Join(root, "db", "import", "skill_db.yml"), `
Body:
  - Id: 2
    Name: SM_SWORD
    MaxLevel: 5
`)
	db, err := LoadSkillDB(root, "pre-re")
	if err != nil {
		t.Fatal(err)
	}
	bash := db[5]
	if bash.Name != "SM_BASH" || bash.Inf != infAttack || bash.range2(3) != 1 || bash.sp(1) != 8 || bash.sp(6) != 15 ||
		bash.sp(10) != 15 || bash.sp(0) != 0 {
		t.Fatalf("bash %+v", bash)
	}
	if db[7].sp(4) != 30 || db[7].Inf != infSelf || !db[143].Quest || db[2].MaxLevel != 5 || db[1].Desc != "Basic Skill" {
		t.Fatalf("magnum %+v trickdead %+v sword %+v", db[7], db[143], db[2])
	}

	writeFile(t, filepath.Join(root, "db", "skill_tree.yml"), `
Footer:
  Imports:
  - Path: db/pre-re/skill_tree.yml
    Mode: Prerenewal
  - Path: db/re/skill_tree.yml
    Mode: Renewal
`)
	writeFile(t, filepath.Join(root, "db", "re", "skill_tree.yml"), `
Body:
  - Job: Novice
    Tree:
      - Name: SM_BASH
        MaxLevel: 10
`)
	writeFile(t, filepath.Join(root, "db", "pre-re", "skill_tree.yml"), `
Body:
  - Job: Novice
    Tree:
      - Name: NV_BASIC
        MaxLevel: 9
      - Name: NV_TRICKDEAD
        MaxLevel: 1
        Exclude: true
  - Job: Swordman
    Inherit:
      Novice: true
    Tree:
      - Name: SM_SWORD
        MaxLevel: 10
      - Name: SM_BASH
        MaxLevel: 10
      - Name: SM_MAGNUM
        MaxLevel: 10
        JobLevel: 2
        Requires:
          - Name: SM_BASH
            Level: 5
      - Name: NO_SUCH_SKILL
        MaxLevel: 1
`)
	trees, err := LoadSkillTree(root, "pre-re", indexSkillNames(db))
	if err != nil {
		t.Fatal(err)
	}
	nov, sw := trees[jobNovice], trees[1]
	if len(nov.Skills) != 2 || nov.Skills[5] != nil {
		t.Fatalf("novice tree %+v", nov.Skills)
	}
	if sw.Skills[1] == nil || sw.Skills[143] != nil || len(sw.Skills) != 4 {
		t.Fatalf("swordman tree %+v", sw.Skills)
	}
	if m := sw.Skills[7]; m.JobLv != 2 || !reflect.DeepEqual(m.Need, map[uint16]int{5: 5}) {
		t.Fatalf("magnum entry %+v", m)
	}
}

func TestSkillList(t *testing.T) {
	c := &Character{Class: jobNovice, BaseLevel: 1, JobLevel: 1}
	// First Aid is a quest skill: not on the list until learned
	if got := skillList(c); !reflect.DeepEqual(got, []knownSkill{{skNVBasic, 0}}) {
		t.Fatalf("list %+v", got)
	}
	c.Skills = map[uint16]int{skNVBasic: 2, skNVFirstAid: 1}
	if got := skillList(c); !reflect.DeepEqual(got, []knownSkill{{skNVBasic, 2}, {skNVFirstAid, 1}}) {
		t.Fatalf("list %+v", got)
	}
	if checkSkill(c, skNVBasic) != 2 || checkSkill(c, 5) != 0 {
		t.Fatal("checkSkill")
	}
	b := skillListPacket(c)
	if len(b) != 4+2*37 || le.Uint16(b) != 0x010f || int(le.Uint16(b[2:])) != len(b) {
		t.Fatalf("list packet % x", b)
	}
	basic, aid := b[4:], b[4+37:]
	if le.Uint16(basic) != skNVBasic || le.Uint16(basic[6:]) != 2 || string(basic[12:20]) != "NV_BASIC" || basic[36] != 1 {
		t.Fatalf("basic % x", basic[:37])
	}
	if le.Uint16(aid) != skNVFirstAid || le.Uint32(aid[2:]) != infSelf || le.Uint16(aid[8:]) != 3 || aid[36] != 0 {
		t.Fatalf("first aid % x", aid[:37])
	}
}

func TestSkillUp(t *testing.T) {
	s := NewMapServer(NewCharServer(nil))
	c := &Character{Class: jobNovice, BaseLevel: 1, JobLevel: 3, SkillPoint: 2}
	sess := drained(t, c, 10, 10)
	for range 3 { // the third has no skill point left
		if err := s.skillUp(sess, skNVBasic); err != nil {
			t.Fatal(err)
		}
	}
	s.skillUp(sess, skNVFirstAid) // not on the list
	if c.Skills[skNVBasic] != 2 || c.SkillPoint != 0 || c.Skills[skNVFirstAid] != 0 {
		t.Fatalf("skills %v points %d", c.Skills, c.SkillPoint)
	}
	c.Skills[skNVBasic], c.SkillPoint = 9, 1
	s.skillUp(sess, skNVBasic) // already at the tree max
	if c.Skills[skNVBasic] != 9 || c.SkillPoint != 1 {
		t.Fatalf("raised past max: %v", c.Skills)
	}
	b := skillUpdate(c, skNVBasic, 9)
	if len(b) != 11 || le.Uint16(b) != 0x010e || le.Uint16(b[2:]) != skNVBasic || le.Uint16(b[4:]) != 9 || b[10] != 0 {
		t.Fatalf("update % x", b)
	}
	if f := skillFail(skNVBasic, skillFailLevel, 2); len(f) != 14 || le.Uint16(f) != 0x0110 || le.Uint32(f[4:]) != 2 || f[12] != 0 {
		t.Fatalf("fail % x", f)
	}
}

// TestRathenaSkillDB loads the real skill database and tree and checks the built-in Novice entries match.
func TestRathenaSkillDB(t *testing.T) {
	root := os.Getenv("RATHENA_DIR")
	if root == "" {
		t.Skip("set RATHENA_DIR to a rathena folder to run")
	}
	db, err := LoadSkillDB(root, "pre-re")
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[uint16]*skillDef{skNVBasic: skillDB[skNVBasic], skNVFirstAid: skillDB[skNVFirstAid]} {
		got := db[id]
		if got.Name != want.Name || got.MaxLevel != want.MaxLevel || got.Inf != want.Inf || got.sp(1) != want.sp(1) ||
			got.Quest != want.Quest || got.NoDamage != want.NoDamage || got.Type != want.Type ||
			got.hits(1) != want.hits(1) || got.CastCancel != want.CastCancel {
			t.Fatalf("skill %d: got %+v want %+v", id, got, want)
		}
	}
	// the skills with an implementation are the ones they should be
	if bash := db[skSMBash]; bash.Name != "SM_BASH" || bash.Type != skillTypeWeapon || bash.NoDamage || bash.range2(1) != 1 ||
		bash.sp(10) != 15 || !bash.weaponOK(wFist) || !bash.weaponOK(w1hSword) || bash.weaponOK(wBow) {
		t.Fatalf("bash %+v", bash)
	}
	if bolt := db[skillByNameIn(db, "MG_FIREBOLT")]; bolt.Type != skillTypeMagic || bolt.castTime(1) != 700 ||
		bolt.delay(1) != 1000 || bolt.hits(3) != 3 {
		t.Fatalf("fire bolt %+v", bolt)
	}
	trees, err := LoadSkillTree(root, "pre-re", indexSkillNames(db))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(trees[jobNovice].Skills[skNVBasic].MaxLv, 9) || trees[jobNovice].Skills[skNVFirstAid] == nil {
		t.Fatalf("novice tree %+v", trees[jobNovice].Skills)
	}
	knight := trees[jobIDs["KNIGHT"]]
	bash, magnum := skillByNameIn(db, "SM_BASH"), skillByNameIn(db, "SM_MAGNUM")
	if knight.Skills[skNVBasic] == nil || knight.Skills[bash] == nil || knight.Skills[skillByNameIn(db, "NV_TRICKDEAD")] != nil {
		t.Fatal("knight does not inherit right")
	}
	if knight.Skills[magnum].Need[bash] != 5 {
		t.Fatalf("magnum needs %v", knight.Skills[magnum].Need)
	}
}

func skillByNameIn(db map[uint16]*skillDef, name string) uint16 { return indexSkillNames(db)[name] }
