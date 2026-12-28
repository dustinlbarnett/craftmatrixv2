package main

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"craftmatrix/internal/mocklog"
)

const installScript = "#!/bin/sh\necho 'This is the mock installer. It changes nothing.'\n"

func (m *mock) installCommand(r *http.Request, host obj) obj {
	network := host["network"].(obj)["mode"].(string)
	if network == "wireguard" {
		network += " --subnet " + m.subnet
		if host["network"].(obj)["behind_firewall"] == true {
			network += fmt.Sprintf(" --address %s --control-plane-wireguard %s --control-plane-wireguard-key bW9ja21vY2ttb2NrbW9ja21vY2ttb2NrbW9ja21vY2s=", host["private_address"], m.panelEndpoint())
		}
	}
	from := "http://" + r.Host
	return obj{
		"command": fmt.Sprintf("curl -fsSLO %s/api/v1/install/install.sh && echo '%s  install.sh' | sha256sum -c && sudo sh install.sh --from %s --network %s",
			from, mocklog.Sum(installScript), from, network),
		"bundles": []obj{
			{"arch": "amd64", "file": "craftmatrix-install-amd64.tar.gz", "sha256": mocklog.Sum(installScript)},
			{"arch": "arm64", "file": "craftmatrix-install-arm64.tar.gz", "sha256": mocklog.Sum(installScript)},
		},
	}
}

func (m *mock) installFile(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Write([]byte(installScript))
}

// openEnrollment gives a host a new token and, like the real control plane,
// connects by itself a little later.
func (m *mock) openEnrollment(q *req, host obj) obj {
	expires := ts(time.Now().Add(time.Hour))
	if host["status"] == "pending" {
		host["enrollment"] = obj{"state": "waiting_for_agent", "message": nil, "token_expires_at": expires, "last_tried_at": nil}
		go func() {
			time.Sleep(10 * m.step)
			m.mu.Lock()
			defer m.mu.Unlock()
			m.tryEnroll(host)
		}()
	}
	return obj{"host": host, "token": "cme1.mock-token", "expires_at": expires, "install": m.installCommand(q.Request, host)}
}

// tryEnroll returns the error code, or "" if the host is enrolled.
func (m *mock) tryEnroll(host obj) string {
	e, waiting := host["enrollment"].(obj)
	if !waiting {
		return ""
	}
	code := m.failNext["enroll"]
	delete(m.failNext, "enroll")
	if code != "" {
		e["last_tried_at"] = now()
		if code == "enrollment_failed" {
			e["state"], e["message"] = "failed", "The agent has a different token"
		}
	} else {
		merge(host, online())
		if n := host["network"].(obj); n["mode"] == "wireguard" {
			n["public_key"], n["up_to_date"] = "bW9ja21vY2ttb2NrbW9ja21vY2ttb2NrbW9ja21vY2s=", true
		}
	}
	m.publish("host", host)
	return code
}

// updateAgent takes a few steps, like the real update.
func (m *mock) updateAgent(q *req) any {
	host := m.find("hosts", q.id())
	update, _ := host["agent_update"].(obj)
	switch {
	case update != nil && update["state"] == "running", host["agent_outdated"] == false:
		stop(409, "wrong_state", "The agent on this host is up to date or already being updated")
	case host["status"] != "online":
		stop(409, "host_offline", "The host does not answer")
	case host["agent_updatable"] == false:
		stop(409, "agent_outdated", "Run the install command on the host once more")
	}
	code := m.failNext[q.op]
	delete(m.failNext, q.op)
	update = obj{"state": "running", "version": "0.2.0-mock", "message": nil, "started_at": now()}
	host["agent_update"] = update
	event := m.audit("user", q.user, q.op, "host", host, "accepted")
	event["result"] = "running"
	go func() {
		time.Sleep(10 * m.step)
		m.mu.Lock()
		defer m.mu.Unlock()
		event["result"] = "succeeded"
		if code != "" {
			event["result"] = "failed"
			update["state"], update["message"] = "failed", "The update failed, so version 0.1.0-mock runs again. Simulated failure: "+code
		} else {
			host["agent_update"], host["agent_outdated"], host["agent_version"] = nil, false, update["version"]
		}
		m.publish("host", host)
	}()
	m.publish("host", host)
	return m.hostView(host)
}

// freeAddress returns the first unused address in the WireGuard range.
func (m *mock) freeAddress() string {
	for n := 1; n < 254; n++ { // the last one is the control plane's
		a := strings.TrimSuffix(m.subnet, "0/24") + strconv.Itoa(n)
		if !slices.ContainsFunc(m.t["hosts"], func(h obj) bool { return h["private_address"] == a }) {
			return a
		}
	}
	stop(409, "conflict", "The WireGuard range is full")
	return ""
}

const defaultPanelEndpoint = "panel.example:51821"

func (m *mock) panelEndpoint() string {
	if m.panel != "" {
		return m.panel
	}
	return defaultPanelEndpoint
}

func (m *mock) wireguardHandlers(h map[string]handlerFunc) {
	locked := func() bool {
		return slices.ContainsFunc(m.t["hosts"], func(h obj) bool {
			return h["network"].(obj)["mode"] == "wireguard" && h["status"] != "pending"
		})
	}
	settings := func() obj {
		return obj{"subnet": m.subnet, "locked": locked(), "panel_endpoint": m.panelEndpoint(), "default_panel_endpoint": defaultPanelEndpoint}
	}
	h["getWireguardSettings"] = func(*req) any { return settings() }
	h["updateWireguardSettings"] = func(q *req) any {
		if subnet, ok := q.in["subnet"].(string); ok && subnet != m.subnet {
			if locked() {
				stop(409, "in_use", "A WireGuard host is already enrolled")
			}
			m.subnet = subnet
			for _, host := range m.t["hosts"] {
				if host["network"].(obj)["mode"] == "wireguard" {
					old := host["private_address"]
					host["private_address"] = m.freeAddress()
					if host["agent_address"] == old {
						host["agent_address"] = host["private_address"]
					}
					m.publish("host", host)
				}
			}
		}
		if endpoint, ok := q.in["panel_endpoint"]; ok {
			m.panel, _ = endpoint.(string)
		}
		m.audit("user", q.user, q.op, "", nil, "succeeded")
		return settings()
	}
	// The real one checks the proof with the secret of the token.
	h["registerWireguardKey"] = func(q *req) any {
		host := m.find("hosts", q.in["host_id"].(string))
		if n := host["network"].(obj); n["behind_firewall"] != true || host["enrollment"] == nil {
			stop(409, "enrollment_failed", "The token does not belong to a host behind a firewall, or it has expired")
		} else {
			n["public_key"] = q.in["public_key"]
		}
		return nil
	}
}

func (m *mock) newHost(q *req) obj {
	in := q.in
	network, private := obj{"mode": in["network_mode"], "public_key": nil, "endpoint": nil, "behind_firewall": in["behind_firewall"] == true, "up_to_date": true}, in["private_address"]
	firewalled, address := in["behind_firewall"] == true, in["agent_address"]
	if firewalled && (in["network_mode"] != "wireguard" || in["wireguard_endpoint"] != nil) {
		stop(400, "invalid_request", "A host behind a firewall needs WireGuard, and has no endpoint")
	} else if !firewalled && address == nil {
		stop(400, "invalid_request", "The host needs an address")
	}
	if in["network_mode"] == "wireguard" {
		if private != nil {
			stop(400, "invalid_request", "The control plane picks the address for WireGuard")
		}
		if !firewalled {
			network["endpoint"] = orDefault(in, "wireguard_endpoint", fmt.Sprintf("%s:51820", address))
		}
		network["up_to_date"] = false
		private = m.freeAddress()
		if address == nil {
			address = private
		}
	}
	return m.add("hosts", obj{"id": newID(), "name": in["name"], "agent_address": address,
		"agent_port": orDefault(in, "agent_port", 9443), "private_address": private, "network": network,
		"backend_port_min": orDefault(in, "backend_port_min", 25600), "backend_port_max": orDefault(in, "backend_port_max", 25699),
		"status": "pending", "enrollment": nil, "checks": []obj{}, "agent_outdated": false, "agent_updatable": false, "agent_update": nil,
		"usage": nil, "last_seen_at": nil, "agent_version": nil, "engine": nil, "capacity": nil})
}
