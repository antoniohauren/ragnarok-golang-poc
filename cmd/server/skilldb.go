package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Skill target types, rathena skill.hpp e_skill_inf (the client's skill "type").
const (
	infPassive = 0x00
	infAttack  = 0x01
	infGround  = 0x02
	infSelf    = 0x04
	infSupport = 0x10
	infTrap    = 0x20
)

// skillInfNames are the TargetType values of skill_db.yml, lower case.
var skillInfNames = map[string]uint32{"passive": infPassive, "attack": infAttack, "ground": infGround,
	"self": infSelf, "support": infSupport, "trap": infTrap}

// Skills this server refers to by ID.
const (
	skNVBasic    = 1   // NV_BASIC, Basic Skill
	skSMBash     = 5   // SM_BASH
	skNVFirstAid = 142 // NV_FIRSTAID
)

// Skill attack types, the Type of skill_db.yml (rathena e_battle_flag BF_WEAPON, BF_MAGIC, BF_MISC).
const (
	skillTypeNone = iota
	skillTypeWeapon
	skillTypeMagic
	skillTypeMisc
)

var skillTypeNames = map[string]int{"none": skillTypeNone, "weapon": skillTypeWeapon, "magic": skillTypeMagic,
	"misc": skillTypeMisc}

// skillDef is one skill of rathena's skill_db.yml (s_skill_db).
// shortcut: what the skill list and the common skill-use flow need (name, levels, target type, attack type,
// range, hits, cast time, after-cast delay, SP cost, weapon requirement, learn flags); no elements, splash,
// HP/item/ammo/status requirements, walk delays, cooldowns or units yet.
type skillDef struct {
	ID                     uint16
	Name                   string // e.g. NV_BASIC
	Desc                   string // e.g. Basic Skill
	MaxLevel               int
	Inf                    uint32
	Type                   int    // skillType*: weapon, magic or misc attack
	NoDamage               bool   // DamageFlags NoDamage: skill_castend_nodamage_id instead of the damage path
	Range                  []int  // by level - 1; a single value covers every level
	HitCount               []int  // HitCount by level - 1: the hits shown
	CastTime               []int  // CastTime in ms by level - 1
	Delay                  []int  // AfterCastActDelay in ms by level - 1
	CastNoDex              bool   // CastTimeFlags IgnoreDex: DEX does not shorten the cast
	CastCancel             bool   // CastCancel: being hit interrupts the cast (rathena's default is true)
	SP                     []int  // SpCost by level - 1
	Weapons                uint64 // Requires Weapon, a bit per weapon type; 0 is any weapon
	Quest, Wedding, Spirit bool   // IsQuest, IsWedding, IsSpirit: not learned with skill points
}

// perLevel is skill_get_* for a per-level table: 0 below level 1, the last given value past the end.
// shortcut: rathena extrapolates a linear series past the last listed level; the last value is kept instead.
func perLevel(t []int, lv int) int {
	if lv < 1 || len(t) == 0 {
		return 0
	}
	return t[min(lv, len(t))-1]
}

func (d *skillDef) sp(lv int) int { return perLevel(d.SP, lv) }

// castTime is skill_get_cast, delay skill_get_delay and hits skill_get_num.
func (d *skillDef) castTime(lv int) int { return perLevel(d.CastTime, lv) }
func (d *skillDef) delay(lv int) int    { return perLevel(d.Delay, lv) }
func (d *skillDef) hits(lv int) int     { return perLevel(d.HitCount, lv) }

// weaponOK is the Weapon part of skill_check_condition_castbegin (pc_check_weapontype).
func (d *skillDef) weaponOK(weaponType int) bool {
	return d.Weapons == 0 || d.Weapons&(1<<weaponType) != 0
}

// range2 is skill_get_range2 for a player: a negative range is the same distance (battle_config
// skillrange_from_weapon is off by default).
// shortcut: no Vulture's Eye / Snake Eye style range bonuses.
func (d *skillDef) range2(lv int) int { return abs(perLevel(d.Range, lv)) }

// skillDB holds the skills by ID; without -rathena only the Novice's.
var skillDB = map[uint16]*skillDef{
	skNVBasic: {ID: skNVBasic, Name: "NV_BASIC", Desc: "Basic Skill", MaxLevel: 9, CastCancel: true},
	skNVFirstAid: {ID: skNVFirstAid, Name: "NV_FIRSTAID", Desc: "First Aid", MaxLevel: 1, Inf: infSelf, NoDamage: true,
		HitCount: []int{1}, CastCancel: true, SP: []int{3}, Quest: true},
}

// skillByName finds a skill ID by its name (skill_name2id).
var skillByName = indexSkillNames(skillDB)

func indexSkillNames(db map[uint16]*skillDef) map[string]uint16 {
	m := make(map[string]uint16, len(db))
	for id, d := range db {
		m[strings.ToUpper(d.Name)] = id
	}
	return m
}

// LoadSkillDB reads db/<mode>/skill_db.yml with its imports, then db/import/skill_db.yml, like rathena's
// SkillDatabase.
func LoadSkillDB(root, mode string) (map[uint16]*skillDef, error) {
	raw := map[uint32]map[string]any{}
	if err := loadByID(root, filepath.Join("db", mode, "skill_db.yml"), raw, true); err != nil {
		return nil, err
	}
	if err := loadByID(root, filepath.Join("db", "import", "skill_db.yml"), raw, false); err != nil {
		return nil, err
	}
	db := make(map[uint16]*skillDef, len(raw))
	for id, f := range raw {
		d, err := skillFromYAML(f)
		if err != nil {
			return nil, fmt.Errorf("skill %d: %w", id, err)
		}
		d.ID = uint16(id)
		db[d.ID] = d
	}
	return db, nil
}

// skillFromYAML converts a merged skill_db.yml entry.
func skillFromYAML(f map[string]any) (*skillDef, error) {
	d := &skillDef{}
	d.Name, _ = f["Name"].(string)
	d.Desc, _ = f["Description"].(string)
	if d.Name == "" {
		return nil, fmt.Errorf("no Name")
	}
	var ok bool
	if d.MaxLevel, ok = yamlInt(f["MaxLevel"]); !ok || d.MaxLevel < 1 {
		return nil, fmt.Errorf("%s: bad MaxLevel %v", d.Name, f["MaxLevel"])
	}
	if t, isStr := f["TargetType"].(string); isStr {
		inf, known := skillInfNames[strings.ToLower(t)]
		if !known {
			return nil, fmt.Errorf("%s: bad TargetType %s", d.Name, t)
		}
		d.Inf = inf
	}
	if t, isStr := f["Type"].(string); isStr {
		typ, known := skillTypeNames[strings.ToLower(t)]
		if !known {
			return nil, fmt.Errorf("%s: bad Type %s", d.Name, t)
		}
		d.Type = typ
	}
	if dmg, isMap := f["DamageFlags"].(map[string]any); isMap {
		d.NoDamage = dmg["NoDamage"] == true
	}
	d.Range = levelValues(f["Range"], "Size")
	d.HitCount = levelValues(f["HitCount"], "Count")
	d.CastTime = levelValues(f["CastTime"], "Time")
	d.Delay = levelValues(f["AfterCastActDelay"], "Time")
	d.CastCancel = f["CastCancel"] != false
	if flags, isMap := f["CastTimeFlags"].(map[string]any); isMap {
		d.CastNoDex = flags["IgnoreDex"] == true
	}
	if req, isMap := f["Requires"].(map[string]any); isMap {
		d.SP = levelValues(req["SpCost"], "Amount")
		if w, isMap := req["Weapon"].(map[string]any); isMap {
			for name, on := range w {
				if strings.EqualFold(name, "All") {
					continue // every weapon, as with no Weapon node
				}
				typ, known := weaponTypeNames[strings.ToLower(name)]
				if !known {
					return nil, fmt.Errorf("%s: bad Weapon %s", d.Name, name)
				}
				if on == true {
					d.Weapons |= 1 << typ
				}
			}
		}
	}
	if flags, isMap := f["Flags"].(map[string]any); isMap {
		d.Quest = flags["IsQuest"] == true
		d.Wedding = flags["IsWedding"] == true
		d.Spirit = flags["IsSpirit"] == true
	}
	return d, nil
}

// levelValues is SkillDatabase::parseNode: a single value for every level, or a list of {Level, <key>}.
func levelValues(node any, key string) []int {
	if v, ok := yamlInt(node); ok {
		return []int{v}
	}
	var t []int
	levelList(node, key, &t)
	return t
}

// treeEntry is one skill of a class's tree (s_skill_tree_entry).
type treeEntry struct {
	MaxLv          int
	BaseLv, JobLv  int            // base / job level needed to unlock it
	Need           map[uint16]int // skills and levels needed to unlock it
	ExcludeInherit bool           // classes inheriting this tree do not get it
}

// skillTree is a class's skill tree (s_skill_tree): its own skills plus those inherited.
type skillTree struct {
	Inherit []uint16
	Skills  map[uint16]*treeEntry
}

// skillTrees holds the trees by class; without -rathena only the Novice's.
var skillTrees = map[uint16]*skillTree{
	jobNovice: {Skills: map[uint16]*treeEntry{skNVBasic: {MaxLv: 9}, skNVFirstAid: {MaxLv: 1}}},
}

// LoadSkillTree reads db/skill_tree.yml and the imports for mode, like rathena's SkillTreeDatabase, using
// skills to resolve skill names.
func LoadSkillTree(root, mode string, skills map[string]uint16) (map[uint16]*skillTree, error) {
	want := "prerenewal"
	if mode == "re" {
		want = "renewal"
	}
	db := map[uint16]*skillTree{}
	if err := loadTreeFile(root, "db/skill_tree.yml", want, skills, db, true); err != nil {
		return nil, err
	}
	inheritTrees(db)
	return db, nil
}

func loadTreeFile(root, rel, mode string, skills map[string]uint16, db map[uint16]*skillTree, required bool) error {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if os.IsNotExist(err) && !required {
		return nil
	}
	if err != nil {
		return err
	}
	var f jobDBFile // same Body + Footer Imports with Mode
	if err := yaml.Unmarshal(data, &f); err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	for _, entry := range f.Body {
		name, _ := entry["Job"].(string)
		jobID, ok := jobByName[strings.ToUpper(strings.ReplaceAll(name, "_", ""))]
		if !ok {
			return fmt.Errorf("%s: unknown job %q", rel, name)
		}
		t := db[jobID]
		if t == nil {
			t = &skillTree{Skills: map[uint16]*treeEntry{}}
			db[jobID] = t
		}
		if err := t.apply(entry, skills); err != nil {
			return fmt.Errorf("%s: %s: %w", rel, name, err)
		}
	}
	for _, imp := range f.Footer.Imports {
		if imp.Mode != "" && strings.ToLower(imp.Mode) != mode {
			continue
		}
		if err := loadTreeFile(root, imp.Path, mode, skills, db, false); err != nil {
			return err
		}
	}
	return nil
}

// apply merges one Body entry into t (SkillTreeDatabase::parseBodyNode). Unknown skills are logged and
// skipped.
func (t *skillTree) apply(e map[string]any, skills map[string]uint16) error {
	if inherit, ok := e["Inherit"].(map[string]any); ok {
		for name, on := range inherit {
			id, known := jobByName[strings.ToUpper(strings.ReplaceAll(name, "_", ""))]
			if !known {
				return fmt.Errorf("unknown inherited job %q", name)
			}
			i := indexOf(t.Inherit, id)
			switch {
			case on == true && i < 0:
				t.Inherit = append(t.Inherit, id)
			case on != true && i >= 0:
				t.Inherit = append(t.Inherit[:i], t.Inherit[i+1:]...)
			}
		}
	}
	list, _ := e["Tree"].([]any)
	for _, node := range list {
		m, _ := node.(map[string]any)
		name, _ := m["Name"].(string)
		id, ok := skills[strings.ToUpper(name)]
		if !ok {
			log.Printf("skill tree: unknown skill %q, skipped", name)
			continue
		}
		maxLv, ok := yamlInt(m["MaxLevel"])
		if !ok {
			return fmt.Errorf("%s: no MaxLevel", name)
		}
		en := t.Skills[id]
		if en == nil {
			en = &treeEntry{Need: map[uint16]int{}}
			t.Skills[id] = en
		}
		en.MaxLv = maxLv
		if v, ok := yamlInt(m["BaseLevel"]); ok {
			en.BaseLv = v
		}
		if v, ok := yamlInt(m["JobLevel"]); ok {
			en.JobLv = v
		}
		if v, ok := m["Exclude"].(bool); ok {
			en.ExcludeInherit = v
		}
		reqs, _ := m["Requires"].([]any)
		for _, r := range reqs {
			rm, _ := r.(map[string]any)
			rname, _ := rm["Name"].(string)
			rid, ok := skills[strings.ToUpper(rname)]
			if !ok {
				return fmt.Errorf("%s: unknown required skill %q", name, rname)
			}
			lv, _ := yamlInt(rm["Level"])
			if lv == 0 {
				delete(en.Need, rid)
			} else {
				en.Need[rid] = lv
			}
		}
	}
	return nil
}

func indexOf(list []uint16, v uint16) int {
	for i, x := range list {
		if x == v {
			return i
		}
	}
	return -1
}

// inheritTrees is SkillTreeDatabase::loadingFinished: each class gets the own (not inherited) skills of the
// classes it inherits, except excluded ones and those it lists itself; then skills with MaxLevel 0 go.
// shortcut: no capping of BaseLevel/JobLevel requirements to the class's max levels.
func inheritTrees(db map[uint16]*skillTree) {
	added := map[uint16]map[uint16]*treeEntry{}
	for id, t := range db {
		for _, from := range t.Inherit {
			src := db[from]
			if src == nil {
				continue
			}
			for sk, en := range src.Skills {
				if en.ExcludeInherit || t.Skills[sk] != nil {
					continue
				}
				if added[id] == nil {
					added[id] = map[uint16]*treeEntry{}
				}
				added[id][sk] = en // a later inheritance replaces an earlier one
			}
		}
	}
	for id, skills := range added {
		for sk, en := range skills {
			db[id].Skills[sk] = en
		}
	}
	for _, t := range db {
		for sk, en := range t.Skills {
			if en.MaxLv == 0 {
				delete(t.Skills, sk)
			}
		}
	}
}
