package main

import (
	"flag"
	"log"
	"net/http"

	"walsse/internal/broker"
	"walsse/internal/wal"
)

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	walPath := flag.String("wal", "events.wal", "WAL file path")
	flag.Parse()

	store, err := wal.Open(*walPath)
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()

	b := broker.New(store)
	defer b.Close()

	log.Printf("listening on %s", *addr)
	log.Fatal(http.ListenAndServe(*addr, b))
}
