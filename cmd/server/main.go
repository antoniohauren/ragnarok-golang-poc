// Command server is a minimal Ragnarok Online login + char + map server modeled on rathena.
// Both run in one process and share memory; accounts and characters are not persisted.
package main

import (
	"flag"
	"log"
	"net"
	"strconv"
)

func main() {
	loginAddr := flag.String("login-addr", "127.0.0.1:6900", "login server listen address")
	charIP := flag.String("char-ip", "127.0.0.1", "char server IP, sent to the client and listened on")
	charPort := flag.Uint("char-port", 6121, "char server port")
	charName := flag.String("char-name", "rAthenaGo", "server name shown in the list")
	mapIP := flag.String("map-ip", "127.0.0.1", "map server IP, sent to the client after char select and listened on")
	mapPort := flag.Uint("map-port", 5121, "map server port sent to the client after char select")
	flag.Parse()

	login := NewLoginServer()
	// shortcut: char server is in-process, so the list is static; add 0x2710 registration for separate processes.
	login.CharServers = []ServerEntry{{IP: net.ParseIP(*charIP), Port: uint16(*charPort), Name: *charName}}
	login.AddAccount("test", "test", 'M')
	login.AddAccount("test2", "test2", 'F')

	char := NewCharServer(login)
	char.MapIP, char.MapPort = net.ParseIP(*mapIP), uint16(*mapPort)

	ll, err := net.Listen("tcp", *loginAddr)
	if err != nil {
		log.Fatal(err)
	}
	cl, err := net.Listen("tcp", net.JoinHostPort(*charIP, strconv.Itoa(int(*charPort))))
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("login server on %s (accounts: test/test, test2/test2, or user_M/user_F to register)", ll.Addr())
	ml, err := net.Listen("tcp", net.JoinHostPort(*mapIP, strconv.Itoa(int(*mapPort))))
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("char server on %s", cl.Addr())
	log.Printf("map server on %s", ml.Addr())
	go func() { log.Fatal(char.Serve(cl)) }()
	go func() { log.Fatal(NewMapServer(char).Serve(ml)) }()
	log.Fatal(login.Serve(ll))
}
