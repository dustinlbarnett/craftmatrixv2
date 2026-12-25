// Command mock-api serves contracts/api.openapi.yaml from memory, with sample
// data and simulated jobs. It is for building the web UI.
package main

import (
	"flag"
	"log"
	"net/http"
	"time"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "address to serve on")
	step := flag.Duration("step", 500*time.Millisecond, "time each job step takes")
	flag.Parse()
	h, err := newMock(*step).handler()
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("mock API on http://%s/api/v1 - sign in as admin, operator or viewer with password %q and code %s", *listen, mockPassword, mockCode)
	log.Fatal(http.ListenAndServe(*listen, h))
}
