# Home Assistant

Not yet tried on a real install. Use `plan` and a one-node drill first.

## Home Assistant OS

Install an SSH add-on ("Terminal & SSH" or "Advanced SSH & Web Terminal")
and give it your public key. Its shell has the `ha` command, which can
shut the host down.

```yaml
nodes:
  home-assistant:
    address: 192.0.2.40
    power_group: ups-network
    shutdown:
      adapter: sshcommand
      command: ha host shutdown
    wake:
      - {adapter: autopoweron}
    ready:
      - {http: "http://192.0.2.40:8123/manifest.json"}
```

A network scan proposes this entry by itself when it sees Home Assistant.

## Home Assistant in a container

It is one container on a Linux host: use `sshdocker` for the host and Home
Assistant stops with the rest.

## If Home Assistant runs your smart plugs

A plug that circadian uses to wake a node must answer by itself. Use the
plug's own address with the `tasmota` or `shelly` device, not a Home
Assistant entity: Home Assistant may be one of the machines that is down.
