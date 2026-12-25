package ui

// AdapterInfo describes an adapter for the editor: what it is for and the
// options it reads.
type AdapterInfo struct {
	Name    string       `json:"name"`
	About   string       `json:"about"`
	Options []OptionInfo `json:"options"`
}

// OptionInfo describes one option of an adapter.
type OptionInfo struct {
	Key      string `json:"key"`
	About    string `json:"about"`
	Required bool   `json:"required,omitempty"`
	Secret   bool   `json:"secret,omitempty"`
}

var sshOptions = []OptionInfo{
	{Key: "user", About: "SSH user (root)"},
	{Key: "port", About: "SSH port (22)"},
	{Key: "key", About: "path to the private key"},
	{Key: "known_hosts", About: "path to the known_hosts file"},
	{Key: "sudo", About: "true to run commands through sudo"},
	{Key: "timeout_sec", About: "seconds to wait for the node to go down (600)"},
}

// Catalogue lists the adapters the editor offers, by the place in the
// model they are used. Other adapter names can still be typed in.
var Catalogue = map[string][]AdapterInfo{
	"shutdown": {
		{Name: "sshdocker", About: "Linux with Docker: stop containers, databases last, unmount NFS, power off", Options: append([]OptionInfo{
			{Key: "docker_stop_timeout", About: "seconds a container gets to stop (30)"},
			{Key: "db_stop_timeout", About: "seconds a database container gets to stop (120)"},
		}, sshOptions...)},
		{Name: "sshsystemd", About: "Linux: stop the listed units, then power off", Options: append([]OptionInfo{
			{Key: "stop_units", About: "systemd units to stop first"},
		}, sshOptions...)},
		{Name: "truenas", About: "TrueNAS: shut down through its API", Options: []OptionInfo{
			{Key: "api_key", About: "API key; use env://NAME", Required: true, Secret: true},
			{Key: "username", About: "user the key belongs to (root)"},
			{Key: "url", About: "API address, if not wss://<address>/api/current"},
			{Key: "insecure_tls", About: "true to accept a self-signed certificate"},
			{Key: "timeout_sec", About: "seconds to wait for the node to go down (600)"},
		}},
		{Name: "sparkplug", About: "Sparkplug: shut down through its API", Options: []OptionInfo{
			{Key: "device", About: "the Sparkplug device entry", Required: true},
		}},
		{Name: "sshcommand", About: "anything with SSH: run one command (Unraid powerdown, Synology poweroff, Windows shutdown /s /t 0)", Options: append([]OptionInfo{
			{Key: "command", About: "the command that shuts the host down", Required: true},
			{Key: "before", About: "commands to run first, as a list"},
		}, sshOptions...)},
		{Name: "proxmox", About: "Proxmox VE: shut the node down through its API; guests stop in their order", Options: []OptionInfo{
			{Key: "api_token", About: "user@realm!tokenid=secret; use env://NAME", Required: true, Secret: true},
			{Key: "node", About: "the node's name in Proxmox, if not its name here"},
			{Key: "url", About: "API address, if not https://<address>:8006"},
			{Key: "insecure_tls", About: "true to accept a self-signed certificate"},
			{Key: "timeout_sec", About: "seconds to wait for the node to go down (600)"},
		}},
		{Name: "redfish", About: "a server's management controller (iDRAC, iLO, OpenBMC): graceful shutdown", Options: []OptionInfo{
			{Key: "device", About: "the redfish device entry", Required: true},
			{Key: "timeout_sec", About: "seconds to wait for the node to go down (600)"},
		}},
		{Name: "ansible", About: "escape hatch: run a playbook", Options: []OptionInfo{
			{Key: "playbook", About: "path of the playbook", Required: true},
			{Key: "inventory", About: "inventory file or host list"},
			{Key: "limit", About: "hosts to limit the run to (the node's name)"},
			{Key: "extra_vars", About: "variables for the playbook, as a map"},
		}},
		{Name: "agent", About: "the circadian agent on the node; adopt the node from a network scan to fill this in", Options: []OptionInfo{
			{Key: "token", About: "token from the adoption; a file:// reference", Required: true, Secret: true},
			{Key: "fingerprint", About: "the agent's certificate, from the adoption", Required: true},
			{Key: "port", About: "the agent's port (8793)"},
			{Key: "wake_after_min", About: "the node's clock powers it on this many minutes after the shutdown"},
			{Key: "dead_man_min", About: "on battery and out of contact this long, the node shuts itself down"},
			{Key: "timeout_sec", About: "seconds to wait for the node to go down (600)"},
		}},
	},
	"wake": {
		{Name: "autopoweron", About: "the BIOS powers the node on when AC returns; just wait", Options: []OptionInfo{
			{Key: "timeout_sec", About: "seconds to wait before the next method (300)"},
		}},
		{Name: "wol", About: "wake-on-LAN magic packet", Options: []OptionInfo{
			{Key: "mac", About: "MAC address of the node's NIC", Required: true},
			{Key: "broadcast", About: "broadcast address, if not the local one"},
			{Key: "timeout_sec", About: "seconds to wait before the next method (300)"},
		}},
		{Name: "jetkvm", About: "wake-on-LAN sent by a JetKVM", Options: []OptionInfo{
			{Key: "device", About: "the JetKVM device entry", Required: true},
			{Key: "mac", About: "MAC address of the node's NIC", Required: true},
			{Key: "timeout_sec", About: "seconds to wait before the next method (300)"},
		}},
		{Name: "sparkplug", About: "power button pressed by a Sparkplug", Options: []OptionInfo{
			{Key: "device", About: "the Sparkplug device entry", Required: true},
			{Key: "timeout_sec", About: "seconds to wait before the next method (300)"},
		}},
		{Name: "smartplug", About: "cut and restore AC at a smart plug, for a node that powers on when AC returns", Options: []OptionInfo{
			{Key: "device", About: "the tasmota or shelly device entry", Required: true},
			{Key: "off_sec", About: "seconds the plug stays off (10)"},
			{Key: "idle_watts", About: "a metering plug is not cut while drawing more than this (15)"},
			{Key: "timeout_sec", About: "seconds to wait before the next method (300)"},
		}},
		{Name: "redfish", About: "power on through the server's management controller", Options: []OptionInfo{
			{Key: "device", About: "the redfish device entry", Required: true},
			{Key: "timeout_sec", About: "seconds to wait before the next method (300)"},
		}},
		{Name: "ansible", About: "escape hatch: run a playbook", Options: []OptionInfo{
			{Key: "playbook", About: "path of the playbook", Required: true},
			{Key: "inventory", About: "inventory file or host list"},
			{Key: "limit", About: "hosts to limit the run to (the node's name)"},
			{Key: "extra_vars", About: "variables for the playbook, as a map"},
		}},
	},
	"sense": {
		{Name: "nut", About: "a UPS read through a NUT server", Options: []OptionInfo{
			{Key: "ups", About: "name@host or name@host:port", Required: true},
			{Key: "username", About: "NUT user, needed to cut the outlets"},
			{Key: "password", About: "NUT password; use env://NAME", Secret: true},
			{Key: "poll_sec", About: "seconds between polls (5)"},
			{Key: "low_window_sec", About: "seconds on battery before low-battery is believed (60)"},
			{Key: "cut_command", About: "command that cuts the outlets (shutdown.return)"},
		}},
		{Name: "mqtt", About: "a battery monitor publishing JSON to MQTT", Options: []OptionInfo{
			{Key: "broker", About: "mqtt://host:1883 or tls://host:8883", Required: true},
			{Key: "topic", About: "topic carrying the JSON state", Required: true},
			{Key: "on_battery", About: "rule true while on battery, e.g. battery.current_amps<-0.5"},
			{Key: "online", About: "rule true while mains is present"},
			{Key: "critical", About: "rule true when the battery is nearly empty"},
			{Key: "availability_topic", About: "topic carrying the monitor's last will"},
			{Key: "offline_payload", About: "payload that means offline (offline)"},
			{Key: "username", About: "broker user"},
			{Key: "password", About: "broker password; use env://NAME", Secret: true},
		}},
		{Name: "timer", About: "no sensor: follow another group and count down a measured runtime", Options: []OptionInfo{
			{Key: "follows", About: "the power group whose mains state is copied", Required: true},
			{Key: "runtime_min", About: "minutes this battery was measured to last", Required: true},
			{Key: "margin_min", About: "minutes kept in hand (2)"},
		}},
	},
	"device": {
		{Name: "jetkvm", About: "JetKVM", Options: []OptionInfo{
			{Key: "address", About: "address of the KVM", Required: true},
			{Key: "password", About: "local password; use env://NAME", Secret: true},
		}},
		{Name: "sparkplug", About: "Sparkplug power-button controller", Options: []OptionInfo{
			{Key: "address", About: "address of the Sparkplug", Required: true},
		}},
		{Name: "tasmota", About: "Tasmota smart plug", Options: []OptionInfo{
			{Key: "address", About: "address of the plug", Required: true},
			{Key: "metering", About: "true if the plug measures power"},
			{Key: "username", About: "web user, if the plug has one"},
			{Key: "password", About: "web password; use env://NAME", Secret: true},
		}},
		{Name: "shelly", About: "Shelly smart plug or relay (Gen2 and later)", Options: []OptionInfo{
			{Key: "address", About: "address of the plug", Required: true},
			{Key: "metering", About: "true if the plug measures power"},
			{Key: "switch", About: "switch id (0)"},
		}},
		{Name: "redfish", About: "a server's management controller (iDRAC, iLO, OpenBMC)", Options: []OptionInfo{
			{Key: "address", About: "address of the controller", Required: true},
			{Key: "username", About: "controller user", Required: true},
			{Key: "password", About: "controller password; use env://NAME", Required: true, Secret: true},
			{Key: "system", About: "path of the system, if the controller has several"},
			{Key: "insecure_tls", About: "true to accept a self-signed certificate"},
		}},
		{Name: "ping", About: "something the sequence only checks is reachable", Options: []OptionInfo{
			{Key: "address", About: "address to check", Required: true},
			{Key: "role", About: "what it is, e.g. network"},
		}},
	},
	"notify": {
		{Name: "slack", About: "Slack incoming webhook", Options: []OptionInfo{
			{Key: "webhook", About: "webhook URL; use env://NAME", Required: true, Secret: true},
		}},
		{Name: "alertmanager", About: "silence alerts during a shutdown", Options: []OptionInfo{
			{Key: "url", About: "Alertmanager address", Required: true},
			{Key: "matchers", About: "label matchers of the silence"},
			{Key: "duration_min", About: "how long the silence lasts"},
		}},
		{Name: "healthchecks", About: "ping a healthchecks.io check", Options: []OptionInfo{
			{Key: "url", About: "ping URL; use env://NAME", Required: true, Secret: true},
		}},
	},
}
