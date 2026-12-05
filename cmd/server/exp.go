package main

import "encoding/binary"

// Level-up effects of ZC_NOTIFY_EFFECT, rathena e_notify_effect.
const (
	effectBaseLevelUp = 0
	effectJobLevelUp  = 1
)

// expBonusAttacker and expBonusMaxAttacker are battle_config exp_bonus_attacker and exp_bonus_max_attacker:
// each attacker past the first adds 25% to everyone's share, counting up to 12 attackers.
const (
	expBonusAttacker    = 25
	expBonusMaxAttacker = 12
)

// gainExp is pc_gainexp: base and job exp go up, levels follow (pc_checkbaselevelup / pc_checkjoblevelup).
// self is for the player; area is the level-up effect everyone around sees, the player included.
// Caller holds Char.mu.
// shortcut: no guild tax, exp bonuses or max_exp_gain_rate; at the max level the exp is not kept.
func gainExp(c *Character, base, jobExp int64) (self, area []byte) {
	j := job(c.Class)
	if int(c.BaseLevel) >= j.MaxBaseLevel {
		base = 0
	}
	if int(c.JobLevel) >= j.MaxJobLevel {
		jobExp = 0
	}
	before := skillList(c)
	defer func() { // status_calc_pc resends the skill list when a level unlocked skills
		if !sameSkills(before, skillList(c)) {
			self = append(self, skillListPacket(c)...)
		}
	}()
	if base > 0 {
		c.BaseExp += base
		if baseLevelUp(c) {
			self = append(self, baseLevelPackets(c)...)
			area = append(area, notifyEffect(c.AccountID, effectBaseLevelUp)...)
		} else {
			self = append(self, expPar(c, spBaseExp)...)
		}
	}
	if jobExp > 0 {
		c.JobExp += jobExp
		if jobLevelUp(c) {
			self = append(self, jobLevelPackets(c)...)
			area = append(area, notifyEffect(c.AccountID, effectJobLevelUp)...)
		} else {
			self = append(self, expPar(c, spJobExp)...)
		}
	}
	if base > 0 {
		self = append(self, displayExp(c.AccountID, base, spBaseExp)...)
	}
	if jobExp > 0 {
		self = append(self, displayExp(c.AccountID, jobExp, spJobExp)...)
	}
	return self, area
}

// baseLevelUp is pc_checkbaselevelup's level loop: with battle_config multi_level_up off, the exp left after a
// level is at most one short of the next, so one kill gives one level. It reports whether a level was gained.
func baseLevelUp(c *Character) bool {
	j := job(c.Class)
	next := nextExp(j.BaseExp, int(c.BaseLevel), j.MaxBaseLevel)
	if next == 0 || c.BaseExp < next {
		return false
	}
	for {
		c.BaseExp = min(c.BaseExp-next, next-1)
		c.StatusPoint += statusPointsAt(c.BaseLevel)
		c.BaseLevel++
		if int(c.BaseLevel) >= j.MaxBaseLevel {
			break
		}
		if next = nextExp(j.BaseExp, int(c.BaseLevel), j.MaxBaseLevel); next == 0 || c.BaseExp < next {
			break
		}
	}
	// status_calc_pc and status_percent_heal(100, 100)
	c.MaxHP, c.MaxSP = maxHPSP(c)
	c.HP, c.SP = c.MaxHP, c.MaxSP
	return true
}

// statusPointsAt is PlayerStatPointDatabase::pc_gets_status_point: the points for going from level lv to lv+1,
// the classic (lv + 15) / 5 that db/statpoint.yml is filled with.
func statusPointsAt(lv uint16) uint16 { return (lv + 15) / 5 }

// baseLevelPackets is what pc_checkbaselevelup tells the player after a base level up.
func baseLevelPackets(c *Character) []byte {
	out := parChange(spStatusPoint, int32(c.StatusPoint))
	out = append(out, parChange(spBaseLevel, int32(c.BaseLevel))...)
	out = append(out, expPar(c, spBaseExp)...)
	out = append(out, expPar(c, spNextBaseExp)...)
	out = append(out, zcStatus(c)...)
	for _, p := range [][2]int64{{spMaxHP, c.MaxHP}, {spHP, c.HP}, {spMaxSP, c.MaxSP}, {spSP, c.SP}} {
		out = append(out, parChange(uint16(p[0]), int32(p[1]))...)
	}
	return out
}

// jobLevelUp is pc_checkjoblevelup's level loop: a skill point per job level.
func jobLevelUp(c *Character) bool {
	j := job(c.Class)
	next := nextExp(j.JobExp, int(c.JobLevel), j.MaxJobLevel)
	if next == 0 || c.JobExp < next {
		return false
	}
	for {
		c.JobExp = min(c.JobExp-next, next-1)
		c.JobLevel++
		c.SkillPoint++
		if int(c.JobLevel) >= j.MaxJobLevel {
			break
		}
		if next = nextExp(j.JobExp, int(c.JobLevel), j.MaxJobLevel); next == 0 || c.JobExp < next {
			break
		}
	}
	c.MaxHP, c.MaxSP = maxHPSP(c) // the job bonus may raise VIT or INT; no heal on a job level
	c.HP, c.SP = min(c.HP, c.MaxHP), min(c.SP, c.MaxSP)
	return true
}

// jobLevelPackets is what pc_checkjoblevelup tells the player, plus the job bonus stats status_calc_pc resends.
func jobLevelPackets(c *Character) []byte {
	out := parChange(spJobLevel, int32(c.JobLevel))
	out = append(out, expPar(c, spJobExp)...)
	out = append(out, expPar(c, spNextJobExp)...)
	out = append(out, parChange(spSkillPoint, int32(c.SkillPoint))...)
	st := calcStatus(c)
	for i := range st.stats {
		out = append(out, coupleStatus(st, i)...)
	}
	out = append(out, zcStatus(c)...)
	out = append(out, parChange(spMaxHP, int32(c.MaxHP))...)
	out = append(out, parChange(spMaxSP, int32(c.MaxSP))...)
	return out
}

// notifyEffect is ZC_NOTIFY_EFFECT (0x19b), clif_misceffect.
func notifyEffect(id uint32, effect uint32) []byte {
	b := make([]byte, 10)
	binary.LittleEndian.PutUint16(b, 0x019b)
	binary.LittleEndian.PutUint32(b[2:], id)
	binary.LittleEndian.PutUint32(b[6:], effect)
	return b
}

// displayExp is ZC_NOTIFY_EXP2 (0xacc), clif_displayexp: the exp gained, shown above the player.
func displayExp(id uint32, exp int64, typ uint16) []byte {
	b := make([]byte, 18)
	binary.LittleEndian.PutUint16(b, 0x0acc)
	binary.LittleEndian.PutUint32(b[2:], id)
	binary.LittleEndian.PutUint64(b[6:], uint64(exp))
	binary.LittleEndian.PutUint16(b[14:], typ)
	// 16 quest exp: 0
	return b
}

// dmgEntry is one attacker in a monster's damage log (s_dmglog), by char ID, in order of first hit.
type dmgEntry struct {
	charID uint32
	dmg    int
}

// logDamage adds dmg by char to the monster's damage log. Caller holds s.mu.
func (mb *mob) logDamage(charID uint32, dmg int) {
	for i := range mb.dmgLog {
		if mb.dmgLog[i].charID == charID {
			mb.dmgLog[i].dmg += dmg
			return
		}
	}
	mb.dmgLog = append(mb.dmgLog, dmgEntry{charID, dmg})
}

// attackers are the damage log's players still on the monster's map, in log order. Caller holds s.mu.
func (s *MapServer) attackers(mb *mob, mapName string) (sessions []*mapSession, dmg []int) {
	for _, e := range mb.dmgLog {
		for sess := range s.sessions {
			if sess.char.ID == e.charID && sess.char.Map == mapName && !sess.warping {
				sessions, dmg = append(sessions, sess), append(dmg, e.dmg)
				break
			}
		}
	}
	return sessions, dmg
}

// giveExp is mob_dead's exp part with exp_calc_type 0: everyone in the damage log gets the share of the
// monster's exp their damage is of the total, plus 25% per extra attacker. Caller holds s.mu.
// shortcut: no parties, mob level-up bonus or map exp rates.
func (s *MapServer) giveExp(mb *mob, mapName string) {
	d := mb.def()
	sessions, dmg := s.attackers(mb, mapName)
	total := 0
	for _, e := range mb.dmgLog {
		total += e.dmg
	}
	count := min(len(sessions), expBonusMaxAttacker)
	for i, sess := range sessions {
		per := 1.0
		if total > 0 {
			per = min(float64(dmg[i])/float64(total), 1)
		}
		if count > 1 {
			per += per * float64((count-1)*expBonusAttacker) / 100
		}
		share := func(exp int) int64 {
			if exp <= 0 {
				return 0
			}
			return max(int64(float64(exp)*per), 1)
		}
		s.Char.mu.Lock()
		self, area := gainExp(sess.char, share(d.BaseExp), share(d.JobExp))
		s.Char.mu.Unlock()
		if len(self) > 0 {
			sess.conn.Write(append(self, area...))
		}
		if len(area) > 0 {
			s.broadcastLocked(sess, area)
		}
	}
}
