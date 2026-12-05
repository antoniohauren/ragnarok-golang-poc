package main

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// warpNPC is a warp portal: stepping on a cell within XS/YS of (X,Y) sends the player to ToMap at (ToX,ToY).
type warpNPC struct {
	ID           uint32 // unit ID the client knows the portal by
	Name         string
	Map          string
	X, Y, XS, YS int
	ToMap        string
	ToX, ToY     int
	Cloaked      bool // warp(CLOAKED): works but is not shown
}

const (
	firstNPCID = 110000000 // rathena START_NPC_NUM
	jtWarpNPC  = 45        // portal sprite
	npcSpeed   = 200       // DEFAULT_NPC_WALK_SPEED
)

// warpUnit is ZC_NOTIFY_STANDENTRY (0x09ff) for a portal, like clif_set_unit_idle for an NPC (objecttype 6).
func warpUnit(w warpNPC) []byte {
	le := binary.LittleEndian
	b := make([]byte, 108)
	le.PutUint16(b, 0x09ff)
	le.PutUint16(b[2:], 108)
	b[4] = 6 // NPC_EVT_TYPE
	le.PutUint32(b[5:], w.ID)
	le.PutUint16(b[13:], npcSpeed)
	le.PutUint16(b[23:], jtWarpNPC)
	copy(b[63:66], encodePosDir(w.X, w.Y, 0))
	name, _, _ := strings.Cut(w.Name, "#") // the part before # is the display name
	copy(b[84:107], name)
	return b
}

// warpUnits are the portals the client should draw on a map.
// shortcut: all of the map's portals at once, not only those in view range (AREA_SIZE 14); fine for warps,
// revisit when NPCs and monsters come in numbers.
func warpUnits(mapName string) []byte {
	var out []byte
	for _, w := range warps[mapName] {
		if !w.Cloaked {
			out = append(out, warpUnit(w)...)
		}
	}
	return out
}

func (w warpNPC) covers(x, y int) bool {
	return abs(x-w.X) <= w.XS && abs(y-w.Y) <= w.YS
}

// warps lists each map's warps.
var warps = map[string][]warpNPC{}

// LoadWarps reads the warp NPCs rathena loads from npc/scripts_warps.conf and npc/<mode>/scripts_warps.conf
// (the warp part of npc/<mode>/scripts_main.conf), following their npc:, delnpc: and import: lines.
// shortcut: only warp/warp2 lines; warps made by scripts (OnTouch NPCs, duplicate()) are not loaded.
func LoadWarps(root, mode string) (map[string][]warpNPC, error) {
	l := warpLoader{root: root, files: map[string]bool{}}
	for _, conf := range []string{"npc/scripts_warps.conf", "npc/" + mode + "/scripts_warps.conf"} {
		if err := l.conf(conf); err != nil {
			return nil, err
		}
	}
	all := map[string][]warpNPC{}
	id := uint32(firstNPCID)
	for _, file := range l.order {
		if !l.files[file] {
			continue // removed by delnpc
		}
		list, err := parseWarpFile(filepath.Join(root, filepath.FromSlash(file)))
		if err != nil {
			return nil, err
		}
		for _, w := range list {
			w.ID = id
			id++
			all[w.Map] = append(all[w.Map], w)
		}
	}
	return all, nil
}

type warpLoader struct {
	root  string
	files map[string]bool // script file -> still loaded
	order []string
}

func (l *warpLoader) conf(rel string) error {
	f, err := os.Open(filepath.Join(l.root, filepath.FromSlash(rel)))
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		key, value, ok := strings.Cut(sc.Text(), ":")
		key, value = strings.TrimSpace(key), filepath.ToSlash(strings.TrimSpace(value))
		if !ok || strings.HasPrefix(key, "//") {
			continue
		}
		switch strings.ToLower(key) {
		case "npc":
			if _, seen := l.files[value]; !seen {
				l.order = append(l.order, value)
			}
			l.files[value] = true
		case "delnpc":
			l.files[value] = false
		case "import":
			if err := l.conf(value); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return sc.Err()
}

// warpType matches w2 of a warp line: warp or warp2 with an optional initial state, e.g. warp(CLOAKED).
var warpType = regexp.MustCompile(`(?i)^warp2?(?:\((\w+)\))?$`)

// parseWarpFile reads the warp lines of an npc script, like npc_parse_warp:
// <map>,<x>,<y>,<facing><TAB>warp<TAB><name><TAB><xs>,<ys>,<to map>,<to x>,<to y>
func parseWarpFile(path string) ([]warpNPC, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var list []warpNPC
	inComment := false
	for n, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		// block comments only matter at line level here; warp lines never share a line with one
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
		m := warpType.FindStringSubmatch(strings.TrimSpace(w[1]))
		if m == nil || w[0] == "-" {
			continue
		}
		state := strings.ToUpper(m[1])
		if state == "DISABLED" || state == "HIDDEN" {
			continue
		}
		from := strings.Split(w[0], ",")
		to := strings.Split(strings.TrimSpace(strings.SplitN(w[3], "//", 2)[0]), ",")
		if len(from) < 3 || len(to) < 5 {
			return nil, fmt.Errorf("%s:%d: bad warp %q", path, n+1, line)
		}
		var nums [6]int
		for i, s := range []string{from[1], from[2], to[0], to[1], to[3], to[4]} {
			if nums[i], err = strconv.Atoi(strings.TrimSpace(s)); err != nil {
				return nil, fmt.Errorf("%s:%d: bad warp %q", path, n+1, line)
			}
		}
		list = append(list, warpNPC{Name: w[2], Map: strings.TrimSpace(from[0]), X: nums[0], Y: nums[1], XS: nums[2], YS: nums[3],
			ToMap: strings.TrimSpace(to[2]), ToX: nums[4], ToY: nums[5], Cloaked: state == "CLOAKED"})
	}
	return list, nil
}

// warpAt returns the warp covering a cell of a map, if any.
func warpAt(mapName string, x, y int) (warpNPC, bool) {
	for _, w := range warps[mapName] {
		if w.covers(x, y) {
			return w, true
		}
	}
	return warpNPC{}, false
}
