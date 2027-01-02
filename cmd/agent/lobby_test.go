package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"craftmatrix/lobby"
	"craftmatrix/protect"
)

// TestRealLobby installs the plugins for portals and for protection on the real
// Paper, and gives the first one servers while it runs.
func TestRealLobby(t *testing.T) {
	const image = "localhost/cm-test-paper"
	a := start(t)
	id := newID(63)
	wipe(t, id)
	if engineCall(t, "GET", "/images/"+image+"/json", nil) != 200 {
		t.Skip("the image " + image + " was not built")
	}
	hash := sha256.Sum256(lobby.Jar)
	sum := hex.EncodeToString(hash[:])
	a.call(204, "PUT", "/plugin-files/"+sum, lobby.Jar)
	protectHash := sha256.Sum256(protect.Jar)
	protectSum := hex.EncodeToString(protectHash[:])
	a.call(204, "PUT", "/plugin-files/"+protectSum, protect.Jar)
	a.ok(with(deploy(id, with(spec(id, a.port+1), func(o obj) { o["image"], o["memory_mb"] = image, 2048 })), func(o obj) {
		o["plugins"] = []obj{{"file_name": "craftmatrix-lobby.jar", "sha256": sum, "enabled": true}, {"file_name": protect.FileName, "sha256": protectSum, "enabled": true}}
	}))
	want(t, "log", a.logs(id), "Enabling CraftMatrixLobby v"+lobby.Version)
	want(t, "log", a.logs(id), "Enabling CraftMatrixProtect v"+protect.Version)

	list := `{"servers":[{"id":"a","name":"survival","state":"online"}]}`
	to := url.Values{"path": {lobby.ServersFile}, "size_bytes": {fmt.Sprint(len(list))}, "replace": {"true"}}
	a.call(204, "PUT", "/instances/"+id+"/files/content?"+to.Encode(), []byte(list))
	eventually(t, 20*time.Second, func() error {
		// The command says what the plugin has read.
		if out := a.exec(id, "rcon-cli", "portals list"); !strings.Contains(out, "survival: no spot is free, online") {
			return errors.New(out)
		}
		return nil
	})
	answer := func(command string) string {
		out := a.call(200, "POST", "/instances/"+id+"/command", obj{"command": command})["output"].(string)
		if strings.ContainsAny(out, "\x1b§") {
			t.Errorf("colors in the answer: %q", out)
		}
		return out
	}
	want(t, "list", answer("list"), "There are 0 of a max of")
	want(t, "portals", answer("portals list"), "survival: no spot is free, online")
	want(t, "unknown command", answer("nosuchthing"), "nosuchthing<--[HERE]")
	want(t, "not ASCII", answer("whitelist add "+strings.Repeat("é", 690)), "exist")
	status := a.call(200, "GET", "/instances/"+id+"/files/content?path="+url.QueryEscape(lobby.StatusFile), nil)
	if status["proxy_answers"] != nil || len(status["spots"].([]any)) != 0 {
		t.Error("status", status)
	}
	want(t, "owner", a.exec(id, "ls", "-ln", lobby.ServersFile), " 1000 ")
}
