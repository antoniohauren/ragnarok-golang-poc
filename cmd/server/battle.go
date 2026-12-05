package main

import (
	"encoding/binary"
	"math"
	"math/rand/v2"
	"time"
)

// rng is combat's random source: a number in [0, n). Tests replace it.
var rng = rand.IntN

// Damage types of ZC_NOTIFY_ACT, rathena e_damage_type.
const (
	dmgNormal   = 0
	dmgCritical = 10
)

const (
	minHitRate = 5   // battle_config min_hitrate
	maxHitRate = 100 // battle_config max_hitrate
)

// weaponAttack is battle_calc_weapon_attack for a player's normal attack (no skill) on a monster, with the
// pre-renewal formulas: critical, hit, base damage, size, DEF/VIT reduction and element.
// A miss is 0 damage.
// shortcut: no refine, cards, item bonuses, masteries, weapon elements, arrows or left hand yet.
func weaponAttack(st status, mb *mob) (damage int, typ byte) {
	return battleWeapon(st, mb, 0, nil)
}

// battleWeapon is battle_calc_weapon_attack on a monster: a normal attack when ratio is 0, else a weapon
// skill whose damage is ratio percent (calculateSkillRatio) and whose hit chance hitRate changes
// (modifyHitRate, before the min/max cap). Skills do not crit (is_attack_critical: no skill here has the
// Critical damage flag). A miss is 0 damage.
func battleWeapon(st status, mb *mob, ratio int, hitRate func(int) int) (damage int, typ byte) {
	d := mb.def()
	crit := false
	if st.cri > 0 && ratio == 0 { // is_attack_critical: cri in tenths, less the target's LUK*2
		crit = rng(1000) < st.cri-d.Stats[5]*2
	}
	if !crit { // is_attack_hitting: criticals always hit
		hit := 80 + st.hit - (mb.level() + d.Stats[1])
		if hitRate != nil {
			hit = hitRate(hit)
		}
		if rng(100) >= min(max(hit, minHitRate), maxHitRate) {
			return 0, dmgNormal
		}
	}

	// battle_calc_base_damage: weapon ATK between a DEX-based minimum and the weapon's ATK (maximum on a
	// critical), size-adjusted, plus status ATK
	atkMax := st.watk
	w := atkMax
	if !crit {
		atkMin := st.total(4)
		if st.weaponLevel > 0 {
			atkMin = atkMin * (80 + st.weaponLevel*20) / 100
		}
		atkMin = min(atkMin, atkMax)
		w = atkMin
		if atkMax > atkMin {
			w += rng(atkMax - atkMin)
		}
	}
	dmg := w*sizeFix[st.weaponType][d.Size]/100 + st.batk
	if ratio > 0 { // ATK_RATE(skillratio), before the defense
		dmg = dmg * ratio / 100
	}

	// battle_calc_defense_reduction: hard DEF as a percent, then VIT; criticals ignore both
	if !crit {
		def1, def2 := min(d.Def, 100), d.Stats[2]
		vitDef := (def2 / 20) * (def2 / 20)
		if vitDef > 0 {
			vitDef = rng(vitDef)
		}
		dmg = dmg*(100-def1)/100 - (def2 + vitDef)
	}
	dmg = max(dmg, 1)
	// battle_calc_element_damage: a neutral attack against the monster's element
	dmg = max(dmg*attrFix[d.ElementLevel-1][elNeutral][d.Element]/100, 0)
	if crit {
		return dmg, dmgCritical
	}
	return dmg, dmgNormal
}

// distanceClient is rathena distance_client: the distance the client measures, a bit generous.
func distanceClient(dx, dy int) int {
	return int(max(math.Sqrt(float64(dx*dx+dy*dy))-0.1, 0))
}

// requestAct handles CZ_REQUEST_ACT2: action 0 attacks once, 7 keeps attacking (unit_attack).
// Sitting down (2) and standing up (3) go to sitStand.
// shortcut: only monsters can be attacked.
func (s *MapServer) requestAct(sess *mapSession, target uint32, action byte) error {
	switch action {
	case dmgSitDown, dmgStandUp:
		return s.sitStand(sess, action == dmgSitDown)
	case 0, 7:
	default:
		return nil
	}
	s.mu.Lock()
	sess.attackTarget, sess.attackContinue = target, action == 7
	sess.attackSeq++
	seq := sess.attackSeq
	wait := time.Until(sess.attackableAt)
	s.mu.Unlock()
	if wait > 0 { // still in the last attack's delay: attack when it ends
		time.AfterFunc(wait, func() { s.attack(sess, seq) })
		return nil
	}
	s.attack(sess, seq)
	return nil
}

// stopAttack cancels sess's attack, as walking or changing maps does. Caller holds s.mu.
func (sess *mapSession) stopAttack() {
	sess.attackSeq++
	sess.attackTarget = 0
}

// attack is unit_attack_timer_sub for a player: one attack on its target if it is in range, then the next
// one after the attack delay when attacking continuously. seq ties it to the request that started it.
func (s *MapServer) attack(sess *mapSession, seq int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess.attackSeq != seq || sess.warping || sess.dead || sess.cast != nil { // unit_attack_timer_sub: not while casting
		return
	}
	mb := s.mobAt(sess.char.Map, sess.attackTarget)
	if mb == nil || mb.dead {
		return
	}
	s.Char.mu.Lock()
	st := calcStatus(sess.char)
	s.Char.mu.Unlock()

	x, y := sess.pos()
	mx, my := mb.pos()
	reach := st.attackRange
	if mb.walking() {
		reach++ // extra range when chasing
	}
	if distanceClient(x-mx, y-my) > reach {
		// too far: the client walks up and asks again (clif_movetoattack)
		sess.conn.Write(moveToAttack(mb.ID, mx, my, x, y, st.attackRange))
		return
	}
	now := time.Now()
	if sess.walking() { // stop where it stands (unit_stop_walking with USW_FIXPOS)
		sess.stand(x, y)
		s.Char.mu.Lock()
		sess.char.X, sess.char.Y = x, y
		s.Char.mu.Unlock()
		fix := fixPos(sess.char.AccountID, x, y)
		sess.conn.Write(fix)
		s.broadcastLocked(sess, fix)
	}
	if mb.walking() { // a hit monster stops (unit_set_walkdelay with its damage motion)
		mb.standAt(mx, my)
		s.toViewers(mb, fixPos(mb.ID, mx, my))
	}
	mb.nextWalk = now.Add(minRandomWalkTime + rand.N(time.Second))

	dmg, typ := weaponAttack(st, mb)
	act := notifyAct(sess.char.AccountID, mb.ID, s.tick(), st.amotion, mb.def().DamageMotion, dmg, typ)
	sess.conn.Write(act)
	for _, v := range s.viewersOf(mb) {
		if v != sess {
			v.conn.Write(act)
		}
	}

	// the damage lands after the attack motion (battle_delay_damage); the next attack after twice that
	// (adelay = AMOTION_DIVIDER_PC * amotion)
	amotion := time.Duration(st.amotion) * time.Millisecond
	sess.attackableAt = now.Add(2 * amotion)
	if dmg > 0 {
		time.AfterFunc(amotion, func() { s.damageMob(sess, mb, dmg) })
	}
	if sess.attackContinue {
		time.AfterFunc(2*amotion, func() { s.attack(sess, seq) })
	}
}

// damageMob takes HP off a monster for src (status_damage); at 0 it dies (mob_dead): it vanishes for whoever
// sees it, the attackers get exp and its drops fall, and it respawns after its spawn's delay.
func (s *MapServer) damageMob(src *mapSession, mb *mob, dmg int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if mb.dead {
		return
	}
	mb.HP -= dmg
	mb.logDamage(src.char.ID, dmg+min(mb.HP, 0)) // overkill does not count
	if mb.HP > 0 {
		mb.attackedBy = src // mob_set_attacked_id: it turns on src on its next think
		s.toViewers(mb, hpInfo(mb))
		return
	}
	mb.HP, mb.dead = 0, true
	s.toViewers(mb, vanish(mb.ID, 1)) // CLR_DEAD
	for sess := range s.sessions {
		delete(sess.seen, mb.ID)
	}
	mapName := mb.Spawn.Map
	x, y := mb.pos()
	s.giveExp(mb, mapName)
	s.dropItems(mb, mapName, x, y)
	mb.dmgLog = nil
	delay := mb.Spawn.Delay1
	if mb.Spawn.Delay2 > 0 {
		delay += rng(mb.Spawn.Delay2)
	}
	mb.respawnAt = time.Now().Add(time.Duration(delay) * time.Millisecond)
}

// respawn brings back a map's dead monsters whose time has come (mob_delayspawn), on a new cell with full HP.
// Caller holds s.mu.
func (s *MapServer) respawn(mapName string, now time.Time) {
	m := lookupMap(mapName)
	for _, mb := range s.mobs[mapName] {
		if mb.dead && !now.Before(mb.respawnAt) {
			mb.dead, mb.HP, mb.nextWalk, mb.mobCombat = false, mb.def().HP, time.Time{}, mobCombat{}
			mb.standAt(spawnCell(m, mb.Spawn))
		}
	}
}

// viewersOf are the sessions the monster is shown to. Caller holds s.mu.
func (s *MapServer) viewersOf(mb *mob) []*mapSession {
	var out []*mapSession
	for sess := range s.sessions {
		if sess.seen[mb.ID] {
			out = append(out, sess)
		}
	}
	return out
}

// toViewers sends b to the sessions the monster is shown to. Caller holds s.mu.
func (s *MapServer) toViewers(mb *mob, b []byte) {
	for _, v := range s.viewersOf(mb) {
		v.conn.Write(b)
	}
}

// notifyAct is ZC_NOTIFY_ACT (0x8c8): src attacks target for damage (0 shows a miss).
func notifyAct(src, target, tick uint32, srcSpeed, dmgSpeed, damage int, typ byte) []byte {
	le := binary.LittleEndian
	b := make([]byte, 34)
	le.PutUint16(b, 0x08c8)
	le.PutUint32(b[2:], src)
	le.PutUint32(b[6:], target)
	le.PutUint32(b[10:], tick)
	le.PutUint32(b[14:], uint32(srcSpeed))
	le.PutUint32(b[18:], uint32(dmgSpeed))
	le.PutUint32(b[22:], uint32(damage))
	// 26 isSPDamage: 0
	le.PutUint16(b[27:], 1) // div: one hit
	b[29] = typ
	// 30 damage2 (left hand): 0
	return b
}

// moveToAttack is ZC_ATTACK_FAILURE_FOR_DISTANCE (0x139): the target is out of range.
func moveToAttack(target uint32, tx, ty, x, y, reach int) []byte {
	le := binary.LittleEndian
	b := make([]byte, 16)
	le.PutUint16(b, 0x0139)
	le.PutUint32(b[2:], target)
	le.PutUint16(b[6:], uint16(tx))
	le.PutUint16(b[8:], uint16(ty))
	le.PutUint16(b[10:], uint16(x))
	le.PutUint16(b[12:], uint16(y))
	le.PutUint16(b[14:], uint16(reach))
	return b
}

// fixPos is ZC_STOPMOVE (0x88): a unit stopped at a cell.
func fixPos(id uint32, x, y int) []byte {
	le := binary.LittleEndian
	b := make([]byte, 10)
	le.PutUint16(b, 0x0088)
	le.PutUint32(b[2:], id)
	le.PutUint16(b[6:], uint16(x))
	le.PutUint16(b[8:], uint16(y))
	return b
}

// hpInfo is ZC_HP_INFO (0x977): a monster's HP bar.
func hpInfo(mb *mob) []byte {
	le := binary.LittleEndian
	b := make([]byte, 14)
	le.PutUint16(b, 0x0977)
	le.PutUint32(b[2:], mb.ID)
	le.PutUint32(b[6:], uint32(mb.HP))
	le.PutUint32(b[10:], uint32(mb.def().HP))
	return b
}

// attackRange is ZC_ATTACK_RANGE (0x13a): how close the client walks before attacking.
func attackRange(reach int) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint16(b, 0x013a)
	binary.LittleEndian.PutUint16(b[2:], uint16(reach))
	return b
}
