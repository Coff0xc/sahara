package main

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"runtime/debug"
	"strconv"
	"time"

	"github.com/lib/pq"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("expected one local test port")
	}
	port, err := strconv.ParseUint(os.Args[1], 10, 16)
	if err != nil || port == 0 {
		log.Fatal("invalid test port")
	}
	connector, err := pq.NewConnectorConfig(pq.Config{Host: "127.0.0.1", Port: uint16(port), User: "demo", Database: "demo", SSLMode: pq.SSLModeDisable, ConnectTimeout: 2 * time.Second})
	if err != nil {
		log.Fatal("client configuration", err)
	}
	db := sql.OpenDB(connector)
	defer db.Close()
	query := "SELECT service, status FROM demo_inventory"
	check := func() {
		rows, err := db.Query(query)
		if err != nil {
			log.Fatal("catalog read", err)
		}
		defer rows.Close()
		var received []string
		for rows.Next() {
			var name, status string
			if err := rows.Scan(&name, &status); err != nil {
				log.Fatal(err)
			}
			received = append(received, name+":"+status)
		}
		if rows.Err() != nil || len(received) != 2 || received[0] != "inventory:ready" || received[1] != "maintenance:scheduled" {
			log.Fatal("incorrect fixture rows")
		}
	}
	check()
	if _, err := db.Exec("SELECT 1"); err == nil {
		log.Fatal("unexpected query outside the fixture catalog")
	}
	check()
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path == "github.com/lib/pq" {
				fmt.Println(dep.Path, dep.Version)
				return
			}
		}
	}
	log.Fatal("driver version unavailable")
}
