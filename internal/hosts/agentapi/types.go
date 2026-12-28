package agentapi

import (
	"encoding/json"
	"time"
)

// Status is the answer of getStatus.
type Status struct {
	HostID          string           `json:"host_id"`
	AgentVersion    string           `json:"agent_version"`
	Update          *Updates         `json:"update"` // nil if the agent takes no updates
	Checks          json.RawMessage  `json:"checks"`
	NetworkRevision *string          `json:"network_revision"`
	PassivePeers    bool             `json:"passive_peers"`
	Engine          Engine           `json:"engine"`
	CPUCount        int              `json:"cpu_count"`
	MemoryTotalMB   int              `json:"memory_total_mb"`
	MemoryFreeMB    int              `json:"memory_free_mb"`
	DiskTotalMB     int64            `json:"disk_total_mb"`
	DiskFreeMB      int64            `json:"disk_free_mb"`
	UsedPorts       []int            `json:"used_ports"`
	Instances       []InstanceStatus `json:"instances"`
}

// Updates is what an agent says about updateAgent.
type Updates struct {
	Arch string  `json:"arch"`
	Last *Update `json:"last"`
}

type Update struct {
	ID      string  `json:"id"`
	Version string  `json:"version"`
	State   string  `json:"state"` // running, succeeded or failed
	Message *string `json:"message"`
}

type Engine struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Rootless bool   `json:"rootless"`
}

type InstanceStatus struct {
	InstanceID      string          `json:"instance_id"`
	State           string          `json:"state"`
	DesiredState    string          `json:"desired_state"`
	Players         *Players        `json:"players"`
	VolumeSizeMB    *int64          `json:"volume_size_mb"`
	PluginsRevision int             `json:"plugins_revision"`
	OutsideServers  []OutsideServer `json:"outside_servers"`
}

type Players struct {
	Online int `json:"online"`
	Max    int `json:"max"`
}

type OutsideServer struct {
	Alias   string  `json:"alias"`
	Online  bool    `json:"online"`
	Version *string `json:"version"`
}

// Operation is the progress or result of a job on the host.
type Operation struct {
	ID         string          `json:"id"`
	Action     string          `json:"action"`
	State      string          `json:"state"` // running, succeeded or failed
	Revision   int             `json:"revision"`
	Progress   int             `json:"progress"`
	Steps      []Step          `json:"steps"`
	Error      *OperationError `json:"error"`
	Result     json.RawMessage `json:"result"`
	FinishedAt *time.Time      `json:"finished_at"`
}

type Step struct {
	Name    string  `json:"name"`
	State   string  `json:"state"`
	Message *string `json:"message"`
}

type OperationError struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	LogTail []string `json:"log_tail"`
}
