# The circadian agent

Optional. A node needs no agent: circadian shuts it down over SSH or its
own API. Run the agent on a node when you want to adopt it with a pairing
code instead of an SSH login, or want the node to look after itself:
Wake-on-LAN kept armed, a wake alarm on the hardware clock, and a shutdown
of its own when it is on battery and circadian has gone quiet.

It is the same `circadian` binary. Linux only; it uses `systemctl`,
`ethtool` and `rtcwake` if they are there and says so when they are not.

## Install

Copy the binary to the node and run it as root, as a service:

```ini
# /etc/systemd/system/circadian-agent.service
[Unit]
Description=circadian agent
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/circadian agent
Restart=always

[Install]
WantedBy=multi-user.target
```

```sh
systemctl enable --now circadian-agent
journalctl -u circadian-agent | grep "pairing code"
```

The code changes every time the agent starts, and five wrong guesses lock
pairing until the next start.

## Adopt

In the web UI: Configure, Scan network, then Adopt beside the node, and
type the code. Or from the machine circadian runs on:

```sh
circadian adopt 192.0.2.18 ABCD2345
```

which prints the node entry to paste into `circadian.yml`. Either way the
token is written to `.circadian/agents/` beside the model with mode 0600,
and the model refers to it as `file://…`. Adopting a node again, from
anywhere, ends the earlier adoption.

## Options

On the node's `shutdown`:

| option | meaning |
|---|---|
| `token`, `fingerprint` | filled in by the adoption |
| `port` | the agent's port, if not 8793 |
| `wake_after_min` | set the node's clock to power it on this long after the shutdown |
| `dead_man_min` | on battery and out of contact this long, the node shuts itself down |

The dead man needs `circadian serve` or `circadian sense` running: that is
what tells the agents, every ten seconds, whether their power group is on
battery. An agent that was last told "on mains" never shuts its node down
by itself.

## What it is not

It does not stream metrics, manage containers, or run commands sent to it.
Its whole API is: say what the node is, pair, hear the power state, shut
down. It listens on TLS with a certificate it makes for itself, which the
controller pins at adoption. The pairing code crosses the network once, so
adopt on a network you trust.
