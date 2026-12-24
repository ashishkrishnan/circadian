<img src="web/static/icon.svg" width="88" alt="">

# circadian

**Graceful shutdown and ordered restore for your homelab when the power goes.**

Circadian watches your UPS (or any power signal), shuts your machines down in
the order you define when the battery runs low, and brings them back in
dependency order when mains returns. It runs as one static binary on a
Raspberry Pi or any small Linux box that stays powered through the outage,
and it comes with a web UI to discover what is on your network, drag the
sequence into shape, run drills, and watch power, energy and cost.

> Status: **early**. The engine, the adapters listed below and the web UI
> work against pretend hardware in the tests. It has not yet been proven on
> a real lab: start with `plan`, then a drill of one node.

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
- **Recipes** make platforms plug and play: Docker on Linux, TrueNAS, then
  Proxmox, Unraid, Synology, Kubernetes, Home Assistant.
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

```sh
go build -o circadian ./cmd/circadian       # on the box that stays powered
cp examples/two-ups-homelab/circadian.yml .   # a starting point; edit it, or use the UI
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

### What is supported today

- **Shutdown**: `sshdocker`, `sshsystemd`, `truenas`, `proxmox`, `redfish`,
  `sparkplug`, `sshcommand` (one command over SSH: Unraid, Synology,
  Windows, BSD), `ansible` (a playbook, as the escape hatch).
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
