package main

import (
	"encoding/binary"
	"fmt"
	"log"
	"math/rand/v2"
	"time"
)

// battle_config skill.conf defaults for using skills.
const (
	minSkillDelayLimit = 100 * time.Millisecond // min_skill_delay_limit
	castrateDexScale   = 150                    // castrate_dex_scale: DEX at which casting is instant
)

// securityCastTime is rathena SECURITY_CASTTIME: extra act delay while a cast is on, taken off at its end.
const securityCastTime = 100 * time.Millisecond

// More USESKILL_FAIL causes of ZC_ACK_TOUSESKILL (rathena enum useskill_fail_cause).
const (
	skillFailSP       = 1 // USESKILL_FAIL_SP_INSUFFICIENT
	skillFailInterval = 4 // USESKILL_FAIL_SKILLINTERVAL
	skillFailWeapon   = 6 // USESKILL_FAIL_THIS_WEAPON
)

// dmgMultiHit is DMG_MULTI_HIT: rathena sends single-hit skills (DMG_SINGLE) as this to 2013+ clients, which
// otherwise show the target enduring them.
const dmgMultiHit = 8

// skillImpl is what this server knows how to do for a skill, the part rathena keeps in its SkillImpl classes.
// shortcut: only the skills listed in skillImpls can be used; anything else fails with "not enough level".
type skillImpl struct {
	// noDamage is castendNoDamageId: the effect of a support or self skill on its target. Caller holds s.mu.
	noDamage func(s *MapServer, src *mapSession, lv int)
	// ratio is calculateSkillRatio: the damage percent of a weapon skill (100 if nil).
	ratio func(lv int) int
	// hitRate is modifyHitRate: the weapon skill's change to the hit chance, before it is capped.
	hitRate func(rate, lv int) int
}

var skillImpls = map[uint16]*skillImpl{
	// SkillFirstAid::castendNoDamageId: shows and heals 5 HP.
	skNVFirstAid: {noDamage: func(s *MapServer, src *mapSession, lv int) {
		const heal = 5
		act := skillNoDamage(skNVFirstAid, heal, src.char.AccountID, src.char.AccountID, true)
		src.conn.Write(act)
		s.broadcastLocked(src, act)
		s.healPlayer(src, heal)
	}},
	// SkillBash: 100% + 30% per level, +5% hit chance per level.
	// shortcut: no stun at levels 6+ with Fatal Blow (SM_FATALBLOW), which needs status changes.
	skSMBash: {
		ratio:   func(lv int) int { return 100 + 30*lv },
		hitRate: func(rate, lv int) int { return rate + rate*5*lv/100 },
	},
}

// skillCast is a skill being cast (unit_data skilltimer, skill_id, skill_lv, skilltarget).
type skillCast struct {
	id     uint16
	lv     int
	target uint32
	seq    int // ties the cast timer to this cast
}

// skillStep is rathena's stepaction: a skill asked for while walking to a target out of range, used once the
// walk brings the player in range.
type skillStep struct {
	id     uint16
	lv     int
	target uint32
	walkID int // a new walk drops it
}

// useSkill handles CZ_USE_SKILL2 like clif_parse_skill_toid: a skill on a unit, with the level the player
// has at most. Self skills always target the player.
// shortcut: no ground skills (CZ_USE_SKILL_TOGROUND2), item-granted skills, guild skills, menus or NPC dialogs.
func (s *MapServer) useSkill(sess *mapSession, lv int, id uint16, target uint32) error {
	d := skillDB[id]
	if d == nil || d.Inf == infPassive || d.Inf&infGround != 0 {
		return nil // a passive or ground skill on a target: wrong
	}
	lv = max(lv, 1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess.warping || sess.dead || sess.sitting { // pc_cant_act2, pc_issit: ignored
		return nil
	}
	if d.Inf&infSelf != 0 {
		target = sess.char.AccountID // never trust the client
	}
	if sess.cast != nil {
		return nil
	}
	if time.Now().Before(sess.canActAt) {
		_, err := sess.conn.Write(skillFail(id, skillFailInterval, 0))
		return err
	}
	s.Char.mu.Lock()
	lv = min(checkSkill(sess.char, id), lv)
	s.Char.mu.Unlock()
	if lv > 0 {
		s.skillUse(sess, id, lv, target)
	}
	return nil
}

// skillTarget finds a skill's target on sess's map: sess itself or a live monster, and where it is.
// shortcut: other players cannot be targeted yet. Caller holds s.mu.
func (s *MapServer) skillTarget(sess *mapSession, target uint32) (mb *mob, x, y int, ok bool) {
	if target == sess.char.AccountID {
		x, y = sess.pos()
		return nil, x, y, true
	}
	mb = s.mobAt(sess.char.Map, target)
	if mb == nil || mb.dead {
		return nil, 0, 0, false
	}
	x, y = mb.pos()
	return mb, x, y, true
}

// inSkillRange is battle_check_range: within range cells, counted as rathena's distance (the larger of dx, dy,
// CIRCULAR_AREA being off). A range of 0 or less is not checked.
// shortcut: no line-of-sight check (path_search_long / skill_wall_check).
func inSkillRange(x, y, tx, ty, rng int) bool {
	return rng <= 0 || chebyshev(tx-x, ty-y) <= rng
}

// castCondition is skill_check_condition_castbegin / _castend for what this server checks: the weapon and
// the SP cost; 0 when they are met, else the USESKILL_FAIL cause. Caller holds Char.mu.
func castCondition(c *Character, st status, d *skillDef, lv int) (cause byte, ok bool) {
	if !d.weaponOK(st.weaponType) {
		return skillFailWeapon, false
	}
	if c.SP < int64(d.sp(lv)) {
		return skillFailSP, false
	}
	return 0, true
}

// skillUse is unit_skilluse_id2 for a player: checks the target, the requirements and the range, then shows
// the cast (ZC_USESKILL_ACK) and ends it after the cast time, or right away. Caller holds s.mu.
// shortcut: no combos, auto-targeting skills, cast sensors, Free Cast, Magic Power or cast-time status changes.
func (s *MapServer) skillUse(sess *mapSession, id uint16, lv int, target uint32) bool {
	if sess.dead || sess.cast != nil {
		return false
	}
	d := skillDB[id]
	impl := skillImpls[id]
	if d == nil || impl == nil || d.NoDamage != (impl.noDamage != nil) {
		name := fmt.Sprint(id)
		if d != nil {
			name = d.Name
		}
		log.Printf("map: %q used skill %s, which is not implemented yet", sess.char.Name, name)
		sess.conn.Write(skillFail(id, skillFailLevel, 0))
		return false
	}
	mb, tx, ty, ok := s.skillTarget(sess, target)
	if !ok {
		return false
	}
	s.Char.mu.Lock()
	st := calcStatus(sess.char)
	cause, ok := castCondition(sess.char, st, d, lv)
	s.Char.mu.Unlock()
	if !ok {
		sess.conn.Write(skillFail(id, cause, 0))
		return false
	}

	x, y := sess.pos()
	rng := d.range2(lv)
	if mb != nil {
		if sess.walking() && !inSkillRange(x, y, tx, ty, rng-1) {
			// still walking up to the target: use it when in range (unit_walktoxy_timer's stepaction)
			step := &skillStep{id: id, lv: lv, target: target, walkID: sess.walkID}
			sess.step = step
			time.AfterFunc(time.Duration(sess.walkSpeed())*time.Millisecond, func() { s.stepCheck(sess, step) })
			return false
		}
		if !inSkillRange(x, y, tx, ty, rng) {
			return false // the client walks into range before asking; nothing is sent, like rathena
		}
	}

	sess.stopAttack() // unit_stop_attack: a skill ends the attack
	sess.step = nil
	if sess.walking() {
		s.stopWalking(sess)
	}
	cast := castTime(d, lv, st)
	ack := skillCasting(sess.char.AccountID, target, 0, 0, id, elNeutral, cast)
	sess.conn.Write(ack)
	s.broadcastLocked(sess, ack)

	now := time.Now()
	// unit_set_attackdelay with DELAY_EVENT_CASTBEGIN_ID: the attack delay, and an act delay of the attack motion
	// plus the fastest one (pc_maxaspd / AMOTION_DIVIDER_PC)
	amotion := time.Duration(st.amotion) * time.Millisecond
	sess.attackableAt = later(sess.attackableAt, now.Add(2*amotion))
	sess.canActAt = later(sess.canActAt, now.Add(amotion+time.Duration(minAmotion)*time.Millisecond))
	// unit_set_castdelay: the cast time (if the skill has one) or the minimum delay, plus the security delay
	castDelay := minSkillDelayLimit
	if d.castTime(lv) != 0 {
		castDelay = max(cast, castDelay)
	}
	sess.canActAt = later(sess.canActAt, now.Add(castDelay)).Add(securityCastTime)

	sess.castSeq++
	c := &skillCast{id: id, lv: lv, target: target, seq: sess.castSeq}
	sess.cast = c
	if cast > 0 {
		time.AfterFunc(cast, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.castEnd(sess, c)
		})
		return true
	}
	s.castEnd(sess, c)
	return true
}

// castTime is skill_castfix with the pre-renewal cast: the skill's cast time shortened by DEX
// (castrate_dex_scale), instant at 150 DEX, unless the skill ignores DEX.
// shortcut: no item bonuses (bCastrate), Suffragium or Foresight; skill_castfix_sc has nothing to change yet.
func castTime(d *skillDef, lv int, st status) time.Duration {
	t := d.castTime(lv)
	if !d.CastNoDex {
		scale := castrateDexScale - st.total(4)
		if scale <= 0 {
			return 0
		}
		t = t * scale / castrateDexScale
	}
	return time.Duration(max(t, 0)) * time.Millisecond
}

// delayFix is skill_delayfix for a player: the skill's after-cast delay; a negative one is added to the
// attack motion (delay_dependon_dex and delay_dependon_agi are off, delay_rate is 100).
// shortcut: no bDelayRate, Bragi or Monk combo reductions.
func delayFix(d *skillDef, lv int, st status) time.Duration {
	t := d.delay(lv)
	if t < 0 {
		t = -t + st.amotion
	}
	return time.Duration(max(t, 0)) * time.Millisecond
}

// castEnd is skill_castend_id: when the cast ends, the target must still be there and the requirements met
// again; the SP is spent, the after-cast delay starts and the skill takes effect. Caller holds s.mu.
// shortcut: no walk delay after skills (default_walk_delay 300 + AfterCastWalkDelay), no cooldowns.
func (s *MapServer) castEnd(sess *mapSession, c *skillCast) {
	if sess.cast != c {
		return // cancelled, or another cast
	}
	sess.cast = nil
	now := time.Now()
	fail := func() { sess.canActAt = now } // the do-while break: the act delay is lifted
	if sess.dead || sess.warping {
		fail()
		return
	}
	if _, on := s.sessions[sess]; !on {
		return
	}
	d, impl := skillDB[c.id], skillImpls[c.id]
	mb, _, _, ok := s.skillTarget(sess, c.target)
	if !ok {
		fail()
		return
	}
	s.Char.mu.Lock()
	ch := sess.char
	st := calcStatus(ch)
	cause, ok := castCondition(ch, st, d, c.lv)
	var sp []byte
	if ok { // skill_consume_requirement
		ch.SP -= int64(d.sp(c.lv))
		sp = parChange(spSP, int32(ch.SP))
	}
	s.Char.mu.Unlock()
	if !ok {
		sess.conn.Write(skillFail(c.id, cause, 0))
		fail()
		return
	}
	sess.conn.Write(sp)
	if sess.walking() {
		s.stopWalking(sess)
	}
	sess.canActAt = later(now.Add(delayFix(d, c.lv, st)), sess.canActAt.Add(-securityCastTime))

	if impl.noDamage != nil {
		impl.noDamage(s, sess, c.lv)
		return
	}
	s.skillAttack(sess, mb, d, impl, c.lv, st)
}

// skillAttack is skill_attack for a weapon skill on a monster: the damage (battle_calc_weapon_attack with the
// skill's ratio and hit change) is shown with ZC_NOTIFY_SKILL to whoever sees either, and lands after the
// attack motion. Caller holds s.mu.
// shortcut: weapon skills on monsters only; no magic or misc skills, splash, knockback or status effects.
func (s *MapServer) skillAttack(sess *mapSession, mb *mob, d *skillDef, impl *skillImpl, lv int, st status) {
	if mb == nil || d.Type != skillTypeWeapon {
		return
	}
	now := time.Now()
	mx, my := mb.pos()
	if mb.walking() { // a hit monster stops (unit_set_walkdelay with its damage motion)
		mb.standAt(mx, my)
		s.toViewers(mb, fixPos(mb.ID, mx, my))
	}
	mb.nextWalk = now.Add(minRandomWalkTime + rand.N(time.Second))

	ratio := 100
	if impl.ratio != nil {
		ratio = impl.ratio(lv)
	}
	dmg, _ := battleWeapon(st, mb, ratio, func(rate int) int {
		if impl.hitRate != nil {
			return impl.hitRate(rate, lv)
		}
		return rate
	})
	act := notifySkill(d.ID, sess.char.AccountID, mb.ID, s.tick(), st.amotion, mb.def().DamageMotion, dmg, lv,
		max(d.hits(lv), 1), dmgMultiHit)
	sess.conn.Write(act)
	for _, v := range s.viewersOf(mb) {
		if v != sess {
			v.conn.Write(act)
		}
	}
	if dmg > 0 { // battle_delay_damage after the attack motion
		time.AfterFunc(time.Duration(st.amotion)*time.Millisecond, func() { s.damageMob(sess, mb, dmg) })
	}
}

// stepCheck follows a walk with a pending skill (skillStep): once the target is in range the player stops
// and uses it; when the walk ends it is tried where the player stands. Another walk, a cast or the target
// leaving drops it.
// shortcut: checked every walk-speed interval rather than on each cell.
func (s *MapServer) stepCheck(sess *mapSession, step *skillStep) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess.step != step {
		return
	}
	if sess.walkID != step.walkID || sess.dead || sess.warping || sess.cast != nil {
		sess.step = nil
		return
	}
	_, tx, ty, ok := s.skillTarget(sess, step.target)
	if !ok {
		sess.step = nil
		return
	}
	x, y := sess.pos()
	d := skillDB[step.id]
	if sess.walking() && !inSkillRange(x, y, tx, ty, d.range2(step.lv)-1) {
		time.AfterFunc(time.Duration(sess.walkSpeed())*time.Millisecond, func() { s.stepCheck(sess, step) })
		return
	}
	sess.step = nil
	if sess.walking() {
		s.stopWalking(sess)
	}
	s.skillUse(sess, step.id, step.lv, step.target)
}

// stopWalking is unit_stop_walking with USW_FIXPOS: sess stops on the cell it is on and everyone is told.
// Caller holds s.mu.
func (s *MapServer) stopWalking(sess *mapSession) {
	x, y := sess.pos()
	sess.stand(x, y)
	s.Char.mu.Lock()
	sess.char.X, sess.char.Y = x, y
	s.Char.mu.Unlock()
	fix := fixPos(sess.char.AccountID, x, y)
	sess.conn.Write(fix)
	s.broadcastLocked(sess, fix)
}

// castCancel is unit_skillcastcancel: the cast in progress stops (ZC_DISPEL to everyone, if show) and the act
// delay is lifted. Caller holds s.mu.
func (s *MapServer) castCancel(sess *mapSession, show bool) {
	if sess.cast == nil {
		return
	}
	sess.cast = nil
	sess.canActAt = time.Now()
	if show {
		b := castCancelPacket(sess.char.AccountID)
		sess.conn.Write(b)
		s.broadcastLocked(sess, b)
	}
}

// healPlayer is status_heal on a player's HP: up to its max, and the client gets the new HP. Caller holds s.mu.
func (s *MapServer) healPlayer(sess *mapSession, hp int) {
	s.Char.mu.Lock()
	c := sess.char
	c.HP = min(c.HP+int64(hp), c.MaxHP)
	b := parChange(spHP, int32(c.HP))
	s.Char.mu.Unlock()
	sess.conn.Write(b)
}

// later is the later of two times (i64max on ticks).
func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// skillCasting is clif_skillcasting, ZC_USESKILL_ACK (0x0b1a for 2018-12+ main clients): src starts casting a
// skill on dst (or on x, y) for cast; 0 shows nothing but still tells everyone the skill is used.
func skillCasting(src, dst uint32, x, y int, id uint16, element int, cast time.Duration) []byte {
	le := binary.LittleEndian
	b := make([]byte, 29)
	le.PutUint16(b, 0x0b1a)
	le.PutUint32(b[2:], src)
	le.PutUint32(b[6:], dst)
	le.PutUint16(b[10:], uint16(x))
	le.PutUint16(b[12:], uint16(y))
	le.PutUint16(b[14:], id)
	le.PutUint32(b[16:], uint32(element))
	le.PutUint32(b[20:], uint32(cast.Milliseconds()))
	// 24 disposable: 0; 25 attackMT: 0
	return b
}

// notifySkill is clif_skill_damage, ZC_NOTIFY_SKILL (0x01de): src hits dst with a skill for damage, shown in
// div hits (0 damage shows a miss).
func notifySkill(id uint16, src, dst, tick uint32, srcSpeed, dmgSpeed, damage, lv, div int, typ byte) []byte {
	le := binary.LittleEndian
	b := make([]byte, 33)
	le.PutUint16(b, 0x01de)
	le.PutUint16(b[2:], id)
	le.PutUint32(b[4:], src)
	le.PutUint32(b[8:], dst)
	le.PutUint32(b[12:], tick)
	le.PutUint32(b[16:], uint32(srcSpeed))
	le.PutUint32(b[20:], uint32(dmgSpeed))
	le.PutUint32(b[24:], uint32(damage))
	le.PutUint16(b[28:], uint16(lv))
	le.PutUint16(b[30:], uint16(div))
	b[32] = typ
	return b
}

// skillNoDamage is clif_skill_nodamage, ZC_USE_SKILL (0x09cb): src used a skill on dst; heal is the amount
// shown for healing skills (the skill level otherwise).
func skillNoDamage(id uint16, heal int32, dst, src uint32, ok bool) []byte {
	le := binary.LittleEndian
	b := make([]byte, 17)
	le.PutUint16(b, 0x09cb)
	le.PutUint16(b[2:], id)
	le.PutUint32(b[4:], uint32(heal))
	le.PutUint32(b[8:], dst)
	le.PutUint32(b[12:], src)
	if ok {
		b[16] = 1
	}
	return b
}

// castCancelPacket is clif_skillcastcancel, ZC_DISPEL (0x01b9): a unit's cast was interrupted.
func castCancelPacket(id uint32) []byte {
	b := make([]byte, 6)
	binary.LittleEndian.PutUint16(b, 0x01b9)
	binary.LittleEndian.PutUint32(b[2:], id)
	return b
}
