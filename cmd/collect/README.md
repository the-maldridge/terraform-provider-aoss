# Fixture collector (`cmd/collect`)

Records a session with a live AOS-S switch, for the replay tests and for
writing parsers and TextFSM templates:

- `session.transcript` - every byte in both directions, as a bowden
  transcript. This is what the replay tests run against. Each section
  of the run is marked with an `N` event. The password never appears:
  SSH authenticates before the shell starts, and on the console it is
  written as a secret.
- `prompts.log` - the prompt seen in each mode
- `errors.log` - the switch's response to deliberately bad commands, in
  privileged exec and configuration mode (the source of the platform's
  failure strings)
- `show_version.txt` - firmware and version of the switch
- `running_config.cfg` - `show running-config`
- `shows/*.txt` - one file per `show` command (vlan, interfaces, lldp,
  arp, route, ...)
- `summary.txt` - run status and file listing

The run is `client.Collect`, the same code `TestFixtureReplay` replays,
so a new recording replays without test changes. The session is opened
exactly as the provider opens it: the login legend is dismissed, then
`no page` and `terminal width 1920` are sent.

## Prerequisites

- SSH access to the switch with a user that can enter configuration mode
  and run `write memory`.
- The switch's host key in `~/.ssh/known_hosts` (or `AOSS_KNOWN_HOSTS`):
  `ssh-keyscan -p <port> <host> >> ~/.ssh/known_hosts`.

## Expected starting configuration

**Recommended: an isolated lab switch in a fully configured "loaded" state.**
Rationale per option:

- **Factory-blank switch: not recommended.** Blank switches produce empty or
  header-only `show` output for most features (no VLANs beyond 1, no LACP,
  no IP interfaces, no LLDP neighbors, no ARP). Empty-state fixtures are
  valuable for parser edge cases, but a blank box gives you *only* empty
  state, which is the worse starting point. Run the collector on a blank
  box *second*, after the loaded run, to collect empty-state deltas.
- **Production switch: avoid.** The collector deliberately sends malformed
  commands (harmless, but logged) and re-runs `write memory`. It changes
  nothing, but it needs a maintenance window's worth of trust and a user
  with config privileges.
- **Isolated lab switch, loaded: recommended.** Before running, configure a
  realistic sample so every `show` has rows to parse:
  - hostname set to something recognizable (it appears in every prompt)
  - 2-3 VLANs with names (one access, one trunk-capable)
  - at least one interface in each state: default, VLAN access, trunk,
    shutdown, and one with a description
  - one IP interface (management) and a default route, so `show ip route`
    and `show ip interface` are non-empty
  - LLDP enabled, with a second LLDP-speaking device cabled in if possible
  - one static ARP entry or a host pinged recently
  - one LACP/802.3ad bundle if the chassis supports it (optional but
    valuable)
  - `show running-config` should be at least a few screens long so paging
    behavior is exercised and captured

If the lab switch is already in "something in between" state, that is
acceptable - just make sure the features above are present, and note the
gaps when you commit the fixture. Empty-state
fixtures for missing features can come from the separate blank-box run.

## Usage

```sh
export AOSS_HOST=10.0.0.10
export AOSS_USERNAME=admin
export AOSS_PASSWORD=secret
export AOSS_OUT=/tmp/aoss_capture   # required; outside the repository

# optional
export AOSS_PORT=22
export AOSS_INTERFACE=1        # interface to visit (default 1, always present)
export AOSS_VLAN=1             # VLAN to visit (default 1, always present)
export AOSS_TRANSPORT=ssh      # "ssh" (default), "exec" or "serial", see below
export AOSS_KNOWN_HOSTS=...    # default ~/.ssh/known_hosts

go run ./cmd/collect
```

Write to a directory outside the repository, review the output, then
copy it into `fixtures/`. After the run, keep one directory per AOS-S
firmware version:

```
fixtures/
  aoss_4.4.0.12/   # one directory per firmware version tested
  aoss_5.0.0.3/
```

Firmware drift in headers, column layout, and default-value display is
exactly what the platform and templates must absorb, so per-version
directories are the unit of comparison.

### Transport

- `ssh` (default) - the built-in SSH client, the path the provider
  takes. It checks the host key against known_hosts and authenticates
  with the password at the protocol layer.
- `exec` - runs the local `ssh` binary, so it uses your `~/.ssh/config`
  (jump hosts, ciphers, keys). The password is passed through
  `SSH_ASKPASS`: the collector binary answers ssh's prompt itself.
- `serial` - the switch's serial console. Set the port (and the speed,
  if not 9600) in place of `AOSS_HOST`; setting `AOSS_SERIAL_DEVICE`
  implies this transport:

  ```sh
  export AOSS_SERIAL_DEVICE=/dev/serial/by-id/usb-FTDI_...-if00-port0
  export AOSS_SERIAL_BAUD=9600
  ```

  The login is typed in the session: the username appears in the
  transcript (and its `@username` header, which the replay needs);
  the password is written as a secret and does not. The console
  prints a few characters per read, so a transcript's output is split
  across many events: scrub it by decoding and re-encoding it, not
  with `sed`.

## Troubleshooting

`session.transcript` is written as the session runs, so after a failure
its last `R` events show what the switch sent last. If the login itself
fails, the error says whether it was the connection, the host key or
authentication. After the password, AOS-S shows a restricted-rights
legend ending in `Press any key to continue`; the session answers it,
and a switch that skips it is handled too.

A section that fails is listed in `summary.txt` and the run continues
with the next, unless the session itself failed.

## Safety

- The collector sends deliberately invalid commands (`show badcommand123`,
  `vlan 5 name <64 x's>`, `interface bogus0/0`). These are no-ops that the
  switch rejects; confirm on a production-like device that this is
  acceptable (audit logging) before running there.
- It enters config mode and visits `vlan <N>` and `interface <I>` submodes
  without issuing any configuration commands, then exits with `end` and
  runs `write memory` once at the end. That saves the whole running config
  to startup, including any unsaved changes already on the switch. It does
  not add, remove, or modify configuration.
- If `AOSS_VLAN` is overridden to an ID that does not exist, `vlan <N>`
  in config mode may create the VLAN object. The default (1) always exists
  and keeps the run a strict no-op.
- Each section is isolated: a failing section is listed in
  `summary.txt` and the run continues, so partial output is useful.
