package main

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadItemDB(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "db", "pre-re", "item_db.yml"), `
Header:
  Type: ITEM_DB
  Version: 3
Footer:
  Imports:
  - Path: db/pre-re/item_db_equip.yml
  - Path: db/pre-re/item_db_usable.yml
`)
	writeFile(t, filepath.Join(root, "db", "pre-re", "item_db_equip.yml"), `
Header:
  Type: ITEM_DB
  Version: 3
Body:
  - Id: 1201
    AegisName: Knife
    Name: Knife
    Type: Weapon
    SubType: Dagger
    Weight: 400
    Attack: 17
    Slots: 3
    Locations:
      Right_Hand: true
    EquipLevelMin: 1
    Script: |
      bonus bStr,1;
  - Id: 2104
    AegisName: Buckler
    Name: Buckler
    Type: Armor
    Defense: 4
    Locations:
      Left_Hand: true
  - Id: 2610
    AegisName: Gold_Ring
    Name: Gold Ring
    Type: Armor
    Locations:
      Both_Accessory: true
  - Id: 9001
    AegisName: Poring_Egg
    Name: Poring Egg
    Type: PetEgg
`)
	writeFile(t, filepath.Join(root, "db", "pre-re", "item_db_usable.yml"), `
Body:
  - Id: 501
    AegisName: Red_Potion
    Name: Red Potion
    Type: Healing
    Weight: 70
`)
	// db/import overrides only the fields it names
	writeFile(t, filepath.Join(root, "db", "import", "item_db.yml"), `
Body:
  - Id: 501
    Weight: 10
  - Id: 1201
    Locations:
      Right_Hand: false
      Both_Hand: true
`)
	db, err := LoadItemDB(root, "pre-re")
	if err != nil {
		t.Fatal(err)
	}
	if len(db) != 5 {
		t.Fatalf("%d items", len(db))
	}
	knife := db[1201]
	if knife.Type != itWeapon || knife.Atk != 17 || knife.Weight != 400 || knife.Loc != eqpHandR|eqpHandL || knife.stackable() {
		t.Fatalf("knife %+v", knife)
	}
	if p := db[501]; p.Type != itHealing || p.Weight != 10 || p.Name != "Red Potion" || !p.stackable() {
		t.Fatalf("potion %+v", p)
	}
	if b := db[2104]; b.View != 1 || b.Def != 4 { // shields default to the Guard view
		t.Fatalf("buckler %+v", b)
	}
	if r := db[2610]; r.Loc != eqpAccR|eqpAccL {
		t.Fatalf("ring %+v", r)
	}
	if e := db[9001]; e.clientType() != itArmor || e.stackable() {
		t.Fatalf("egg %+v", e)
	}
	if indexItemNames(db)["red_potion"] != 501 {
		t.Fatal("name index")
	}

	writeFile(t, filepath.Join(root, "db", "import", "item_db.yml"), "Body:\n  - Id: 1\n    Type: Bogus\n")
	if _, err := LoadItemDB(root, "pre-re"); err == nil {
		t.Fatal("unknown type accepted")
	}
}

func TestParseItemHeal(t *testing.T) {
	for script, want := range map[string]itemHeal{
		"itemheal rand(45,65),0;\n":                           {On: true, HPMin: 45, HPMax: 65},
		"itemheal 0,rand(40,60);":                             {On: true, SPMin: 40, SPMax: 60},
		"itemheal 19,0;":                                      {On: true, HPMin: 19, HPMax: 19},
		"itemheal rand(70,100),rand(20,40);":                  {On: true, HPMin: 70, HPMax: 100, SPMin: 20, SPMax: 40},
		"percentheal 25,0;":                                   {},
		"itemheal rand(45,65),0;\nsc_start SC_POISON,1000,0;": {},
	} {
		if got := parseItemHeal(script); got != want {
			t.Errorf("%q: %+v, want %+v", script, got, want)
		}
	}
	h := itemHeal{On: true, HPMin: 45, HPMax: 65}
	for range 100 {
		if hp, sp := h.roll(); hp < 45 || hp > 65 || sp != 0 {
			t.Fatalf("roll %d %d", hp, sp)
		}
	}
}

// TestRathenaItemDB loads the real database when RATHENA_DIR points at a rathena folder,
// and checks the built-in items agree with it.
func TestRathenaItemDB(t *testing.T) {
	root := os.Getenv("RATHENA_DIR")
	if root == "" {
		t.Skip("set RATHENA_DIR to a rathena folder to run")
	}
	db, err := LoadItemDB(root, "pre-re")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d items", len(db))
	for id, want := range itemDB {
		if got := db[id]; got != want {
			t.Errorf("built-in %d:\n have %+v\n real %+v", id, want, got)
		}
	}
}
