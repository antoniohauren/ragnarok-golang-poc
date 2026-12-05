package main

import (
	"fmt"
	"net"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeStore is an in-memory Store that records what the servers ask of it.
type fakeStore struct {
	mu       sync.Mutex
	accounts map[string]*Account
	chars    map[uint32]*Character
	nextAID  uint32
	nextCID  uint32
	logins   []uint32
	saves    []Character
}

func newFakeStore() *fakeStore {
	return &fakeStore{accounts: map[string]*Account{}, chars: map[uint32]*Character{}, nextAID: 2000100, nextCID: 150100}
}

func (f *fakeStore) LoadAccount(user string) (*Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if a := f.accounts[user]; a != nil {
		c := *a
		return &c, nil
	}
	return nil, nil
}

func (f *fakeStore) CreateAccount(user, pass string, sex byte) (*Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := &Account{ID: f.nextAID, UserID: user, Password: pass, Sex: sex}
	f.nextAID++
	f.accounts[user] = a
	c := *a
	return &c, nil
}

func (f *fakeStore) RecordLogin(aid uint32, ip string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logins = append(f.logins, aid)
	return nil
}

func (f *fakeStore) LoadChars(aid uint32) ([]*Character, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var list []*Character
	for _, c := range f.chars {
		if c.AccountID == aid {
			cp := *c
			list = append(list, &cp)
		}
	}
	return list, nil
}

func (f *fakeStore) NameTaken(name string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.chars {
		if strings.EqualFold(c.Name, name) {
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeStore) CreateChar(c *Character) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	c.ID = f.nextCID
	f.nextCID++
	cp := *c
	f.chars[c.ID] = &cp
	return nil
}

func (f *fakeStore) SaveChar(c *Character) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saves = append(f.saves, *c)
	cp := *c
	f.chars[c.ID] = &cp
	return nil
}

func (f *fakeStore) DeleteChar(cid uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.chars, cid)
	return nil
}

func TestLoginFromStore(t *testing.T) {
	s, addr := startServer(t)
	store := newFakeStore()
	s.Store = store
	store.accounts["stored"] = &Account{ID: 2000500, UserID: "stored", Password: "secret", Sex: 'F'}
	store.accounts["s1"] = &Account{ID: 1, UserID: "s1", Password: "p1", Sex: 'S'}

	c := roundTrip(t, addr, caLogin("stored", "secret"))
	if b := read(t, c, 224); le.Uint16(b) != 0xac4 || le.Uint32(b[8:]) != 2000500 || b[46] != 0 {
		t.Fatalf("login: % x", b[:12])
	}
	if len(store.logins) != 1 || store.logins[0] != 2000500 {
		t.Fatalf("login not recorded: %v", store.logins)
	}
	// rathena's server account must not log in as a player
	c = roundTrip(t, addr, caLogin("s1", "p1"))
	if b := read(t, c, 26); le.Uint16(b) != 0x83e || le.Uint32(b[2:]) != 0 {
		t.Fatalf("server account: % x", b[:6])
	}
	// registering a name that only exists in the store is refused
	c = roundTrip(t, addr, caLogin("stored_M", "secret"))
	if b := read(t, c, 26); le.Uint16(b) != 0x83e || le.Uint32(b[2:]) != 1 {
		t.Fatalf("duplicate register: % x", b[:6])
	}
	// a new registration goes to the store, which picks the ID
	c = roundTrip(t, addr, caLogin("fresh_M", "secret"))
	if b := read(t, c, 224); le.Uint16(b) != 0xac4 || le.Uint32(b[8:]) != 2000100 {
		t.Fatalf("register: % x", b[:12])
	}
	if a := store.accounts["fresh"]; a == nil || a.Sex != 'M' {
		t.Fatalf("not stored: %+v", a)
	}
}

func TestCharsFromStore(t *testing.T) {
	login, loginAddr := startServer(t)
	cs := NewCharServer(login)
	cs.MapIP, cs.MapPort = net.ParseIP("127.0.0.1"), 5121
	store := newFakeStore()
	cs.Store = store
	// the account test/test gets ID 2000000 in startServer
	store.chars[150050] = &Character{ID: 150050, AccountID: 2000000, Slot: 0, Name: "Saved", Class: jobNovice,
		BaseLevel: 7, JobLevel: 1, Map: "prontera", X: 156, Y: 191, Sex: 1, Items: []Item{{ID: 1201, Equip: eqpHandR}}}
	store.chars[150051] = &Character{ID: 150051, AccountID: 2000099, Name: "Taken"}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go cs.Serve(l)
	lc := roundTrip(t, loginAddr, caLogin("test", "test"))
	acc := read(t, lc, 224)
	enter := make([]byte, 17)
	le.PutUint16(enter, 0x65)
	copy(enter[2:14], acc[8:12])
	copy(enter[6:10], acc[4:8])
	copy(enter[10:14], acc[12:16])
	enter[16] = 1
	c := roundTrip(t, l.Addr().String(), enter)
	read(t, c, 4)
	list := expectList(t, c, 1)
	if le.Uint32(list) != 150050 || cstr(list[108:132]) != "Saved" || le.Uint16(list[92:]) != 7 || cstr(list[142:158]) != "prontera.gat" {
		t.Fatalf("stored char not listed: % x", list[:16])
	}
	read(t, c, 12) // pincode

	c.Write(makeChar("taken", 1)) // name used by another account in the store
	if r := read(t, c, 3); le.Uint16(r) != 0x6e || r[2] != 0x00 {
		t.Fatalf("taken name: % x", r)
	}
	c.Write(makeChar("Newer", 1))
	b := read(t, c, 177)
	cid := le.Uint32(b[2:])
	if le.Uint16(b) != 0xb6f || cid != 150100 || store.chars[cid] == nil {
		t.Fatalf("create: id %d stored %v", cid, store.chars[cid])
	}

	del := func(cmd uint16) []byte {
		p := make([]byte, charPacketLen[cmd])
		le.PutUint16(p, cmd)
		le.PutUint32(p[2:], cid)
		return p
	}
	c.Write(del(0x827))
	read(t, c, 14)
	if store.chars[cid].DeleteDate == 0 {
		t.Fatal("delete reservation not saved")
	}
	c.Write(del(0x829))
	expectList(t, c, 1)
	if r := read(t, c, 10); le.Uint32(r[6:]) != 1 || store.chars[cid] != nil {
		t.Fatalf("delete: % x, still stored: %v", r, store.chars[cid] != nil)
	}
}

func TestSaveAll(t *testing.T) {
	cs := NewCharServer(nil)
	store := newFakeStore()
	cs.Store = store
	s := NewMapServer(cs)
	c := &Character{ID: 150200, Name: "Online", X: 10, Y: 20, Items: []Item{{ID: 2301}}}
	s.sessions[&mapSession{char: c}] = struct{}{}
	s.SaveAll()
	c.Items[0].Equip = eqpArmor // changes after the save must not leak into the saved copy
	if len(store.saves) != 1 || store.saves[0].X != 10 || store.saves[0].Items[0].Equip != 0 {
		t.Fatalf("saves: %+v", store.saves)
	}
}

// TestSQLStore runs against a real database with rathena's tables when RAGNAROK_TEST_DB holds a DSN.
func TestSQLStore(t *testing.T) {
	dsn := os.Getenv("RAGNAROK_TEST_DB")
	if dsn == "" {
		t.Skip("set RAGNAROK_TEST_DB to a DSN with rathena's tables to run")
	}
	s, err := OpenSQLStore(dsn)
	if err != nil {
		t.Fatal(err)
	}
	suffix := fmt.Sprint(time.Now().UnixNano() % 1e6)
	user := "gotest" + suffix
	a, err := s.CreateAccount(user, "secret", 'F')
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.db.Exec("DELETE FROM `login` WHERE `account_id` = ?", a.ID) })
	if got, err := s.LoadAccount(user); err != nil || got == nil || got.ID != a.ID || got.Sex != 'F' || got.Password != "secret" {
		t.Fatalf("load account: %+v %v", got, err)
	}
	if err := s.RecordLogin(a.ID, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}

	c := &Character{AccountID: a.ID, Slot: 2, Name: "GoChar" + suffix, BaseLevel: 1, JobLevel: 1,
		Str: 1, Agi: 1, Vit: 1, Int: 1, Dex: 1, Luk: 1, HP: 40, MaxHP: 40, SP: 11, MaxSP: 11,
		StatusPoint: 48, Hair: 3, HairColor: 2, Sex: 0, Map: "iz_int", X: 18, Y: 26}
	if err := s.CreateChar(c); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.DeleteChar(c.ID) })
	if taken, err := s.NameTaken(c.Name); err != nil || !taken {
		t.Fatalf("name taken: %v %v", taken, err)
	}
	// an item rathena wrote that this server does not know must survive a save
	if _, err := s.db.Exec("INSERT INTO `inventory` (`char_id`, `nameid`, `amount`, `identify`) VALUES (?, 909, 5, 1)", c.ID); err != nil {
		t.Fatal(err)
	}
	// so must the columns this server does not model of an item it knows
	if _, err := s.db.Exec("INSERT INTO `inventory` (`char_id`, `nameid`, `amount`, `identify`, `refine`, `card0`, `bound`, `unique_id`, `option_val0`) "+
		"VALUES (?, 1207, 1, 1, 7, 4001, 1, 18446744073709551615, -5)", c.ID); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.loadItems(c.ID)
	if err != nil || len(loaded) != 1 || loaded[0].Refine != 7 || loaded[0].Cards[0] != 4001 {
		t.Fatalf("load rathena item: %+v %v", loaded, err)
	}

	c.BaseLevel, c.Str, c.StatusPoint, c.X, c.Y = 5, 9, 3, 30, 40
	c.BaseExp, c.JobExp, c.SkillPoint = 70, 12, 2
	c.Skills = map[uint16]int{skNVBasic: 4}
	// a row rathena wrote with another flag (granted) is kept as is
	if _, err := s.db.Exec("INSERT INTO `skill` (`char_id`, `id`, `lv`, `flag`) VALUES (?, 142, 1, 3)", c.ID); err != nil {
		t.Fatal(err)
	}
	c.Items = []Item{{ID: 1201, Amount: 1, Equip: eqpHandR, Identify: 1}, {ID: 2301, Amount: 1, Identify: 1}, newItem(501, 12), loaded[0]}
	if err := s.SaveChar(c); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveChar(c); err != nil { // saving twice must not duplicate items
		t.Fatal(err)
	}
	list, err := s.LoadChars(a.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("load chars: %d %v", len(list), err)
	}
	got := list[0]
	if got.ID != c.ID || got.Slot != 2 || got.BaseLevel != 5 || got.Str != 9 || got.StatusPoint != 3 ||
		got.X != 30 || got.Y != 40 || got.Map != "iz_int" || got.Sex != 0 || got.HairColor != 2 ||
		got.BaseExp != 70 || got.JobExp != 12 || got.SkillPoint != 2 || got.Save != (startPoint{"iz_int", 18, 26}) {
		t.Fatalf("loaded %+v", got)
	}
	if !reflect.DeepEqual(got.Skills, map[uint16]int{skNVBasic: 4}) {
		t.Fatalf("skills %v", got.Skills)
	}
	var granted int
	s.db.QueryRow("SELECT COUNT(*) FROM `skill` WHERE `char_id` = ? AND `id` = 142 AND `flag` = 3", c.ID).Scan(&granted)
	if granted != 1 {
		t.Fatal("granted skill row lost")
	}
	if len(got.Items) != 4 {
		t.Fatalf("items %+v", got.Items)
	}
	for i, want := range c.Items {
		have := got.Items[i]
		if have.ID != want.ID || have.Amount != want.Amount || have.Equip != want.Equip || have.Refine != want.Refine ||
			have.Cards != want.Cards || have.Identify != 1 {
			t.Fatalf("item %d: have %+v want %+v", i, have, want)
		}
	}
	var jellopy int
	s.db.QueryRow("SELECT `amount` FROM `inventory` WHERE `char_id` = ? AND `nameid` = 909", c.ID).Scan(&jellopy)
	if jellopy != 5 {
		t.Fatalf("unknown item lost: amount %d", jellopy)
	}
	var bound, optVal int
	var unique uint64
	s.db.QueryRow("SELECT `bound`, `unique_id`, `option_val0` FROM `inventory` WHERE `char_id` = ? AND `nameid` = 1207", c.ID).Scan(&bound, &unique, &optVal)
	if bound != 1 || unique != 18446744073709551615 || optVal != -5 {
		t.Fatalf("extra columns lost: bound %d unique %d option %d", bound, unique, optVal)
	}
	if err := s.DeleteChar(c.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.LoadChars(a.ID); len(list) != 0 {
		t.Fatalf("still %d chars after delete", len(list))
	}
	var left int
	s.db.QueryRow("SELECT COUNT(*) FROM `skill` WHERE `char_id` = ?", c.ID).Scan(&left)
	if left != 0 {
		t.Fatalf("%d skill rows left after delete", left)
	}
}
