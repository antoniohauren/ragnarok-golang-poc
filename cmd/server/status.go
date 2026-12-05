package main

import "encoding/binary"

// Status var IDs, rathena map.hpp enum _sp.
const (
	spSpeed       = 0
	spBaseExp     = 1
	spJobExp      = 2
	spHP          = 5
	spMaxHP       = 6
	spSP          = 7
	spMaxSP       = 8
	spStatusPoint = 9
	spBaseLevel   = 11
	spSkillPoint  = 12
	spStr         = 13 // agi..luk follow
	spZeny        = 20
	spNextBaseExp = 22
	spNextJobExp  = 23
	spWeight      = 24
	spMaxWeight   = 25
	spUStr        = 32 // uagi..uluk follow
	spASPD        = 53
	spJobLevel    = 55
)

// statusPackets builds what rathena sends on map load so the status window is filled:
// ZC_STATUS (0xbd) then ZC_PAR_CHANGE/LONGPAR/LONGLONGPAR/COUPLESTATUS updates.
// shortcut: renewal formulas with flat equipment ATK/DEF (no STR/DEX weapon scaling, cards or buffs), and exp tables only for level 1; port rathena status.cpp when items exist.
func statusPackets(c *Character) []byte {
	le := binary.LittleEndian
	stats := [6]int{int(c.Str), int(c.Agi), int(c.Vit), int(c.Int), int(c.Dex), int(c.Luk)}

	out := zcStatus(c)
	par := func(id uint16, v int32) { out = append(out, parChange(id, v)...) }
	for i, v := range stats {
		b := make([]byte, 14) // ZC_COUPLESTATUS: base + bonus
		le.PutUint16(b, 0x0141)
		le.PutUint32(b[2:], uint32(spStr+i))
		le.PutUint32(b[6:], uint32(v))
		out = append(out, b...)
		par(uint16(spUStr+i), int32(statCost(v)))
	}
	par(spHP, int32(c.HP))
	par(spMaxHP, int32(c.MaxHP))
	par(spSP, int32(c.SP))
	par(spMaxSP, int32(c.MaxSP))
	par(spSpeed, walkSpeed)
	par(spASPD, amotion)
	par(spBaseLevel, int32(c.BaseLevel))
	par(spJobLevel, int32(c.JobLevel))
	par(spStatusPoint, int32(c.StatusPoint))
	par(spSkillPoint, 0)
	par(spWeight, weight(c))
	par(spMaxWeight, maxWeight(c))

	zeny := make([]byte, 8) // ZC_LONGPAR_CHANGE
	le.PutUint16(zeny, 0x00b1)
	le.PutUint16(zeny[2:], spZeny)
	le.PutUint32(zeny[4:], uint32(c.Zeny))
	out = append(out, zeny...)

	for _, e := range []struct {
		id uint16
		v  int64
	}{{spBaseExp, 0}, {spJobExp, 0}, {spNextBaseExp, 548}, {spNextJobExp, 10}} { // db/re/job_exp.yml level 1
		b := make([]byte, 12) // ZC_LONGLONGPAR_CHANGE
		le.PutUint16(b, 0x0acb)
		le.PutUint16(b[2:], e.id)
		le.PutUint64(b[4:], uint64(e.v))
		out = append(out, b...)
	}
	return out
}

const amotion = 500 // client shows (2000-amotion)/10 = 150 ASPD, novice bare hand

func maxWeight(c *Character) int32 { return int32(20000 + 300*int(c.Str)) } // tenths: novice base 2000 + 30 per STR

// parChange is ZC_PAR_CHANGE (0xb0).
func parChange(id uint16, v int32) []byte {
	b := make([]byte, 8)
	binary.LittleEndian.PutUint16(b, 0x00b0)
	binary.LittleEndian.PutUint16(b[2:], id)
	binary.LittleEndian.PutUint32(b[4:], uint32(v))
	return b
}

// zcStatus is ZC_STATUS (0xbd): stats, their raise costs, status points and every derived value.
func zcStatus(c *Character) []byte {
	le := binary.LittleEndian
	stats := [6]int{int(c.Str), int(c.Agi), int(c.Vit), int(c.Int), int(c.Dex), int(c.Luk)}
	str, agi, vit, int_, dex, luk := stats[0], stats[1], stats[2], stats[3], stats[4], stats[5]
	blv := int(c.BaseLevel)
	eatk, edef := equipBonus(c)

	st := make([]byte, 44) // ZC_STATUS
	le.PutUint16(st, 0x00bd)
	le.PutUint16(st[2:], c.StatusPoint)
	for i, v := range stats {
		st[4+2*i], st[5+2*i] = byte(v), byte(statCost(v))
	}
	for i, v := range []int{
		str + dex/5 + luk/3 + blv/4, eatk, // atk (status), atk (equip)
		int_ + int_/2 + dex/5 + luk/3 + blv/4, int_ + int_/2 + dex/5 + luk/3 + blv/4, // matk max, min
		edef, vit/2 + agi/5 + blv/2, // def (equip), def (status)
		0, int_ + blv/4 + dex/5 + vit/5, // mdef (equip), mdef (status)
		175 + blv + dex + luk/3, 100 + blv + agi + luk/5, 1 + luk/10, // hit, flee, perfect dodge
		1 + luk*3/10, amotion, 0, // crit, aspd, aspd bonus
	} {
		le.PutUint16(st[16+2*i:], uint16(int16(v)))
	}
	return st
}

// statCost is the status points to raise a stat by one (renewal, stat < 100).
func statCost(v int) int { return (v-1)/10 + 2 }

const maxStat = 99 // shortcut: novice cap; rathena max_parameter varies by job class.

// maxHPSP is renewal status_calc_maxhp/maxsp without gear or skills: job base * (100 + VIT or INT) / 100.
// shortcut: novice base only (35+5*lv HP, 10+lv SP, old job_db1 formula); load db/re/job_basepoints.yml when other jobs exist.
func maxHPSP(c *Character) (hp, sp int64) {
	lv := int64(c.BaseLevel)
	return (35 + 5*lv) * (100 + int64(c.Vit)) / 100, (10 + lv) * (100 + int64(c.Int)) / 100
}

// statusUp raises one stat like rathena pc_statusup and answers ZC_STATUS_CHANGE_ACK (0xbc).
func (s *MapServer) statusUp(sess *mapSession, id uint16, amount int) error {
	s.Char.mu.Lock()
	c := sess.char
	stats := [6]*byte{&c.Str, &c.Agi, &c.Vit, &c.Int, &c.Dex, &c.Luk}
	ok := id >= spStr && id < spStr+6 && amount > 0
	var stat *byte
	if ok {
		stat = stats[id-spStr]
		// raise one point at a time while points last, like pc_maxparameterincrease
		raised := 0
		for ; raised < amount && int(*stat) < maxStat && statCost(int(*stat)) <= int(c.StatusPoint); raised++ {
			c.StatusPoint -= uint16(statCost(int(*stat)))
			*stat++
		}
		ok = raised > 0
		c.MaxHP, c.MaxSP = maxHPSP(c) // current HP/SP stay as they are, like rathena
	}
	ack := []byte{0xbc, 0x00, byte(id), byte(id >> 8), 0, 0}
	var out []byte
	if ok {
		ack[4], ack[5] = 1, *stat
		// only what a stat raise changes: resending SP_BASELEVEL makes the client play the level-up effect
		out = append(ack, zcStatus(c)...)
		out = append(out, parChange(spStatusPoint, int32(c.StatusPoint))...)
		out = append(out, parChange(uint16(spUStr+id-spStr), int32(statCost(int(*stat))))...)
		out = append(out, parChange(spMaxWeight, maxWeight(c))...)
		out = append(out, parChange(spMaxHP, int32(c.MaxHP))...)
		out = append(out, parChange(spMaxSP, int32(c.MaxSP))...)
	} else {
		out = ack
	}
	s.Char.mu.Unlock()
	_, err := sess.conn.Write(out)
	return err
}
