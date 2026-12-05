package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Weapon types, rathena pc.hpp enum weapon_type.
const (
	wFist = iota
	wDagger
	w1hSword
	w2hSword
	w1hSpear
	w2hSpear
	w1hAxe
	w2hAxe
	wMace
	w2hMace
	wStaff
	wBow
	wKnuckle
	wMusical
	wWhip
	wBook
	wKatar
	wRevolver
	wRifle
	wGatling
	wShotgun
	wGrenade
	wHuuma
	w2hStaff
	maxWeaponType
)

// weaponTypeNames are the weapon SubType names of item_db.yml and the BaseASPD keys of job_aspd.yml, lower case.
var weaponTypeNames = map[string]byte{
	"fist": wFist, "dagger": wDagger, "1hsword": w1hSword, "2hsword": w2hSword, "1hspear": w1hSpear,
	"2hspear": w2hSpear, "1haxe": w1hAxe, "2haxe": w2hAxe, "mace": wMace, "2hmace": w2hMace, "staff": wStaff,
	"bow": wBow, "knuckle": wKnuckle, "musical": wMusical, "whip": wWhip, "book": wBook, "katar": wKatar,
	"revolver": wRevolver, "rifle": wRifle, "gatling": wGatling, "shotgun": wShotgun, "grenade": wGrenade,
	"huuma": wHuuma, "2hstaff": w2hStaff,
}

const amotionZeroASPD = 2000 // rathena AMOTION_ZERO_ASPD: base delay for weapons a job has no entry for

// jobInfo is one class from rathena's job databases (s_job_info).
type jobInfo struct {
	MaxWeight            int // tenths
	HPFactor, HPIncrease int
	SPFactor, SPIncrease int
	BaseASPD             [maxWeaponType]int // amotion per weapon type
	BaseHP, BaseSP       []int              // by base level - 1
	MaxBaseLevel         int
	MaxJobLevel          int
	BaseExp, JobExp      []int64  // exp to the next level, by level - 1
	Bonus                [][6]int // total stat bonus at each job level - 1 (STR..LUK)
}

func newJobInfo() *jobInfo {
	j := &jobInfo{MaxWeight: 20000, HPIncrease: 500, SPIncrease: 100}
	for i := range j.BaseASPD {
		j.BaseASPD[i] = amotionZeroASPD
	}
	return j
}

// jobDB holds the classes. Without -rathena it has the Novice only, values from rathena db/pre-re.
var jobDB = map[uint16]*jobInfo{jobNovice: builtinNovice()}

func builtinNovice() *jobInfo {
	j := newJobInfo()
	j.HPIncrease, j.SPIncrease = 500, 100 // base HP 35+5*lv, SP 10+lv
	for w, a := range map[int]int{wFist: 500, wDagger: 650, w1hSword: 700, w1hAxe: 800, wMace: 700, w2hMace: 700, wStaff: 650, w2hStaff: 650} {
		j.BaseASPD[w] = a
	}
	j.MaxBaseLevel, j.MaxJobLevel = 99, 10
	j.BaseExp = []int64{9, 16, 25, 36, 77, 112, 153, 200, 253, 320} // shortcut: first levels only
	j.JobExp = []int64{10, 18, 28, 40, 91, 151, 205, 268, 340, 999999999}
	// BonusStats: job level 2 LUK, 3 DEX, 5 AGI, 6 VIT, 8 STR, 9 INT (+1 each)
	j.Bonus = make([][6]int, 10)
	j.Bonus[1][5], j.Bonus[2][4], j.Bonus[4][1], j.Bonus[5][2], j.Bonus[7][0], j.Bonus[8][3] = 1, 1, 1, 1, 1, 1
	j.finish()
	return j
}

// job returns the class of c, falling back to the Novice for classes the database lacks.
func job(class uint16) *jobInfo {
	if j := jobDB[class]; j != nil {
		return j
	}
	return jobDB[jobNovice]
}

// baseHP is the class's base HP at a base level (job->base_hp[level-1]).
func (j *jobInfo) baseHP(lv int) int { return j.BaseHP[min(max(lv, 1), len(j.BaseHP))-1] }
func (j *jobInfo) baseSP(lv int) int { return j.BaseSP[min(max(lv, 1), len(j.BaseSP))-1] }
func (j *jobInfo) bonus(jobLv int) [6]int {
	if len(j.Bonus) == 0 {
		return [6]int{}
	}
	return j.Bonus[min(max(jobLv, 1), len(j.Bonus))-1]
}

// nextExp is pc_nextbaseexp/pc_nextjobexp: exp to reach the next level, 0 at the max level.
func nextExp(table []int64, lv, maxLv int) int64 {
	if lv < 1 || lv >= maxLv || lv > len(table) {
		return 0
	}
	return table[lv-1]
}

// LoadJobDB reads db/job_stats.yml and its imports for mode ("pre-re" loads the Prerenewal ones), like
// rathena's JobDatabase.
func LoadJobDB(root, mode string) (map[uint16]*jobInfo, error) {
	want := "prerenewal"
	if mode == "re" {
		want = "renewal"
	}
	db := map[uint16]*jobInfo{}
	// db/job_stats.yml imports the mode's files and db/import/job_stats.yml itself
	if err := loadJobFile(root, "db/job_stats.yml", want, db, true); err != nil {
		return nil, err
	}
	for _, j := range db {
		j.finish()
	}
	if db[jobNovice] == nil {
		return nil, fmt.Errorf("no Novice in the job database")
	}
	return db, nil
}

// jobByName finds a class by its name without underscores: the job databases write Super_Novice as
// Supernovice, an alias rathena's script constants also accept.
var jobByName = func() map[string]uint16 {
	m := map[string]uint16{}
	for name, id := range jobIDs {
		m[strings.ReplaceAll(name, "_", "")] = id
	}
	return m
}()

type jobDBFile struct {
	Body   []map[string]any `yaml:"Body"`
	Footer struct {
		Imports []struct {
			Path string `yaml:"Path"`
			Mode string `yaml:"Mode"`
		} `yaml:"Imports"`
	} `yaml:"Footer"`
}

func loadJobFile(root, rel, mode string, db map[uint16]*jobInfo, required bool) error {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if os.IsNotExist(err) && !required {
		return nil
	}
	if err != nil {
		return err
	}
	var f jobDBFile
	if err := yaml.Unmarshal(data, &f); err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	for _, entry := range f.Body {
		jobs, _ := entry["Jobs"].(map[string]any)
		for name, on := range jobs {
			id, ok := jobByName[strings.ToUpper(strings.ReplaceAll(name, "_", ""))]
			if !ok {
				return fmt.Errorf("%s: unknown job %s", rel, name)
			}
			if on != true {
				continue
			}
			if db[id] == nil {
				db[id] = newJobInfo()
			}
			if err := db[id].apply(entry); err != nil {
				return fmt.Errorf("%s: %s: %w", rel, name, err)
			}
		}
	}
	for _, imp := range f.Footer.Imports {
		if imp.Mode != "" && strings.ToLower(imp.Mode) != mode {
			continue
		}
		if err := loadJobFile(root, imp.Path, mode, db, false); err != nil {
			return err
		}
	}
	return nil
}

// levelList reads a list of {Level: n, <key>: v} into table[n-1], growing it as needed.
func levelList[T int | int64](node any, key string, table *[]T) {
	list, _ := node.([]any)
	for _, e := range list {
		m, _ := e.(map[string]any)
		lv, ok := yamlInt(m["Level"])
		v, ok2 := yamlInt(m[key])
		if !ok || !ok2 || lv < 1 {
			continue
		}
		for len(*table) < lv {
			*table = append(*table, 0)
		}
		(*table)[lv-1] = T(v)
	}
}

// apply merges one Body entry into j (JobDatabase::parseBodyNode for the fields this server uses).
func (j *jobInfo) apply(e map[string]any) error {
	ints := map[string]*int{"MaxWeight": &j.MaxWeight, "HpFactor": &j.HPFactor, "HpIncrease": &j.HPIncrease,
		"SpFactor": &j.SPFactor, "SpIncrease": &j.SPIncrease, "MaxBaseLevel": &j.MaxBaseLevel, "MaxJobLevel": &j.MaxJobLevel}
	for key, dst := range ints {
		if v, ok := yamlInt(e[key]); ok {
			*dst = v
		}
	}
	if aspd, ok := e["BaseASPD"].(map[string]any); ok {
		for name, v := range aspd {
			w, known := weaponTypeNames[strings.ToLower(name)]
			n, isInt := yamlInt(v)
			if !known || !isInt {
				return fmt.Errorf("bad BaseASPD %s: %v", name, v)
			}
			j.BaseASPD[w] = n
		}
	}
	levelList(e["BaseExp"], "Exp", &j.BaseExp)
	levelList(e["JobExp"], "Exp", &j.JobExp)
	levelList(e["BaseHp"], "Hp", &j.BaseHP)
	levelList(e["BaseSp"], "Sp", &j.BaseSP)
	if list, ok := e["BonusStats"].([]any); ok {
		for _, b := range list {
			m, _ := b.(map[string]any)
			lv, ok := yamlInt(m["Level"])
			if !ok || lv < 1 {
				continue
			}
			for len(j.Bonus) < lv {
				j.Bonus = append(j.Bonus, [6]int{})
			}
			for i, stat := range []string{"Str", "Agi", "Vit", "Int", "Dex", "Luk"} {
				if v, ok := yamlInt(m[stat]); ok {
					j.Bonus[lv-1][i] = v // per-level increase until finish() sums it up
				}
			}
		}
	}
	return nil
}

// finish is JobDatabase::loadingFinished: fills HP/SP levels the tables lack with calc_basehp/calc_basesp
// and turns the per-level stat bonuses into running totals.
// shortcut: the Ninja/Gunslinger/Summoner/Super Novice adjustments of calc_basehp are left out.
func (j *jobInfo) finish() {
	if j.MaxBaseLevel == 0 {
		j.MaxBaseLevel = max(len(j.BaseExp)+1, 99)
	}
	if j.MaxJobLevel == 0 {
		j.MaxJobLevel = max(len(j.JobExp)+1, 10)
	}
	for len(j.BaseHP) < j.MaxBaseLevel {
		j.BaseHP = append(j.BaseHP, 0)
	}
	for len(j.BaseSP) < j.MaxBaseLevel {
		j.BaseSP = append(j.BaseSP, 0)
	}
	for i := range j.BaseHP {
		if j.BaseHP[i] == 0 {
			j.BaseHP[i] = calcBase(35, i+1, j.HPIncrease, j.HPFactor)
		}
	}
	for i := range j.BaseSP {
		if j.BaseSP[i] == 0 {
			j.BaseSP[i] = calcBase(10, i+1, j.SPIncrease, j.SPFactor)
		}
	}
	for len(j.Bonus) < j.MaxJobLevel {
		j.Bonus = append(j.Bonus, [6]int{})
	}
	for i := 1; i < len(j.Bonus); i++ {
		for s := range 6 {
			j.Bonus[i][s] += j.Bonus[i-1][s]
		}
	}
}

// calcBase is calc_basehp/calc_basesp: start + level*increase/100 + sum of round(factor/100*i) for i in 2..level.
func calcBase(start float64, lv, increase, factor int) int {
	v := start + math.Floor(float64(lv)*float64(increase)/100)
	for i := 2; i <= lv; i++ {
		v += math.Floor(float64(factor)/100*float64(i) + 0.5)
	}
	return int(v)
}
