<div align="center">

<img src="web/static/icon.svg" width="160" alt="circadian">

# circadian

**Graceful shutdown and ordered restore for your homelab when the power goes.**

[What it does](#what-it-does) • [Quickstart](#quickstart) • [Where it runs](#where-it-runs) • [The agent](#the-agent-optional) • [Power figures](#power-figures) • [Supported](#what-is-supported-today) • [Why the name](#why-the-name)

[![CI](https://github.com/ashishkrishnan/circadian/actions/workflows/ci.yml/badge.svg)](https://github.com/ashishkrishnan/circadian/actions/workflows/ci.yml)
[![license](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](LICENSE)

</div>

Circadian watches your UPS (or any power signal), shuts your machines down in
the order you define when the battery runs low, and brings them back in
dependency order when mains returns. It is one static binary that runs on
a machine you already have, one of the nodes it manages included, and it
comes with a web UI to discover what is on your network, drag the
sequence into shape, run drills, and watch power, energy and cost.

<p align="center">
<img src="docs/screenshots/overview.png" width="49%" alt="The overview while a shutdown runs: tiers going down in order, both power groups on battery">
<img src="docs/screenshots/map.png" width="49%" alt="The configuration map: mains, power groups and nodes as a tree, with one node open for editing">
</p>

> Status: **early**. The engine, the adapters listed below, the agent and
> the web UI work against pretend hardware in the tests. It has not yet
> been proven on a real lab: start with `plan`, then a drill of one node.

## What it does

```
mains fails    → grace timer → shut down in order: apps, then core, then storage → cut the UPS outlets
mains returns  → machines boot → restore in dependency order: storage, core, apps → notify
```

- **One file.** `circadian.yml` holds the whole sequence; the UI edits it.
- **Adapters for everything.** SSH, NAS and hypervisor APIs, Wake-on-LAN, KVMs, smart plugs, NUT, MQTT.
- **No extra hardware.** No agent or dedicated box needed.
- **Safe by default.** Plan first, drill one node, resume after a crash.

## Quickstart

To look around with no hardware at all, `./circadian demo` runs the real
web UI against a simulated lab and UPS; type `unplug` and `plug` in its
terminal.

```sh
go build -o circadian ./cmd/circadian
./circadian init 192.0.2.0/24              # a starting file from a scan of your network; edit it, or use the UI
./circadian validate                       # check the file
./circadian facts                          # what the UPSes and nodes say about themselves
./circadian plan shutdown                  # what a run would do, without doing it
./circadian drill -only <node>             # prove it on one node; never cuts outlets
./circadian serve                          # web UI on :8790, and the power watch
```

The first visit to the web UI creates the admin account.

| command | what it does |
|---|---|
| `init [network]` | write a starting `circadian.yml`; with a network, fill it from a scan |
| `validate` | check `circadian.yml` |
| `plan shutdown\|restore\|drill` | print a run without acting |
| `drill`, `shutdown -reason …`, `restore` | run a sequence; `-only a,b` limits it |
| `resume` | continue a run cut short by a crash, or `-abandon` it |
| `sense` | watch the power groups and run the sequences by themselves, without the UI |
| `serve` | `sense` plus the web UI and API; see `serve -h` for SSO, proxy and TLS options |
| `facts` | UPS driver, status and outlet-cut support; node state, MAC and wake-on-LAN |
| `discover <network>` | scan a network and say what could be added |
| `demo` | a simulated lab and UPS behind the real web UI |
| `agent`, `adopt <address> <code>` | the optional agent on a node, and adopting it |

### In a container

```sh
docker compose run --rm circadian init -f /data/circadian.yml   # or copy your own into ./data
docker compose up -d                                            # web UI on :8790
```

The compose file uses host networking, which Wake-on-LAN and the network
scan need, and reads secrets from `.env`. A container cannot power off its
host, so `controller.self_halt` only works when the binary runs on the host.

Secrets never go in the file. Write `env://NAME` or `file://path` where a
secret is needed and keep the value on the controller.

## Where it runs

On any Linux machine in the lab, one of the nodes included. With
`controller.self_halt` that machine shuts itself down last and runs the
restore when it boots again. No dedicated box is needed.
[More](docs/CONTROLLER.md)

## The agent (optional)

Nodes need nothing installed. The agent is for nodes where you would rather
not hand out an SSH login: adopt it with a pairing code, and it keeps
Wake-on-LAN armed, sets a wake alarm, and shuts the node down if circadian
goes quiet on battery. [More](docs/AGENT.md)

## Power figures

Watts, energy and cost come from your Prometheus, a metering smart plug, or
figures you type in. They are for display only; shutting down never depends
on them. [More](docs/POWER.md)

### What is supported today

- **Shutdown**: `sshdocker`, `sshsystemd`, `truenas`, `proxmox`, `redfish`,
  `sparkplug`, `sshcommand` (one command over SSH: Unraid, Synology,
  Windows, BSD), `agent` (the optional agent), `ansible` (a playbook, as
  the escape hatch).
- **Wake**: `autopoweron`, `wol`, `jetkvm`, `sparkplug`, `smartplug`
  (Tasmota or Shelly; never cuts a plug that is drawing power), `redfish`,
  `ansible`.
- **Sense**: `nut` (in-tree client), `mqtt` (rules over a JSON state), `timer`.
- **Outlet cut**: through NUT.
- **Ready checks**: TCP, HTTP, container health, TrueNAS pools.
- **Notify**: Slack, Alertmanager silences, healthchecks.
- **Web UI**: local accounts, OpenID Connect, trusted-header proxies, three
  roles, API tokens, audit log, `/metrics`.

Recipes for [Kubernetes](docs/recipes/kubernetes.md) and
[Home Assistant](docs/recipes/home-assistant.md); writing an adapter is in
[docs/ADAPTERS.md](docs/ADAPTERS.md). `go build -tags lite` leaves the web
UI out for tiny hardware.

## Why the name

A circadian rhythm is the cycle of sleeping and waking. Everything goes to sleep in order, and then
it comes back. That is the whole job.

## License

Apache-2.0. See [LICENSE](LICENSE).
