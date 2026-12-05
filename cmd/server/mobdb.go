package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// mobDef is one monster of rathena's mob_db.yml (s_mob_db).
// shortcut: the fields shown or needed for combat next; no skills, modes, race/element/size or MVP drops yet.
type mobDef struct {
	AegisName, Name       string
	Level, HP, SP         int
	BaseExp, JobExp       int
	Atk1, Atk2, Def, MDef int
	Stats                 [6]int // STR..LUK
	Range                 int    // attack range (rhw.range)
	ViewRange             int    // SkillRange (range2): how far an aggressive monster looks for targets
	ChaseRange            int    // range3: how far it keeps chasing without walking a new path
	WalkSpeed             int    // ms per cell
	AttackDelay           int
	AttackMotion          int
	DamageMotion          int
	MVP                   bool   // gives MVP exp
	Mode                  uint32 // md* flags, from Ai and Modes
	Size                  int    // sz*
	Element, ElementLevel int    // el*, 1-4
	Drops                 []mobDrop
}

// Monster mode flags, rathena mmo.hpp e_mode (the ones this server uses).
const (
	mdCanMove      = 0x1
	mdAggressive   = 0x4
	mdNoRandomWalk = 0x20
	mdCanAttack    = 0x80
)

// mobModeNames are the Modes keys of mob_db.yml this server uses, lower case.
var mobModeNames = map[string]uint32{"canmove": mdCanMove, "aggressive": mdAggressive,
	"norandomwalk": mdNoRandomWalk, "canattack": mdCanAttack}

// mobAIModes are the modes of each Ai type, rathena mob.hpp e_aegis_monstertype. Unknown types are 06 (none).
var mobAIModes = map[string]uint32{
	"01": 0x81, "02": 0x83, "03": 0x1089, "04": 0x3885, "05": 0x2085, "06": 0, "07": 0x108B, "08": 0x7085,
	"09": 0x3095, "10": 0x84, "11": 0x84, "12": 0x2085, "13": 0x308D, "17": 0x91, "19": 0x3095, "20": 0x3295,
	"21": 0x3695, "24": 0xA1, "25": 0x1, "26": 0xB695, "27": 0x8084, "ABR_PASSIVE": 0x21, "ABR_OFFENSIVE": 0xA5,
}

type mobDrop struct {
	Item string // AegisName
	Rate int    // in 1/10000
}

// mobDB holds the monsters, by ID. Empty without -rathena.
var mobDB = map[int]*mobDef{}

// LoadMobDB reads db/<mode>/mob_db.yml with its imports, then db/import/mob_db.yml, like rathena's MobDatabase.
func LoadMobDB(root, mode string) (map[int]*mobDef, error) {
	raw := map[uint32]map[string]any{}
	if err := loadByID(root, filepath.Join("db", mode, "mob_db.yml"), raw, true); err != nil {
		return nil, err
	}
	if err := loadByID(root, filepath.Join("db", "import", "mob_db.yml"), raw, false); err != nil {
		return nil, err
	}
	db := make(map[int]*mobDef, len(raw))
	for id, f := range raw {
		db[int(id)] = mobFromYAML(f)
	}
	return db, nil
}

// mobFromYAML converts a merged mob_db.yml entry; missing fields take rathena's defaults.
func mobFromYAML(f map[string]any) *mobDef {
	num := func(key string, def int) int {
		if v, ok := yamlInt(f[key]); ok {
			return v
		}
		return def
	}
	d := &mobDef{
		Level: num("Level", 1), HP: num("Hp", 1), SP: num("Sp", 1),
		BaseExp: num("BaseExp", 0), JobExp: num("JobExp", 0),
		Atk1: num("Attack", 0), Atk2: num("Attack2", 0), Def: num("Defense", 0), MDef: num("MagicDefense", 0),
		Range: num("AttackRange", 0), ViewRange: num("SkillRange", 0), ChaseRange: num("ChaseRange", 0),
		WalkSpeed:   num("WalkSpeed", walkSpeed),
		AttackDelay: num("AttackDelay", 0), AttackMotion: num("AttackMotion", 0), DamageMotion: num("DamageMotion", 0),
	}
	d.AegisName, _ = f["AegisName"].(string)
	d.Name, _ = f["Name"].(string)
	for i, k := range []string{"Str", "Agi", "Vit", "Int", "Dex", "Luk"} {
		d.Stats[i] = num(k, 1)
	}
	d.MVP = num("MvpExp", 0) > 0
	if s, ok := f["Size"].(string); ok {
		d.Size = sizeNames[strings.ToLower(s)]
	}
	if e, ok := f["Element"].(string); ok {
		d.Element = elementNames[strings.ToLower(e)]
	}
	d.ElementLevel = min(max(num("ElementLevel", 1), 1), 4)
	d.Mode = mobAIModes["06"]
	switch ai := f["Ai"].(type) { // "Ai: 02" may decode as a number
	case string:
		d.Mode = mobAIModes[ai]
	case int:
		d.Mode = mobAIModes[fmt.Sprintf("%02d", ai)]
	case float64: // 08 and 09 are not octal, so the YAML decoder reads them as floats
		d.Mode = mobAIModes[fmt.Sprintf("%02d", int(ai))]
	}
	if modes, ok := f["Modes"].(map[string]any); ok {
		for name, on := range modes {
			bit := mobModeNames[strings.ToLower(name)]
			if on == true {
				d.Mode |= bit
			} else {
				d.Mode &^= bit
			}
		}
	}
	if list, ok := f["Drops"].([]any); ok {
		for _, e := range list {
			m, _ := e.(map[string]any)
			item, _ := m["Item"].(string)
			rate, _ := yamlInt(m["Rate"])
			if item != "" && rate > 0 {
				d.Drops = append(d.Drops, mobDrop{item, rate})
			}
		}
	}
	return d
}

// mobByName finds a monster by AegisName, as spawn lines may name it (mobdb_search_aegisname).
func mobByName(db map[int]*mobDef, name string) (int, bool) {
	for id, d := range db {
		if strings.EqualFold(d.AegisName, name) {
			return id, true
		}
	}
	return 0, false
}

// mobSpawn is one "monster" line of an npc script (spawn_data): Num monsters of MobID kept on Map.
// X, Y is the center and XS, YS the spread; X = -1 means anywhere on the map.
type mobSpawn struct {
	Map            string
	X, Y, XS, YS   int
	MobID          int
	Name           string
	Level          int // 0: the database level
	Num            int
	Delay1, Delay2 int // respawn delay and its random variance, ms
	Boss           bool
}

// mobSpawns lists each map's spawns.
var mobSpawns = map[string][]mobSpawn{}

// LoadMobSpawns reads the monster lines of the scripts rathena loads from npc/scripts_monsters.conf and
// npc/<mode>/scripts_monsters.conf (the monster part of npc/<mode>/scripts_main.conf).
// shortcut: only monster/boss_monster lines; spawns made by scripts (monster/areamonster commands) are not loaded.
func LoadMobSpawns(root, mode string, db map[int]*mobDef) (map[string][]mobSpawn, error) {
	l := warpLoader{root: root, files: map[string]bool{}}
	for _, conf := range []string{"npc/scripts_monsters.conf", "npc/" + mode + "/scripts_monsters.conf"} {
		if err := l.conf(conf); err != nil {
			return nil, err
		}
	}
	all := map[string][]mobSpawn{}
	for _, file := range l.order {
		if !l.files[file] {
			continue
		}
		list, err := parseMobFile(filepath.Join(root, filepath.FromSlash(file)), db)
		if err != nil {
			return nil, err
		}
		for _, s := range list {
			all[s.Map] = append(all[s.Map], s)
		}
	}
	return all, nil
}

var mobType = regexp.MustCompile(`(?i)^(boss_)?monster$`)

// parseMobFile reads the monster lines of an npc script, like npc_parse_mob:
// <map>{,<x>,<y>{,<xs>,<ys>}}<TAB>monster<TAB><name>{,<level>}<TAB><mob id>,<amount>{,<delay1>{,<delay2>{,...}}}
// Bad lines are logged and skipped, as rathena does.
func parseMobFile(path string, db map[int]*mobDef) ([]mobSpawn, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var list []mobSpawn
	inComment := false
	for n, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		if inComment {
			if _, after, ok := strings.Cut(line, "*/"); ok {
				inComment, line = false, after
			} else {
				continue
			}
		}
		if before, _, ok := strings.Cut(line, "/*"); ok && !strings.Contains(line, "*/") {
			inComment, line = true, before
		}
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		w := strings.Split(line, "\t")
		if len(w) < 4 {
			continue
		}
		m := mobType.FindStringSubmatch(strings.TrimSpace(w[1]))
		if m == nil {
			continue
		}
		s, err := parseMobLine(w, db)
		if err != nil {
			log.Printf("%s:%d: %v, skipped", path, n+1, err)
			continue
		}
		s.Boss = m[1] != ""
		if !s.Boss {
			s.Delay2 = 0 // battle_config mob_spawn_variance 1: only boss spawns vary
		}
		list = append(list, s)
	}
	return list, nil
}

func parseMobLine(w []string, db map[int]*mobDef) (mobSpawn, error) {
	var s mobSpawn
	ints := func(parts []string) ([]int, error) {
		out := make([]int, len(parts))
		for i, p := range parts {
			v, err := strconv.Atoi(strings.TrimSpace(p))
			if err != nil {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	}
	w1 := strings.Split(w[0], ",")
	s.Map = strings.TrimSpace(w1[0])
	pos, err := ints(w1[1:min(len(w1), 5)])
	if err != nil {
		return s, fmt.Errorf("bad position %q", w[0])
	}
	pos = append(pos, 0, 0, 0, 0)
	s.X, s.Y, s.XS, s.YS = pos[0], pos[1], pos[2], pos[3]

	name, lv, _ := strings.Cut(w[2], ",")
	s.Name = name
	if lv != "" {
		if s.Level, err = strconv.Atoi(strings.TrimSpace(lv)); err != nil {
			return s, fmt.Errorf("bad level %q", w[2])
		}
	}

	w4 := strings.Split(strings.TrimSpace(w[3]), ",")
	if len(w4) < 2 {
		return s, fmt.Errorf("bad monster %q", w[3])
	}
	id, err := strconv.Atoi(strings.TrimSpace(w4[0]))
	if err != nil {
		var ok bool
		if id, ok = mobByName(db, strings.TrimSpace(w4[0])); !ok {
			return s, fmt.Errorf("unknown monster %q", w4[0])
		}
	}
	if db[id] == nil {
		return s, fmt.Errorf("unknown monster ID %d", id)
	}
	s.MobID = id
	rest, err := ints(w4[1:min(len(w4), 4)])
	if err != nil {
		return s, fmt.Errorf("bad amount or delay %q", w[3])
	}
	s.Num = rest[0]
	if s.Num < 1 || s.Num > 1000 {
		return s, fmt.Errorf("bad amount %d", s.Num)
	}
	s.Delay1 = 5000
	if len(rest) > 1 {
		s.Delay1 = max(rest[1], 5000) // battle_config mob_respawn_time
	}
	if len(rest) > 2 {
		s.Delay2 = rest[2]
	}

	// fixed coordinates get a spread of 1 (searched as 0 around the center); 0,0 means anywhere
	if s.XS < 0 {
		s.XS = 0
	} else if s.XS == 0 && s.X > 0 {
		s.XS = 1
	}
	if s.YS < 0 {
		s.YS = 0
	} else if s.YS == 0 && s.Y > 0 {
		s.YS = 1
	}
	if s.X == 0 && s.Y == 0 {
		s.X, s.Y, s.XS, s.YS = -1, -1, 0, 0
	}
	return s, nil
}

// displayName is the monster's shown name: the spawn's, or the database's for "--en--"/"--ja--".
func (s mobSpawn) displayName() string {
	if s.Name == "--en--" || s.Name == "--ja--" || s.Name == "" {
		return mobDB[s.MobID].Name
	}
	return s.Name
}
