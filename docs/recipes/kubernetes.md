# Kubernetes and k3s

Not yet tried on a real cluster. Use `plan` and a one-node drill first.

A node is drained before it is shut down, so that workloads move or stop
cleanly, and uncordoned when it is back.

## A single-node k3s

Nothing to drain to. Stop the workloads, then power off:

```yaml
nodes:
  k3s:
    address: 192.0.2.30
    power_group: ups-servers
    shutdown:
      adapter: sshcommand
      before:
        - /usr/local/bin/k3s-killall.sh
      command: systemctl poweroff
    wake:
      - {adapter: autopoweron}
    ready:
      - {tcp: 6443}
```

## A cluster

Workers first, in one tier; control plane after them; storage last. Each
worker drains itself:

```yaml
nodes:
  worker-1:
    address: 192.0.2.31
    power_group: ups-servers
    shutdown:
      adapter: sshcommand
      before:
        - kubectl drain worker-1 --ignore-daemonsets --delete-emptydir-data --timeout=120s
      command: systemctl poweroff
      timeout_sec: 300
    wake:
      - {adapter: autopoweron}
    ready:
      - {tcp: 10250}
    depends_on: [control-1]

sequence:
  shutdown:
    order:
      - [worker-1, worker-2]
      - [control-1]
      - [nas]
```

A failed `before` command is recorded as a note and the shutdown goes on:
a drain that times out must not keep the node up while the battery empties.

A drained node comes back cordoned. Uncordon it on boot with a unit on the
node:

```ini
# /etc/systemd/system/uncordon.service
[Unit]
After=k3s-agent.service kubelet.service
[Service]
Type=oneshot
ExecStart=/usr/local/bin/kubectl uncordon %H
Restart=on-failure
RestartSec=15
[Install]
WantedBy=multi-user.target
```

For an etcd control plane of three, keep them in one tier so that quorum is
lost once, at the end, and regained once at the start.
