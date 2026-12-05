package main

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Server item types, rathena mmo.hpp enum item_types.
const (
	itHealing      = 0
	itUsable       = 2
	itEtc          = 3
	itArmor        = 4
	itWeapon       = 5
	itCard         = 6
	itPetEgg       = 7
	itPetArmor     = 8
	itAmmo         = 10
	itDelayConsume = 11
	itShadowGear   = 12
	itCash         = 18
)

var itemTypeNames = map[string]byte{
	"healing": itHealing, "usable": itUsable, "etc": itEtc, "armor": itArmor, "weapon": itWeapon,
	"card": itCard, "petegg": itPetEgg, "petarmor": itPetArmor, "ammo": itAmmo,
	"delayconsume": itDelayConsume, "shadowgear": itShadowGear, "cash": itCash,
}

// Equip location bits, rathena mmo.hpp enum equip_pos.
const (
	eqpHeadLow        = 0x000001
	eqpHandR          = 0x000002
	eqpGarment        = 0x000004
	eqpAccR           = 0x000008
	eqpArmor          = 0x000010
	eqpHandL          = 0x000020
	eqpShoes          = 0x000040
	eqpAccL           = 0x000080
	eqpHeadTop        = 0x000100
	eqpHeadMid        = 0x000200
	eqpCostumeHeadTop = 0x000400
	eqpCostumeHeadMid = 0x000800
	eqpCostumeHeadLow = 0x001000
	eqpCostumeGarment = 0x002000
	eqpAmmo           = 0x008000
	eqpShadowArmor    = 0x010000
	eqpShadowWeapon   = 0x020000
	eqpShadowShield   = 0x040000
	eqpShadowShoes    = 0x080000
	eqpShadowAccR     = 0x100000
	eqpShadowAccL     = 0x200000

	// eqpVisible are the locations whose items carry a sprite view id (pc.hpp EQP_VISIBLE for clients since 2011).
	eqpVisible = eqpHeadLow | eqpHeadMid | eqpHeadTop | eqpGarment |
		eqpCostumeHeadTop | eqpCostumeHeadMid | eqpCostumeHeadLow | eqpCostumeGarment
)

// equipLocationNames are the Locations keys of item_db.yml (script_constants.hpp EQP_*), lower case.
var equipLocationNames = map[string]uint32{
	"head_low": eqpHeadLow, "head_mid": eqpHeadMid, "head_top": eqpHeadTop,
	"right_hand": eqpHandR, "left_hand": eqpHandL, "both_hand": eqpHandR | eqpHandL,
	"armor": eqpArmor, "shoes": eqpShoes, "garment": eqpGarment,
	"right_accessory": eqpAccR, "left_accessory": eqpAccL, "both_accessory": eqpAccR | eqpAccL,
	"costume_head_top": eqpCostumeHeadTop, "costume_head_mid": eqpCostumeHeadMid,
	"costume_head_low": eqpCostumeHeadLow, "costume_garment": eqpCostumeGarment, "ammo": eqpAmmo,
	"shadow_armor": eqpShadowArmor, "shadow_weapon": eqpShadowWeapon, "shadow_shield": eqpShadowShield,
	"shadow_shoes": eqpShadowShoes, "shadow_right_accessory": eqpShadowAccR, "shadow_left_accessory": eqpShadowAccL,
	"shadow_both_accessory": eqpShadowAccR | eqpShadowAccL,
}

type itemDef struct {
	AegisName, Name string
	Type            byte   // server type (it*); clientType converts it for packets
	Loc             uint32 // where it can be worn
	View            uint16 // sprite id of headgear, garments and shields; 0 for weapons, which show by item ID
	Atk, Def        int
	Weight          int // tenths, like maxWeight
	Slots           int
	EquipLevel      int
	WeaponType      byte     // w* for weapons (SubType)
	Range           int      // attack range in cells, weapons
	WeaponLevel     int      // 1-4, weapons
	Heal            itemHeal // what using it restores, from a Script of just "itemheal hp,sp;"
}

// itemHeal is the script command itemheal with fixed or rand(min,max) amounts.
type itemHeal struct {
	On                         bool
	HPMin, HPMax, SPMin, SPMax int
}

func (h itemHeal) roll() (hp, sp int) {
	return h.HPMin + rand.IntN(h.HPMax-h.HPMin+1), h.SPMin + rand.IntN(h.SPMax-h.SPMin+1)
}

var itemHealScript = regexp.MustCompile(`^itemheal\s+(\d+|rand\(\s*(\d+)\s*,\s*(\d+)\s*\))\s*,\s*(\d+|rand\(\s*(\d+)\s*,\s*(\d+)\s*\))\s*;$`)

// parseItemHeal understands scripts that are exactly one itemheal, the form of nearly every potion, herb and fruit.
// shortcut: no script engine, so anything else (percentheal, conditions, status changes) is not usable yet.
func parseItemHeal(script string) itemHeal {
	m := itemHealScript.FindStringSubmatch(strings.TrimSpace(script))
	if m == nil {
		return itemHeal{}
	}
	amounts := func(whole, lo, hi string) (int, int) {
		if lo == "" {
			n, _ := strconv.Atoi(whole)
			return n, n
		}
		a, _ := strconv.Atoi(lo)
		b, _ := strconv.Atoi(hi)
		return min(a, b), max(a, b)
	}
	h := itemHeal{On: true}
	h.HPMin, h.HPMax = amounts(m[1], m[2], m[3])
	h.SPMin, h.SPMax = amounts(m[4], m[5], m[6])
	return h
}

// stackable is rathena item_data::isStackable: everything but equipment and pet eggs/armor.
func (d itemDef) stackable() bool {
	switch d.Type {
	case itWeapon, itArmor, itPetEgg, itPetArmor, itShadowGear:
		return false
	}
	return true
}

// clientType is clif.cpp itemtype(): pet eggs show as armor, shadow gear as weapon or armor.
func (d itemDef) clientType() byte {
	switch d.Type {
	case itPetEgg:
		return itArmor
	case itShadowGear:
		if d.Loc&eqpShadowWeapon != 0 {
			return itWeapon
		}
		return itArmor
	}
	return d.Type
}

// itemDB is the item database. It starts with a few novice items (values from rathena db/pre-re/item_db_equip.yml)
// so the server and tests work without rathena; LoadItemDB replaces it with the full rathena database.
var itemDB = map[uint32]itemDef{
	1201: {AegisName: "Knife", Name: "Knife", Type: itWeapon, WeaponType: wDagger, Loc: eqpHandR, Atk: 17, Weight: 400, Slots: 3, EquipLevel: 1, Range: 1, WeaponLevel: 1},
	1207: {AegisName: "Main_Gauche", Name: "Main Gauche", Type: itWeapon, WeaponType: wDagger, Loc: eqpHandR, Atk: 43, Weight: 600, Slots: 3, EquipLevel: 1, Range: 1, WeaponLevel: 1},
	1213: {AegisName: "Dagger", Name: "Dagger", Type: itWeapon, WeaponType: wDagger, Loc: eqpHandR, Atk: 73, Weight: 600, Slots: 2, EquipLevel: 12, Range: 1, WeaponLevel: 2},
	1101: {AegisName: "Sword", Name: "Sword", Type: itWeapon, WeaponType: w1hSword, Loc: eqpHandR, Atk: 25, Weight: 500, Slots: 3, EquipLevel: 2, Range: 1, WeaponLevel: 1},
	2101: {AegisName: "Guard", Name: "Guard", Type: itArmor, Loc: eqpHandL, View: 1, Def: 3, Weight: 300},
	2220: {AegisName: "Hat", Name: "Hat", Type: itArmor, Loc: eqpHeadTop, View: 16, Def: 2, Weight: 200},
	2301: {AegisName: "Cotton_Shirt", Name: "Cotton Shirt", Type: itArmor, Loc: eqpArmor, Def: 1, Weight: 100},
	2401: {AegisName: "Sandals", Name: "Sandals", Type: itArmor, Loc: eqpShoes, Def: 1, Weight: 200},
	2501: {AegisName: "Hood", Name: "Hood", Type: itArmor, Loc: eqpGarment, Def: 1, Weight: 200},
	501:  {AegisName: "Red_Potion", Name: "Red Potion", Type: itHealing, Weight: 70, Heal: itemHeal{On: true, HPMin: 45, HPMax: 65}},
}

// itemByName maps lower-case AegisNames to IDs, for @item.
var itemByName = indexItemNames(itemDB)

func indexItemNames(db map[uint32]itemDef) map[string]uint32 {
	m := make(map[string]uint32, len(db))
	for id, d := range db {
		m[strings.ToLower(d.AegisName)] = id
	}
	return m
}

// LoadItemDB reads rathena's item database below root (the rathena folder): db/<mode>/item_db.yml with its
// imports, then db/import/item_db.yml, where later entries override fields of earlier ones like in rathena.
// mode is "pre-re" or "re".
func LoadItemDB(root, mode string) (map[uint32]itemDef, error) {
	raw := map[uint32]map[string]any{}
	if err := loadByID(root, filepath.Join("db", mode, "item_db.yml"), raw, true); err != nil {
		return nil, err
	}
	if err := loadByID(root, filepath.Join("db", "import", "item_db.yml"), raw, false); err != nil {
		return nil, err
	}
	db := make(map[uint32]itemDef, len(raw))
	for id, fields := range raw {
		d, err := itemFromYAML(fields)
		if err != nil {
			return nil, fmt.Errorf("item %d: %w", id, err)
		}
		db[id] = d
	}
	return db, nil
}

type idDBFile struct {
	Body   []map[string]any `yaml:"Body"`
	Footer struct {
		Imports []struct {
			Path string `yaml:"Path"`
		} `yaml:"Imports"`
	} `yaml:"Footer"`
}

// loadByID reads a rathena YAML database keyed by Id (item_db, mob_db) and its Footer imports into raw,
// later entries overriding the fields they name.
func loadByID(root, rel string, raw map[uint32]map[string]any, required bool) error {
	data, err := os.ReadFile(filepath.Join(root, rel))
	if os.IsNotExist(err) && !required {
		return nil
	}
	if err != nil {
		return err
	}
	var f idDBFile
	if err := yaml.Unmarshal(data, &f); err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	for _, entry := range f.Body {
		id, ok := yamlInt(entry["Id"])
		if !ok || id <= 0 {
			return fmt.Errorf("%s: entry without a valid Id: %v", rel, entry["AegisName"])
		}
		if old := raw[uint32(id)]; old != nil {
			for k, v := range entry {
				old[k] = v
			}
		} else {
			raw[uint32(id)] = entry
		}
	}
	for _, imp := range f.Footer.Imports {
		if err := loadByID(root, filepath.FromSlash(imp.Path), raw, false); err != nil {
			return err
		}
	}
	return nil
}

func yamlInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case uint64:
		return int(n), true
	}
	return 0, false
}

// itemFromYAML converts one merged item_db.yml entry; missing fields take rathena's defaults.
// shortcut: only the fields this server uses (no scripts, jobs, gender, refine or trade flags yet).
func itemFromYAML(f map[string]any) (itemDef, error) {
	d := itemDef{Type: itEtc}
	d.AegisName, _ = f["AegisName"].(string)
	d.Name, _ = f["Name"].(string)
	if t, ok := f["Type"].(string); ok {
		typ, known := itemTypeNames[strings.ToLower(t)]
		if !known {
			return d, fmt.Errorf("unknown Type %q", t)
		}
		d.Type = typ
	}
	if locs, ok := f["Locations"].(map[string]any); ok {
		// the YAML key order is lost in a map, so clear first and set after: deterministic, and an
		// override like "Right_Hand: false, Both_Hand: true" ends up two-handed
		var set, clear uint32
		for name, on := range locs {
			bits, known := equipLocationNames[strings.ToLower(name)]
			if !known {
				return d, fmt.Errorf("unknown location %q", name)
			}
			if on == true {
				set |= bits
			} else {
				clear |= bits
			}
		}
		d.Loc = d.Loc&^clear | set
	}
	view, _ := yamlInt(f["View"])
	d.View = uint16(view)
	d.Atk, _ = yamlInt(f["Attack"])
	d.Range, _ = yamlInt(f["Range"])
	if d.Type == itWeapon {
		d.WeaponLevel = 1 // the default for weapons
		if v, ok := yamlInt(f["WeaponLevel"]); ok {
			d.WeaponLevel = v
		}
	}
	d.Def, _ = yamlInt(f["Defense"])
	d.Weight, _ = yamlInt(f["Weight"])
	d.Slots, _ = yamlInt(f["Slots"])
	d.EquipLevel, _ = yamlInt(f["EquipLevelMin"])
	if sub, ok := f["SubType"].(string); ok && d.Type == itWeapon {
		w, known := weaponTypeNames[strings.ToLower(sub)]
		if !known {
			return d, fmt.Errorf("unknown weapon SubType %q", sub)
		}
		d.WeaponType = w
	}
	if script, ok := f["Script"].(string); ok && (d.Type == itHealing || d.Type == itUsable) {
		d.Heal = parseItemHeal(script)
	}
	// itemdb.cpp: shields without a view id show as a Guard
	if d.Type == itArmor && d.Loc&eqpHandL != 0 && d.View == 0 {
		d.View = 1
	}
	return d, nil
}
