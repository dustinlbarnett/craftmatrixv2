// Command stubbedrock stands in for Mojang's Bedrock server in the engine
// tests. It answers the status request, takes the commands that the agent
// uses, and writes a world.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

func say(format string, a ...any) {
	fmt.Printf("[%s INFO] %s\n", time.Now().Format("2006-01-02 15:04:05:000"), fmt.Sprintf(format, a...))
}

// level is a level.dat without anything in it.
var level = []byte{10, 0, 0, 0, 4, 0, 0, 0, 10, 0, 0, 0}

// lan answers games in the local network, but not in their real language.
func lan(name string) {
	c, err := net.ListenPacket("udp", ":7551")
	if err != nil {
		panic(err)
	}
	b := make([]byte, 100)
	for {
		if _, from, err := c.ReadFrom(b); err == nil {
			c.WriteTo([]byte(name), from)
		}
	}
}

func main() {
	signal.Ignore(syscall.SIGTERM)
	set := map[string]string{}
	text, err := os.ReadFile("server.properties")
	if err != nil {
		panic(err)
	}
	for line := range strings.Lines(string(text)) {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && !strings.HasPrefix(k, "#") {
			set[k] = v
		}
	}
	say("Version: %s", os.Getenv("VERSION"))
	if set["level-seed"] == "crash" || strings.HasSuffix(os.Getenv("VERSION"), ".666") {
		say("This version does not start")
		os.Exit(3)
	}
	world := "worlds/" + set["level-name"]
	if err := os.MkdirAll(world+"/db", 0o755); err != nil {
		panic(err)
	}
	if _, err := os.Stat(world + "/crash"); err == nil {
		say("This world does not open")
		os.Exit(3)
	}
	if _, err := os.Stat(world + "/level.dat"); err != nil {
		os.WriteFile(world+"/level.dat", level, 0o644)
	}
	for _, f := range []string{"behavior", "resource"} {
		var list []struct {
			ID string `json:"pack_id"`
		}
		b, _ := os.ReadFile(world + "/world_" + f + "_packs.json")
		_ = json.Unmarshal(b, &list)
		for _, p := range list {
			say("Pack %s of type %s", p.ID, f)
		}
	}
	if b, _ := os.ReadFile(world + "/level.dat"); bytes.Contains(b, []byte("gametest\x01")) {
		say("Experiment gametest")
	}

	most, _ := strconv.Atoi(set["max-players"])
	var online []string
	var playing atomic.Int32
	go http.ListenAndServe(":"+set["server-port"], http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/join" {
			w.WriteHeader(404)
			return
		}
		if set["enable-lan-visibility"] == "false" {
			return // Mojang's server says nothing then
		}
		json.NewEncoder(w).Encode(map[string]any{"name": set["server-name"], "protocol": 1, "version": "1.26.71", "level": set["level-name"], "players": playing.Load(), "maxPlayers": most, "gameType": 0})
	}))
	if set["enable-lan-visibility"] == "true" {
		go lan(set["server-name"])
	}
	say("Server started.")
	say("Player connected: Steve, xuid: 2535400000000001, pfid: 1")

	db, held := world+"/db/000001.log", false
	write := func(s string) {
		f, err := os.OpenFile(db, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			panic(err)
		}
		f.WriteString(s)
		f.Close()
	}
	write("saved")
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		switch line := in.Text(); line {
		case "list":
			say("There are %d/%d players online:\n%s", len(online), most, strings.Join(online, ", "))
		case "join": // only for tests
			online = []string{"Steve", "Two Words"}
			playing.Store(2)
		case `kick "Two Words" Be nice`:
			online = online[:1]
			playing.Store(1)
		case "stop":
			say("Server stop requested.")
			time.Sleep(300 * time.Millisecond)
			say("Quit correctly")
			return
		case "save hold":
			held = true
			say("Saving...")
		case "save query":
			if !held {
				say("A previous save has not been completed.")
				continue
			}
			info, _ := os.Stat(db)
			lvl, _ := os.Stat(world + "/level.dat")
			say("Data saved. Files are now ready to be copied.")
			fmt.Printf("%s/db/000001.log:%d, %s/level.dat:%d\n", set["level-name"], info.Size(), set["level-name"], lvl.Size())
			write("later")
			os.WriteFile(world+"/db/000002.log", []byte("later"), 0o644)
		case "save resume":
			held = false
			say("Changes to the world are resumed.")
		default:
			say("Command: %s", line)
		}
	}
	// Without a console, it runs until it is killed.
	select {}
}
