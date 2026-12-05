package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Sizes, rathena e_size.
const (
	szSmall = iota
	szMedium
	szLarge
	maxSize
)

var sizeNames = map[string]int{"small": szSmall, "medium": szMedium, "large": szLarge}

// Elements, rathena e_element.
const (
	elNeutral = iota
	elWater
	elEarth
	elFire
	elWind
	elPoison
	elHoly
	elDark
	elGhost
	elUndead
	maxElement
)

var elementNames = map[string]int{"neutral": elNeutral, "water": elWater, "earth": elEarth, "fire": elFire,
	"wind": elWind, "poison": elPoison, "holy": elHoly, "dark": elDark, "ghost": elGhost, "undead": elUndead}

// sizeFix is the weapon damage percent by weapon type and target size (size_fix.yml); unlisted pairs are 100.
var sizeFix = defaultSizeFix()

// attrFix is the damage percent by defender element level - 1, attack element and defender element
// (attr_fix.yml); unlisted ones are 100.
var attrFix = defaultAttrFix()

func defaultSizeFix() (t [maxWeaponType][maxSize]int) {
	for w := range t {
		for s := range t[w] {
			t[w][s] = 100
		}
	}
	return
}

func defaultAttrFix() (t [4][maxElement][maxElement]int) {
	for l := range t {
		for a := range t[l] {
			for d := range t[l][a] {
				t[l][a][d] = 100
			}
		}
	}
	return
}

// LoadBattleDB reads db/size_fix.yml and db/attr_fix.yml with their imports for mode, like rathena's
// SizeFixDatabase and AttributeDatabase. Later files override the values they list.
func LoadBattleDB(root, mode string) (size [maxWeaponType][maxSize]int, attr [4][maxElement][maxElement]int, err error) {
	size, attr = defaultSizeFix(), defaultAttrFix()
	err = loadModeDB(root, "db/size_fix.yml", mode, true, func(e map[string]any) error {
		name, _ := e["Weapon"].(string)
		w, ok := weaponTypeNames[strings.ToLower(name)]
		if !ok {
			return fmt.Errorf("unknown weapon %q", name)
		}
		for s, key := range []string{"Small", "Medium", "Large"} {
			if v, ok := yamlInt(e[key]); ok {
				size[w][s] = v
			}
		}
		return nil
	})
	if err != nil {
		return
	}
	err = loadModeDB(root, "db/attr_fix.yml", mode, true, func(e map[string]any) error {
		lv, ok := yamlInt(e["Level"])
		if !ok || lv < 1 || lv > 4 {
			return fmt.Errorf("bad level %v", e["Level"])
		}
		for atkName, row := range e {
			a, ok := elementNames[strings.ToLower(atkName)]
			if !ok {
				continue // Level
			}
			defs, _ := row.(map[string]any)
			for defName, v := range defs {
				d, ok := elementNames[strings.ToLower(defName)]
				n, isInt := yamlInt(v)
				if !ok || !isInt {
					return fmt.Errorf("bad %s vs %s: %v", atkName, defName, v)
				}
				attr[lv-1][a][d] = n
			}
		}
		return nil
	})
	return
}

// loadModeDB reads a rathena YAML database and the Footer imports whose Mode matches mode ("pre-re" takes the
// Prerenewal ones), passing each Body entry to apply in load order.
func loadModeDB(root, rel, mode string, required bool, apply func(map[string]any) error) error {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if os.IsNotExist(err) && !required {
		return nil
	}
	if err != nil {
		return err
	}
	var f struct {
		Body   []map[string]any `yaml:"Body"`
		Footer struct {
			Imports []struct {
				Path string `yaml:"Path"`
				Mode string `yaml:"Mode"`
			} `yaml:"Imports"`
		} `yaml:"Footer"`
	}
	if err := yaml.Unmarshal(data, &f); err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	for _, e := range f.Body {
		if err := apply(e); err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
	}
	want := "prerenewal"
	if mode == "re" {
		want = "renewal"
	}
	for _, imp := range f.Footer.Imports {
		if imp.Mode != "" && strings.ToLower(imp.Mode) != want {
			continue
		}
		if err := loadModeDB(root, imp.Path, mode, false, apply); err != nil {
			return err
		}
	}
	return nil
}
