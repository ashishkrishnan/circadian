# circadian

**Graceful shutdown and ordered restore for your homelab when the power goes.**

Circadian watches your UPS (or any power signal), shuts your machines down in
the order you define when the battery runs low, and brings them back in
dependency order when mains returns. It runs as one static binary on a
Raspberry Pi or any small Linux box that stays powered through the outage,
and it comes with a web UI to discover what is on your network, drag the
sequence into shape, run drills, and watch power, energy and cost.

> Status: **planning**. Nothing runs yet.

## What it will do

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
- **Lite edition** for tiny hardware: a UI-less build for Pi Zero and
  OpenWrt, and an ESP32 firmware that runs a frozen sequence.

## Quickstart (target experience)

```sh
docker compose up -d          # on the box that stays powered
open http://<that-box>:8790   # create the admin, or sign in with your SSO
# Discover → accept the hosts, UPSes, KVMs and plugs it found
# Drag the shutdown and restore order → Drill one node → done
```

CLI users: `circadian init` writes a starter `circadian.yml`, `circadian plan`
shows what a run would do, `circadian drill --only <node>` proves it.

## Why the name

A circadian rhythm is the cycle of sleeping and waking. Everything goes to sleep in order, and then
it comes back. That is the whole job.

## License

Apache-2.0. See [LICENSE](LICENSE).
