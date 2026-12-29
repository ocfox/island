// Package protocol defines the strongly-typed JSON-RPC wire protocol carried
// over SSH subsystems between the induo CLI and the RAM stage agent.
package protocol

// SubsystemName is the SSH subsystem identifier exposed by the RAM stage agent.
const SubsystemName = "induo-rpc@v1"

// InjectFile describes a single file written into the freshly imaged target rootfs.
type InjectFile struct {
	Path string `json:"path"` // absolute path inside the target rootfs (e.g. /var/lib/kix/host.key)
	Mode uint32 `json:"mode"` // POSIX permission bits (e.g. 0600)
	Data []byte `json:"data"`
}

// Request is a single framed JSON message from CLI to agent.
type Request struct {
	Op         string       `json:"op"`
	Disk       string       `json:"disk,omitempty"`
	Compressed bool         `json:"compressed,omitempty"`
	MinBytes   int64        `json:"min_bytes,omitempty"`
	Files      []InjectFile `json:"files,omitempty"`
}

// Response is a single framed JSON message from agent to CLI.
type Response struct {
	OK            bool       `json:"ok"`
	Error         string     `json:"error,omitempty"`
	Stage         *StageInfo `json:"stage,omitempty"`
	BytesWritten  int64      `json:"bytes_written,omitempty"`
	SHA256        string     `json:"sha256,omitempty"`
	GPTValid      bool       `json:"gpt_valid,omitempty"`
	InjectedCount int        `json:"injected_count,omitempty"`
	WatchdogState string     `json:"watchdog_state,omitempty"`
}

// Disk describes a physical block device discovered by the agent or probe.
type Disk struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"size_bytes"`
	Model     string `json:"model,omitempty"`
	IsRoot    bool   `json:"is_root,omitempty"`
}

// StageInfo summarizes the live RAM stage environment.
type StageInfo struct {
	Arch          string `json:"arch"`
	MemTotalBytes int64  `json:"mem_total_bytes"`
	MemAvailBytes int64  `json:"mem_avail_bytes"`
	Disks         []Disk `json:"disks"`
	WatchdogState string `json:"watchdog_state"`
	WatchdogLeft  int    `json:"watchdog_left_sec"`
}

// NetConfig is serialized into /etc/induo/net.json inside the stage overlay.
type NetConfig struct {
	Interfaces []NetInterface `json:"interfaces"`
}

// NetInterface holds the addressing information to replay inside the RAM stage.
type NetInterface struct {
	MAC     string `json:"mac"`
	Address string `json:"address"`
	Gateway string `json:"gateway,omitempty"`
	Family  string `json:"family"` // "inet" or "inet6"
	Dynamic bool   `json:"dynamic"`
}
