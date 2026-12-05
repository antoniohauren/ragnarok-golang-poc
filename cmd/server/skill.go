package main

import (
	"encoding/binary"
	"slices"
)

// battle_config player.conf defaults for skills.
const (
	questSkillLearn = false // quest_skill_learn: quest skills cannot be raised with skill points
	basicSkillCheck = true  // basic_skill_check: actions need their Basic Skill level
)

// skillFailLevel is USESKILL_FAIL_LEVEL, "not enough skill level".
const skillFailLevel = 0

// knownSkill is a skill on c's skill list (s_skill with its id set) and its learned level, 0 if not learned yet.
type knownSkill struct {
	ID uint16
	Lv int
}

// skillList is pc_calc_skilltree: the skills of c's class tree whose required skills, base and job level c
// has, in skill ID order. Learned levels come from c.Skills.
// shortcut: no granted, plagiarized or temporary skills, Taekwon ranker or Bard/Dancer linked skills, and the
// class is taken as is (no pc_calc_skilltree_normalize_job). Caller holds Char.mu.
func skillList(c *Character) []knownSkill {
	t := skillTrees[c.Class]
	if t == nil {
		return nil
	}
	known := map[uint16]int{}
	for changed := true; changed; { // a skill unlocked this pass can unlock others
		changed = false
		for id, en := range t.Skills {
			if _, ok := known[id]; ok {
				continue
			}
			if !en.unlocked(c, known) {
				continue
			}
			d := skillDB[id]
			if d == nil {
				continue
			}
			lv := c.Skills[id]
			if lv == 0 && (d.Quest && !questSkillLearn || d.Wedding || d.Spirit) {
				continue // cannot be learned the normal way
			}
			known[id] = lv
			changed = true
		}
	}
	list := make([]knownSkill, 0, len(known))
	for id, lv := range known {
		list = append(list, knownSkill{id, lv})
	}
	slices.SortFunc(list, func(a, b knownSkill) int { return int(a.ID) - int(b.ID) })
	return list
}

// unlocked tells whether c meets en's requirements, with known the skills already on its list.
func (en *treeEntry) unlocked(c *Character, known map[uint16]int) bool {
	for need, lv := range en.Need {
		if known[need] < lv {
			return false
		}
	}
	return int(c.BaseLevel) >= en.BaseLv && int(c.JobLevel) >= en.JobLv
}

// skillMax is skill_tree_get_max: the level c's class can raise a skill to.
func skillMax(c *Character, id uint16) int {
	if t := skillTrees[c.Class]; t != nil {
		if en := t.Skills[id]; en != nil {
			return en.MaxLv
		}
	}
	if d := skillDB[id]; d != nil {
		return d.MaxLevel
	}
	return 0
}

// checkSkill is pc_checkskill: c's level of a skill on its list, 0 otherwise. Caller holds Char.mu.
func checkSkill(c *Character, id uint16) int {
	for _, k := range skillList(c) {
		if k.ID == id {
			return k.Lv
		}
	}
	return 0
}

// skillListPacket is clif_skillinfoblock, ZC_SKILLINFO_LIST (0x010f) as main clients get it: each skill with
// its target type, level, SP cost, range, name and whether it can be raised.
func skillListPacket(c *Character) []byte {
	const entry = 37
	le := binary.LittleEndian
	list := skillList(c)
	b := make([]byte, 4+entry*len(list))
	le.PutUint16(b, 0x010f)
	le.PutUint16(b[2:], uint16(len(b)))
	for i, k := range list {
		d := skillDB[k.ID]
		e := b[4+i*entry:]
		le.PutUint16(e, k.ID)
		le.PutUint32(e[2:], d.Inf)
		le.PutUint16(e[6:], uint16(k.Lv))
		le.PutUint16(e[8:], uint16(d.sp(k.Lv)))
		le.PutUint16(e[10:], uint16(d.range2(k.Lv)))
		copy(e[12:35], d.Name)
		if k.Lv < skillMax(c, k.ID) {
			e[36] = 1
		}
	}
	return b
}

// skillUpdate is clif_skillup, ZC_SKILLINFO_UPDATE (0x010e): a skill's new level.
func skillUpdate(c *Character, id uint16, lv int) []byte {
	le := binary.LittleEndian
	d := skillDB[id]
	b := make([]byte, 11)
	le.PutUint16(b, 0x010e)
	le.PutUint16(b[2:], id)
	le.PutUint16(b[4:], uint16(lv))
	le.PutUint16(b[6:], uint16(d.sp(lv)))
	le.PutUint16(b[8:], uint16(d.range2(lv)))
	if lv < skillMax(c, id) {
		b[10] = 1
	}
	return b
}

// skillFail is clif_skill_fail, ZC_ACK_TOUSESKILL (0x0110) with flag 0 (failed).
func skillFail(id uint16, cause byte, btype int32) []byte {
	le := binary.LittleEndian
	b := make([]byte, 14)
	le.PutUint16(b, 0x0110)
	le.PutUint16(b[2:], id)
	le.PutUint32(b[4:], uint32(btype))
	b[13] = cause
	return b
}

// skillUp handles CZ_UPGRADE_SKILLLEVEL like pc_skillup: with a skill point left, a skill on the list that is
// below its tree max goes up a level; the client gets the skill, the points left and the new list (raising a
// skill may unlock others). Anything else is ignored, like rathena.
func (s *MapServer) skillUp(sess *mapSession, id uint16) error {
	s.Char.mu.Lock()
	c := sess.char
	lv, onList := -1, false
	for _, k := range skillList(c) {
		if k.ID == id {
			lv, onList = k.Lv, true
		}
	}
	if c.SkillPoint == 0 || !onList || lv >= skillMax(c, id) {
		s.Char.mu.Unlock()
		return nil
	}
	if c.Skills == nil {
		c.Skills = map[uint16]int{}
	}
	lv++
	c.Skills[id] = lv
	c.SkillPoint--
	out := skillUpdate(c, id, lv)
	out = append(out, parChange(spSkillPoint, int32(c.SkillPoint))...)
	out = append(out, skillListPacket(c)...)
	s.Char.mu.Unlock()
	_, err := sess.conn.Write(out)
	return err
}

// sameSkills tells whether two skill lists are equal.
func sameSkills(a, b []knownSkill) bool { return slices.Equal(a, b) }
