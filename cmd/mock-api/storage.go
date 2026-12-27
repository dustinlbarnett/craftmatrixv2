package main

import (
	"slices"
	"strings"
	"time"
)

// storageView counts the copies, as the control plane does.
func (m *mock) storageView(st obj) obj {
	copies, size := 0, 0
	for _, b := range m.t["backups"] {
		if c, ok := b["copy"].(obj); ok && c["storage_id"] == st["id"] && c["state"] == "ready" {
			copies++
			size += b["size_bytes"].(int)
		}
	}
	return merge(obj{"copies": copies, "copies_bytes": size}, st)
}

func (m *mock) saveStorage(q *req, st obj) obj {
	m.unique("backup_storage", "name", q.in["name"], st["id"])
	if q.in["secret_access_key"] == nil && st["id"] == nil {
		stop(400, "invalid_request", "The secret key is missing")
	}
	if q.in["secret_access_key"] == "wrong" {
		stop(409, "storage_refused", "This did not work: the storage says SignatureDoesNotMatch")
	}
	if st["id"] != nil && (st["endpoint"] != q.in["endpoint"] || st["bucket"] != q.in["bucket"]) &&
		slices.ContainsFunc(m.t["backups"], func(b obj) bool { return isIn(b, st["id"]) }) {
		stop(409, "in_use", "There are copies in the bucket "+st["bucket"].(string)+". Add the other bucket as a new storage")
	}
	for _, f := range []string{"name", "provider", "endpoint", "region", "bucket", "access_key_id", "upload_limit_mbit"} {
		st[f] = q.in[f]
	}
	st["prefix"] = orDefault(q.in, "prefix", "")
	return st
}

func isIn(b obj, storageID any) bool {
	c, ok := b["copy"].(obj)
	return ok && c["storage_id"] == storageID
}

func copyReady(b obj) bool {
	c, ok := b["copy"].(obj)
	return ok && c["state"] == "ready"
}

// copyTo is what a new backup has to know about its storage.
func (m *mock) copyTo(storageID, keepOnHost any) obj {
	if storageID == nil {
		return obj{"on_host": true, "keep_on_host": true, "copy": nil}
	}
	st := m.find("backup_storage", storageID.(string))
	return obj{"on_host": true, "keep_on_host": keepOnHost != false,
		"copy": obj{"storage_id": st["id"], "storage_name": st["name"], "state": "waiting", "error": nil, "retry_at": nil}}
}

// startCopy sends a backup to its storage. A failed try waits for a person,
// because nobody waits 15 minutes for a mock.
func (m *mock) startCopy(b obj) {
	c, ok := b["copy"].(obj)
	if !ok {
		return
	}
	j := m.newJob("upload_backup", nil, nil, "system", "queued", func() {
		c["state"], c["error"], c["retry_at"] = "ready", nil, nil
		b["on_host"] = b["keep_on_host"]
	})
	j["host_id"] = b["host_id"]
	c["state"], c["error"], c["retry_at"] = "uploading", nil, nil
	m.copyOf[j["id"].(string)] = c
	go m.runJob(j)
}

// copyFailed notes why a copy could not be made.
func (m *mock) copyFailed(j obj) {
	if c, ok := m.copyOf[j["id"].(string)]; ok {
		c["state"], c["error"], c["retry_at"] = "waiting", j["error"].(obj)["message"], ts(time.Now().Add(15*time.Minute))
	}
}

func (m *mock) storageHandlers(h map[string]handlerFunc) {
	h["listBackupStorage"] = func(*req) any {
		out := []obj{}
		for _, st := range m.t["backup_storage"] {
			out = append(out, m.storageView(st))
		}
		return obj{"items": out}
	}
	h["createBackupStorage"] = func(q *req) any {
		st := m.add("backup_storage", merge(m.saveStorage(q, obj{}), obj{"id": newID(), "created_at": now()}))
		m.audit("user", q.user, q.op, "backup_storage", st, "succeeded")
		return m.storageView(st)
	}
	h["replaceBackupStorage"] = func(q *req) any {
		st := m.saveStorage(q, m.find("backup_storage", q.id()))
		for _, b := range m.t["backups"] {
			if isIn(b, st["id"]) {
				b["copy"].(obj)["storage_name"] = st["name"]
			}
		}
		m.audit("user", q.user, q.op, "backup_storage", st, "succeeded")
		return m.storageView(st)
	}
	h["deleteBackupStorage"] = func(q *req) any {
		st := m.find("backup_storage", q.id())
		names := []string{}
		for _, s := range m.t["schedules"] {
			if s["storage_id"] == st["id"] {
				names = append(names, s["name"].(string))
			}
		}
		if len(names) > 0 {
			stop(409, "in_use", "These schedules use it: "+strings.Join(names, ", "))
		}
		if m.storageView(st)["copies"] != 0 && q.URL.Query().Get("abandon_copies") != "true" {
			stop(409, "in_use", "There are copies of backups in this storage")
		}
		m.drop("backups", func(b obj) bool { return isIn(b, st["id"]) && b["on_host"] == false })
		for _, b := range m.t["backups"] {
			if isIn(b, st["id"]) {
				b["copy"], b["keep_on_host"] = nil, true
			}
		}
		m.drop("backup_storage", func(o obj) bool { return o["id"] == st["id"] })
		m.audit("user", q.user, q.op, "backup_storage", st, "succeeded")
		return nil
	}
	h["copyBackup"] = func(q *req) any {
		b := m.find("backups", q.id())
		if b["state"] != "ready" || b["on_host"] == false {
			stop(409, "wrong_state", "This backup is not on its host any more")
		}
		if c, ok := b["copy"].(obj); ok && c["state"] != "failed" && c["state"] != "waiting" {
			stop(409, "wrong_state", "This backup has a copy already, or it is on its way")
		}
		merge(b, m.copyTo(q.in["storage_id"], q.in["keep_on_host"]))
		m.audit("user", q.user, q.op, "backup", b, "accepted")
		if m.find("hosts", b["host_id"].(string))["status"] == "online" {
			m.startCopy(b)
		}
		return b
	}
}
