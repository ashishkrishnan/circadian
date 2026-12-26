# Where circadian runs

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
