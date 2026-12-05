package main

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

// Store persists accounts and characters. A nil Store keeps everything in memory, as before.
type Store interface {
	// LoadAccount returns nil, nil when the account does not exist.
	LoadAccount(userid string) (*Account, error)
	CreateAccount(userid, pass string, sex byte) (*Account, error)
	// RecordLogin updates the account's login count, time and IP.
	RecordLogin(accountID uint32, ip string) error
	LoadChars(accountID uint32) ([]*Character, error)
	NameTaken(name string) (bool, error)
	// CreateChar inserts c and sets c.ID.
	CreateChar(c *Character) error
	// SaveChar writes status, position, delete date and the items this server knows (itemDB).
	SaveChar(c *Character) error
	DeleteChar(charID uint32) error
}

// SQLStore uses rathena's tables (sql-files/main.sql), so rathena and this server can share one database.
type SQLStore struct {
	db *sql.DB
}

// OpenSQLStore connects with a go-sql-driver DSN, e.g. user:pass@tcp(127.0.0.1:3306)/ragnarok.
func OpenSQLStore(dsn string) (*SQLStore, error) {
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	db.SetConnMaxLifetime(5 * time.Minute)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return &SQLStore{db: db}, nil
}

func (s *SQLStore) LoadAccount(userid string) (*Account, error) {
	var a Account
	var sex string
	err := s.db.QueryRow("SELECT `account_id`, `userid`, `user_pass`, `sex` FROM `login` WHERE `userid` = ?", userid).
		Scan(&a.ID, &a.UserID, &a.Password, &sex)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	a.Sex = sex[0] // 'M', 'F' or 'S' (rathena server account)
	return &a, nil
}

func (s *SQLStore) CreateAccount(userid, pass string, sex byte) (*Account, error) {
	res, err := s.db.Exec("INSERT INTO `login` (`userid`, `user_pass`, `sex`, `email`) VALUES (?, ?, ?, 'a@a.com')",
		userid, pass, string(sex))
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return &Account{ID: uint32(id), UserID: userid, Password: pass, Sex: sex}, nil
}

func (s *SQLStore) RecordLogin(accountID uint32, ip string) error {
	_, err := s.db.Exec("UPDATE `login` SET `logincount` = `logincount` + 1, `lastlogin` = NOW(), `last_ip` = ? WHERE `account_id` = ?",
		ip, accountID)
	return err
}

const charColumns = "`char_id`, `account_id`, `char_num`, `name`, `class`, `base_level`, `job_level`, `zeny`, " +
	"`str`, `agi`, `vit`, `int`, `dex`, `luk`, `hp`, `max_hp`, `sp`, `max_sp`, `status_point`, " +
	"`hair`, `hair_color`, `sex`, `last_map`, `last_x`, `last_y`, `delete_date`, `base_exp`, `job_exp`, `skill_point`, " +
	"`save_map`, `save_x`, `save_y`"

func (s *SQLStore) LoadChars(accountID uint32) ([]*Character, error) {
	rows, err := s.db.Query("SELECT "+charColumns+" FROM `char` WHERE `account_id` = ?", accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []*Character
	for rows.Next() {
		var c Character
		var stats [6]uint16
		var sex string
		if err := rows.Scan(&c.ID, &c.AccountID, &c.Slot, &c.Name, &c.Class, &c.BaseLevel, &c.JobLevel, &c.Zeny,
			&stats[0], &stats[1], &stats[2], &stats[3], &stats[4], &stats[5], &c.HP, &c.MaxHP, &c.SP, &c.MaxSP,
			&c.StatusPoint, &c.Hair, &c.HairColor, &sex, &c.Map, &c.X, &c.Y, &c.DeleteDate,
			&c.BaseExp, &c.JobExp, &c.SkillPoint, &c.Save.Map, &c.Save.X, &c.Save.Y); err != nil {
			return nil, err
		}
		c.Str, c.Agi, c.Vit = clampStat(stats[0]), clampStat(stats[1]), clampStat(stats[2])
		c.Int, c.Dex, c.Luk = clampStat(stats[3]), clampStat(stats[4]), clampStat(stats[5])
		if sex == "M" {
			c.Sex = 1
		}
		list = append(list, &c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, c := range list {
		if c.Items, err = s.loadItems(c.ID); err != nil {
			return nil, err
		}
		if c.Skills, err = s.loadSkills(c.ID); err != nil {
			return nil, err
		}
	}
	return list, nil
}

// loadSkills reads the char's learned skills (flag 0, SKILL_FLAG_PERMANENT); rows with other flags are left alone.
func (s *SQLStore) loadSkills(charID uint32) (map[uint16]int, error) {
	rows, err := s.db.Query("SELECT `id`, `lv` FROM `skill` WHERE `char_id` = ? AND `flag` = 0", charID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	skills := map[uint16]int{}
	for rows.Next() {
		var id uint16
		var lv int
		if err := rows.Scan(&id, &lv); err != nil {
			return nil, err
		}
		if lv > 0 {
			skills[id] = lv
		}
	}
	return skills, rows.Err()
}

// saveSkills replaces the char's learned skill rows (flag 0); INSERT IGNORE keeps rows rathena wrote with
// other flags for the same skill.
func (s *SQLStore) saveSkills(c *Character) error {
	if _, err := s.db.Exec("DELETE FROM `skill` WHERE `char_id` = ? AND `flag` = 0", c.ID); err != nil {
		return err
	}
	for id, lv := range c.Skills {
		if lv <= 0 {
			continue
		}
		if _, err := s.db.Exec("INSERT IGNORE INTO `skill` (`char_id`, `id`, `lv`, `flag`) VALUES (?, ?, ?, 0)",
			c.ID, id, lv); err != nil {
			return err
		}
	}
	return nil
}

func clampStat(v uint16) byte { return byte(min(v, 255)) }

// invColumns are the inventory columns Item models; invExtraColumns the rest, which are kept as read (Item.extra).
const invColumns = "`nameid`, `amount`, `equip`, `identify`, `refine`, `card0`, `card1`, `card2`, `card3`"

var invExtraColumns = []string{"attribute",
	"option_id0", "option_val0", "option_parm0", "option_id1", "option_val1", "option_parm1",
	"option_id2", "option_val2", "option_parm2", "option_id3", "option_val3", "option_parm3",
	"option_id4", "option_val4", "option_parm4",
	"expire_time", "favorite", "bound", "unique_id", "equip_switch", "enchantgrade"}

func quoteColumns(cols []string) string {
	return "`" + strings.Join(cols, "`, `") + "`"
}

// loadItems reads the inventory rows this server can show; rows for items outside itemDB stay in the table untouched.
func (s *SQLStore) loadItems(charID uint32) ([]Item, error) {
	rows, err := s.db.Query("SELECT "+invColumns+", "+quoteColumns(invExtraColumns)+
		" FROM `inventory` WHERE `char_id` = ? ORDER BY `id`", charID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []Item
	extra := make([]string, len(invExtraColumns))
	for rows.Next() {
		var it Item
		dest := []any{&it.ID, &it.Amount, &it.Equip, &it.Identify, &it.Refine, &it.Cards[0], &it.Cards[1], &it.Cards[2], &it.Cards[3]}
		for i := range extra {
			dest = append(dest, &extra[i])
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		if _, ok := itemDB[it.ID]; !ok || len(items) >= maxInventory {
			continue
		}
		it.Amount = max(it.Amount, 1)
		it.extra = strings.Join(extra, ",")
		items = append(items, it)
	}
	return items, rows.Err()
}

func (s *SQLStore) NameTaken(name string) (bool, error) {
	var n int
	err := s.db.QueryRow("SELECT COUNT(*) FROM `char` WHERE `name` = ?", name).Scan(&n)
	return n > 0, err
}

func (s *SQLStore) CreateChar(c *Character) error {
	res, err := s.db.Exec("INSERT INTO `char` (`account_id`, `char_num`, `name`, `class`, `base_level`, `job_level`, `zeny`, "+
		"`str`, `agi`, `vit`, `int`, `dex`, `luk`, `hp`, `max_hp`, `sp`, `max_sp`, `status_point`, `hair`, `hair_color`, `sex`, "+
		"`last_map`, `last_x`, `last_y`, `save_map`, `save_x`, `save_y`) "+
		"VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		c.AccountID, c.Slot, c.Name, c.Class, c.BaseLevel, c.JobLevel, c.Zeny,
		c.Str, c.Agi, c.Vit, c.Int, c.Dex, c.Luk, c.HP, c.MaxHP, c.SP, c.MaxSP, c.StatusPoint,
		c.Hair, c.HairColor, sexLetter(c.Sex), c.Map, c.X, c.Y, c.Map, c.X, c.Y)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	c.ID = uint32(id)
	return nil
}

func sexLetter(sex byte) string {
	if sex == 1 {
		return "M"
	}
	return "F"
}

func (s *SQLStore) SaveChar(c *Character) error {
	_, err := s.db.Exec("UPDATE `char` SET `base_level` = ?, `job_level` = ?, `zeny` = ?, "+
		"`str` = ?, `agi` = ?, `vit` = ?, `int` = ?, `dex` = ?, `luk` = ?, `hp` = ?, `max_hp` = ?, `sp` = ?, `max_sp` = ?, "+
		"`status_point` = ?, `last_map` = ?, `last_x` = ?, `last_y` = ?, `delete_date` = ?, "+
		"`base_exp` = ?, `job_exp` = ?, `skill_point` = ?, "+
		"`weapon` = ?, `shield` = ?, `head_top` = ?, `head_mid` = ?, `head_bottom` = ?, `robe` = ? WHERE `char_id` = ?",
		c.BaseLevel, c.JobLevel, c.Zeny, c.Str, c.Agi, c.Vit, c.Int, c.Dex, c.Luk, c.HP, c.MaxHP, c.SP, c.MaxSP,
		c.StatusPoint, c.Map, c.X, c.Y, c.DeleteDate, c.BaseExp, c.JobExp, c.SkillPoint,
		look(c, eqpHandR), look(c, eqpHandL), look(c, eqpHeadTop), look(c, eqpHeadMid), look(c, eqpHeadLow), look(c, eqpGarment), c.ID)
	if err != nil {
		return err
	}
	if err := s.saveItems(c); err != nil {
		return err
	}
	return s.saveSkills(c)
}

// saveItems replaces the char's rows of items in itemDB, so items written by rathena that this server does not know survive.
// shortcut: inventory is MyISAM, so the transaction does not make this atomic; rathena avoids the issue by being the only writer.
func (s *SQLStore) saveItems(c *Character) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query("SELECT `id`, `nameid` FROM `inventory` WHERE `char_id` = ?", c.ID)
	if err != nil {
		return err
	}
	var stale []string
	for rows.Next() {
		var rowID, nameid uint32
		if err := rows.Scan(&rowID, &nameid); err != nil {
			rows.Close()
			return err
		}
		if _, known := itemDB[nameid]; known {
			stale = append(stale, fmt.Sprint(rowID))
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(stale) > 0 {
		if _, err := tx.Exec("DELETE FROM `inventory` WHERE `id` IN (" + strings.Join(stale, ",") + ")"); err != nil {
			return err
		}
	}
	insertBase := "INSERT INTO `inventory` (`char_id`, " + invColumns + ") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"
	insertFull := "INSERT INTO `inventory` (`char_id`, " + invColumns + ", " + quoteColumns(invExtraColumns) + ") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?" +
		strings.Repeat(", ?", len(invExtraColumns)) + ")"
	for _, it := range c.Items {
		if it.ID == 0 { // empty slot
			continue
		}
		args := []any{c.ID, it.ID, max(it.Amount, 1), it.Equip, it.Identify, it.Refine, it.Cards[0], it.Cards[1], it.Cards[2], it.Cards[3]}
		query := insertBase
		if extra := strings.Split(it.extra, ","); it.extra != "" && len(extra) == len(invExtraColumns) {
			for _, v := range extra {
				args = append(args, v)
			}
			query = insertFull
		}
		if _, err := tx.Exec(query, args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteChar removes the character, its inventory and skills.
// shortcut: rathena also clears storage, party/guild membership and more (char_delete_char_sql); add those as they get used.
func (s *SQLStore) DeleteChar(charID uint32) error {
	for _, table := range []string{"inventory", "skill"} {
		if _, err := s.db.Exec("DELETE FROM `"+table+"` WHERE `char_id` = ?", charID); err != nil {
			return err
		}
	}
	_, err := s.db.Exec("DELETE FROM `char` WHERE `char_id` = ?", charID)
	return err
}
