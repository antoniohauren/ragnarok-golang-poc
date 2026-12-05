// Command server is a minimal Ragnarok Online login + char + map server modeled on rathena.
// All three run in one process and share memory. With -db (or RAGNAROK_DB) accounts and characters
// are kept in rathena's MySQL/MariaDB tables; without it they live only in memory.
package main

import (
	"flag"
	"log"
	"net"
	"os"
	"os/signal"
	"strconv"
	"time"
)

func main() {
	loginAddr := flag.String("login-addr", "127.0.0.1:6900", "login server listen address")
	charIP := flag.String("char-ip", "127.0.0.1", "char server IP, sent to the client and listened on")
	charPort := flag.Uint("char-port", 6121, "char server port")
	charName := flag.String("char-name", "rAthenaGo", "server name shown in the list")
	mapIP := flag.String("map-ip", "127.0.0.1", "map server IP, sent to the client after char select and listened on")
	mapPort := flag.Uint("map-port", 5121, "map server port sent to the client after char select")
	dsn := flag.String("db", os.Getenv("RAGNAROK_DB"), "MySQL/MariaDB DSN with rathena's tables, e.g. user:pass@tcp(127.0.0.1:3306)/ragnarok; empty keeps everything in memory")
	autosave := flag.Duration("autosave", 5*time.Minute, "how often online characters are saved to the database")
	rathena := flag.String("rathena", os.Getenv("RATHENA_DIR"), "rathena folder to load the item database from (db/<mode>/item_db.yml and db/import); empty uses a few built-in items")
	mode := flag.String("mode", "pre-re", "rathena database mode: pre-re or re")
	flag.Parse()

	if *rathena != "" {
		start := time.Now()
		db, err := LoadItemDB(*rathena, *mode)
		if err != nil {
			log.Fatalf("item database: %v", err)
		}
		itemDB, itemByName = db, indexItemNames(db)
		usable := 0
		for _, d := range db {
			if d.Heal.On {
				usable++
			}
		}
		log.Printf("item database: %d items (%d usable with itemheal) from %s (%s) in %s",
			len(db), usable, *rathena, *mode, time.Since(start).Round(time.Millisecond))

		start = time.Now()
		if maps, err = LoadMapCache(*rathena, *mode); err != nil {
			log.Fatalf("map cache: %v", err)
		}
		if warps, err = LoadWarps(*rathena, *mode); err != nil {
			log.Fatalf("warps: %v", err)
		}
		n := 0
		for _, list := range warps {
			n += len(list)
		}
		log.Printf("maps: %d maps and %d warps in %s", len(maps), n, time.Since(start).Round(time.Millisecond))

		start = time.Now()
		if jobDB, err = LoadJobDB(*rathena, *mode); err != nil {
			log.Fatalf("job database: %v", err)
		}
		log.Printf("job database: %d classes in %s", len(jobDB), time.Since(start).Round(time.Millisecond))

		start = time.Now()
		if skillDB, err = LoadSkillDB(*rathena, *mode); err != nil {
			log.Fatalf("skill database: %v", err)
		}
		skillByName = indexSkillNames(skillDB)
		if skillTrees, err = LoadSkillTree(*rathena, *mode, skillByName); err != nil {
			log.Fatalf("skill tree: %v", err)
		}
		log.Printf("skills: %d in the database, trees for %d classes in %s", len(skillDB), len(skillTrees),
			time.Since(start).Round(time.Millisecond))

		if sizeFix, attrFix, err = LoadBattleDB(*rathena, *mode); err != nil {
			log.Fatalf("size/element tables: %v", err)
		}

		start = time.Now()
		if mobDB, err = LoadMobDB(*rathena, *mode); err != nil {
			log.Fatalf("mob database: %v", err)
		}
		if mobSpawns, err = LoadMobSpawns(*rathena, *mode, mobDB); err != nil {
			log.Fatalf("monster spawns: %v", err)
		}
		n = 0
		for _, list := range mobSpawns {
			for _, sp := range list {
				n += sp.Num
			}
		}
		log.Printf("monsters: %d in the database, %d spawned on %d maps in %s", len(mobDB), n, len(mobSpawns),
			time.Since(start).Round(time.Millisecond))
	} else {
		log.Printf("no -rathena given: only %d built-in items and the Novice, no map cells or warps", len(itemDB))
	}

	login := NewLoginServer()
	// shortcut: char server is in-process, so the list is static; add 0x2710 registration for separate processes.
	login.CharServers = []ServerEntry{{IP: net.ParseIP(*charIP), Port: uint16(*charPort), Name: *charName}}
	char := NewCharServer(login)
	char.MapIP, char.MapPort = net.ParseIP(*mapIP), uint16(*mapPort)
	if *dsn != "" {
		store, err := OpenSQLStore(*dsn)
		if err != nil {
			log.Fatalf("database: %v", err)
		}
		login.Store, char.Store = store, store
		log.Printf("database connected: accounts and characters are saved (autosave every %s)", *autosave)
	} else {
		login.AddAccount("test", "test", 'M')
		login.AddAccount("test2", "test2", 'F')
		log.Printf("no -db given: accounts and characters live in memory (test/test, test2/test2)")
	}
	mapServer := NewMapServer(char)
	go mapServer.UnitLoop(100 * time.Millisecond)
	if *dsn != "" {
		go mapServer.Autosave(*autosave)
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, os.Interrupt)
		go func() { // Ctrl+C: save who is online before exiting
			<-stop
			log.Printf("shutting down: saving online characters")
			mapServer.SaveAll()
			os.Exit(0)
		}()
	}

	ll, err := net.Listen("tcp", *loginAddr)
	if err != nil {
		log.Fatal(err)
	}
	cl, err := net.Listen("tcp", net.JoinHostPort(*charIP, strconv.Itoa(int(*charPort))))
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("login server on %s (user_M/user_F registers a new account)", ll.Addr())
	ml, err := net.Listen("tcp", net.JoinHostPort(*mapIP, strconv.Itoa(int(*mapPort))))
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("char server on %s", cl.Addr())
	log.Printf("map server on %s", ml.Addr())
	go func() { log.Fatal(char.Serve(cl)) }()
	go func() { log.Fatal(mapServer.Serve(ml)) }()
	log.Fatal(login.Serve(ll))
}
