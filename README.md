<div align="center">

<img src="web/static/icon.svg" width="160" alt="circadian">

# circadian

**Graceful shutdown and ordered restore for your homelab when the power goes.**

[What it does](#what-it-does) • [Quickstart](#quickstart) • [Where it runs](#where-it-runs) • [The agent](#the-agent-optional) • [Power figures](#power-figures-from-prometheus) • [Supported](#what-is-supported-today) • [Why the name](#why-the-name)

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
power group "ups-servers" reports ON BATTERY
  └─ grace timer (3 min) ── mains back? cancel
       └─ shutdown sequence
            tier 1  gpu-box, apps-box     (parallel)
            tier 2  core
            tier 3  nas                   (storage last)
            then    tell the UPS to cut its outlets

mains returns → UPS restores outlets → machines with "power on after AC loss" boot
  └─ restore sequence, from dependencies
       nas   → wait: pools online, NFS up
       core  → wait: container platform up
       gpu-box, apps-box → wake (auto-on, Wake-on-LAN, KVM, smart plug, ...) → wait: ready checks
       repair anything that raced storage, clear silences, notify
```

- **The sequence is data.** One file, `circadian.yml`: power groups, nodes,
  devices, dependencies, order. The UI edits the same file.
- **Everything is an adapter.** Shut down over SSH, a NAS API, a hypervisor
  API; wake with Wake-on-LAN, a KVM, a smart plug, a relay on the power
  button; sense power with NUT, MQTT or a timer; notify Slack, Alertmanager,
  a dead-man's switch.
- **No extra hardware needed.** No agent on the nodes, no dedicated box,
  no microcontroller. Each of those is an option, described under
  [Where it runs](#where-it-runs) and [The agent](#the-agent-optional).
- **Recipes** for common platforms are in [docs/recipes](docs/recipes):
  Kubernetes and k3s, Home Assistant. Docker on Linux, TrueNAS, Proxmox and
  anything with SSH have adapters of their own.
- **Safe by default.** Plan first, drill one node, never cut a UPS during a
  drill, skip what is already in the target state, resume after the
  controller itself loses power.
- **Observability built in.** Live power-group and node state, watts, kWh
  and cost, event timeline, drill history, Prometheus metrics.
- **Login or SSO**, with viewer / operator / admin roles.
- **Lite edition** for tiny hardware: `go build -tags lite` leaves the web
  UI out, for a Pi Zero, an OpenWrt router or FreeBSD. An ESP32 firmware
  that runs a frozen sequence is planned.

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

The first visit to the web UI creates the admin account. From there you can
edit every part of the configuration, scan the network for machines to add,
drag the shutdown order into shape, run drills and watch them live.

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

On any Linux machine in the lab, including one of the nodes. Set
`controller.self_halt` and that machine shuts itself down last, when its
own battery runs low, and runs the restore when it boots again. It has to
power on by itself:

- **"Power on after AC loss" in the BIOS, and a UPS that cuts its
  outlets.** circadian tells the UPS to cut at the end of the shutdown;
  when mains returns the outlets come back and the machine boots.
- **A UPS that cannot cut its outlets.** If mains returns before the
  battery is flat, the machine never sees power drop and stays off. Set
  `controller.wake_every_min`: before halting, circadian sets the hardware
  clock to power the machine on that many minutes later. It boots, looks
  for mains, and restores the lab or halts again. `circadian facts` says
  whether the machine has a clock alarm; whether the board powers on from
  it is only proven by trying.

Choose a host that draws little, sits on the same UPS as the network gear,
holds the UPS data cable, and needs no other node to boot. Do not list that
host as a node; `self_halt` is what shuts it down.

A small box of its own that stays up through the whole outage is sturdier,
because it is there to see mains return. It is an option, not a need.

## The agent (optional)

Nodes need nothing installed: circadian reaches them over SSH or their own
API. The agent is for when you would rather not hand out an SSH login, or
want what only software on the node can do:

- **Adoption with a pairing code.** The agent prints a code when it starts.
  A network scan in the web UI lists the node with an Adopt button; or run
  `circadian adopt <address> <code>`. The token it hands over is kept in a
  file beside the model, never in it, and its certificate is pinned.
- **Wake-on-LAN kept armed.** Set on every start and before every shutdown.
- **A wake alarm.** `wake_after_min` sets the node's hardware clock to
  power it on after the shutdown.
- **A dead man.** With `dead_man_min`, a node that is on battery and has
  not heard from circadian for that long shuts itself down.

```sh
circadian agent        # on the node, as root; see docs/AGENT.md for a systemd unit
```

It is the same binary, Linux only, and it does not report metrics: for
those, see below.

## Power figures from Prometheus

If you already run Prometheus, give `observe.prometheus` its address and
each node a `watts_query`; the Power page then shows measured watts, energy
and cost. Without it, the `watts` typed into a node are used, or the
reading of a metering smart plug. These figures are for display only. The
decision to shut down never depends on Prometheus, which is usually on a
node that goes down during the outage.

The other direction works too: scrape `/metrics` (with an API token, or
`serve -metrics-public`) for `circadian_*` series about power groups, nodes
and runs.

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

## Why the name

A circadian rhythm is the cycle of sleeping and waking. Everything goes to sleep in order, and then
it comes back. That is the whole job.

## License

Apache-2.0. See [LICENSE](LICENSE).
