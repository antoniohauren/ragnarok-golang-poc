package main

import "time"

// battle_config player.conf defaults for natural recovery.
const (
	naturalHealHPInterval = 6000 * time.Millisecond // natural_healhp_interval
	naturalHealSPInterval = 8000 * time.Millisecond // natural_healsp_interval
	naturalHealInterval   = 500 * time.Millisecond  // NATURAL_HEAL_INTERVAL, the heal timer's own tick
	naturalHealWeightRate = 50                      // natural_heal_weight_rate (pre-renewal): no regen from 50% weight
	dmgSitDown            = 2                       // DMG_SIT_DOWN
	dmgStandUp            = 3                       // DMG_STAND_UP
)

// regenState is a player's natural recovery timing (regen_data tick), guarded by MapServer.mu.
type regenState struct {
	hpTick, spTick time.Time // last HP / SP recovery, or when it last could not recover
	sitting        bool
}

// regenAmounts is status_calc_regen for a player: HP VIT/5 + max(1, MaxHP/200), SP 1 + INT/6 + MaxSP/100, more
// from INT 120.
// shortcut: no skills (Increase HP/SP Recovery, Meditatio) or item recovery bonuses.
func regenAmounts(c *Character) (hp, sp int64) {
	st := calcStatus(c)
	vit, int_ := int64(st.total(2)), int64(st.total(3))
	hp = vit/5 + max(1, c.MaxHP/200)
	sp = 1 + int_/6 + c.MaxSP/100
	if int_ >= 120 {
		sp += (int_-120)/2 + 4
	}
	return hp, sp
}

// naturalHeal is status_natural_heal for every player: HP every 6 s and SP every 8 s, twice as often sitting.
// Walking stops HP recovery (and restarts its wait); being dead or carrying 50% of the weight limit stops both.
// Caller holds s.mu.
func (s *MapServer) naturalHeal(now time.Time) {
	for sess := range s.sessions {
		if sess.warping {
			continue
		}
		s.Char.mu.Lock()
		out := sess.regen(now)
		s.Char.mu.Unlock()
		if len(out) > 0 {
			sess.conn.Write(out)
		}
	}
}

// regen runs one natural heal check for sess and returns the HP/SP updates. Caller holds s.mu and Char.mu.
func (sess *mapSession) regen(now time.Time) []byte {
	c := sess.char
	doHP, doSP := true, true
	if sess.dead || weight(c)*100 >= maxWeight(c)*naturalHealWeightRate {
		doHP, doSP = false, false
	}
	if sess.walking() {
		doHP = false
	}
	multi := time.Duration(1)
	if sess.sitting {
		multi = 2 // halves the interval
	}
	if sess.hpTick.IsZero() {
		sess.hpTick, sess.spTick = now, now
	}
	hp, sp := regenAmounts(c)
	var out []byte
	// rate -= NATURAL_HEAL_INTERVAL / 2: the closest heal timer tick counts
	if !doHP {
		sess.hpTick = now
	} else if !now.Before(sess.hpTick.Add(naturalHealHPInterval/multi - naturalHealInterval/2)) {
		sess.hpTick = now
		if c.HP < c.MaxHP {
			c.HP = min(c.HP+hp, c.MaxHP)
			out = append(out, parChange(spHP, int32(c.HP))...)
		}
	}
	if !doSP {
		sess.spTick = now
	} else if !now.Before(sess.spTick.Add(naturalHealSPInterval/multi - naturalHealInterval/2)) {
		sess.spTick = now
		if c.SP < c.MaxSP {
			c.SP = min(c.SP+sp, c.MaxSP)
			out = append(out, parChange(spSP, int32(c.SP))...)
		}
	}
	return out
}

// sitStand is clif_parse_ActionRequest_sub's sit down (2) and stand up (3): the player stops where it is and
// everyone around sees it sit or stand (clif_sitting / clif_standing, ZC_NOTIFY_ACT).
// Sitting needs Basic Skill level 3 (basic_skill_check).
func (s *MapServer) sitStand(sess *mapSession, sit bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess.warping {
		return nil
	}
	if sess.dead {
		_, err := sess.conn.Write(vanish(sess.char.AccountID, 1))
		return err
	}
	if sit && basicSkillCheck {
		s.Char.mu.Lock()
		lv := checkSkill(sess.char, skNVBasic)
		s.Char.mu.Unlock()
		if lv < 3 { // sitting needs Basic Skill level 3
			_, err := sess.conn.Write(skillFail(skNVBasic, skillFailLevel, 2))
			return err
		}
	}
	sess.stopAttack()
	if x, y := sess.pos(); sess.walking() { // unit_stop_walking(USW_FIXPOS)
		sess.stand(x, y)
		s.Char.mu.Lock()
		sess.char.X, sess.char.Y = x, y
		s.Char.mu.Unlock()
		fix := fixPos(sess.char.AccountID, x, y)
		sess.conn.Write(fix)
		s.broadcastLocked(sess, fix)
	}
	sess.sitting = sit
	typ := byte(dmgStandUp)
	if sit {
		typ = dmgSitDown
	}
	act := sitAct(sess.char.AccountID, typ)
	_, err := sess.conn.Write(act)
	s.broadcastLocked(sess, act)
	return err
}

// sitAct is ZC_NOTIFY_ACT for sitting down or standing up.
func sitAct(id uint32, typ byte) []byte {
	b := notifyAct(id, 0, 0, 0, 0, 0, typ)
	b[27], b[28] = 0, 0 // no hits
	return b
}
