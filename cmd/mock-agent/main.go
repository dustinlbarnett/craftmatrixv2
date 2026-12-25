// Command mock-agent pretends to be a host agent. It follows
// contracts/agent.openapi.yaml but starts no containers.
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"craftmatrix/pkg/enroll"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:9443", "address of the agent API")
	control := flag.String("control", "127.0.0.1:9444", "address of the /__mock controls, empty for none")
	hostID := flag.String("host-id", "00000000-0000-4000-8000-0000000000a1", "host id when -token is not used")
	token := flag.String("token", "", "enrollment token: serve mutual TLS and wait for enrollment. Without it, serve plain HTTP")
	step := flag.Duration("step", 300*time.Millisecond, "time each step takes")
	flag.Parse()

	m := newMock(*hostID, *step)
	if *token != "" {
		t, err := enroll.ParseToken(*token)
		if err != nil {
			log.Fatal(err)
		}
		if m.agent, err = enroll.NewAgent(t); err != nil {
			log.Fatal(err)
		}
		m.hostID = t.HostID
	}
	h, err := m.handler()
	if err != nil {
		log.Fatal(err)
	}
	if *control != "" {
		go func() { log.Fatal(http.ListenAndServe(*control, m.controls())) }()
	}
	srv := &http.Server{Addr: *listen, Handler: h}
	if m.agent != nil {
		srv.TLSConfig = m.agent.ServerTLS()
		log.Printf("mock agent for host %s waits for enrollment on %s", m.hostID, *listen)
		log.Fatal(srv.ListenAndServeTLS("", ""))
	}
	log.Printf("mock agent for host %s on %s, plain HTTP, already enrolled", m.hostID, *listen)
	log.Fatal(srv.ListenAndServe())
}
