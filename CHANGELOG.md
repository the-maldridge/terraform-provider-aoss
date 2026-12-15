# Changelog

## Unreleased

- `serial_device` and `serial_baud` provider options: manage the
  switch over its serial console instead of SSH, for changes that may
  cut off the network path. The provider logs in on the console, runs
  `enable` with `username` and `password` when it lands at operator
  level, and logs out when done. The collector takes
  `AOSS_SERIAL_DEVICE` and `AOSS_SERIAL_BAUD` too.
- Fix: a session kept open for reuse was abandoned when Terraform
  stopped the provider. The provider now logs out on exit, so the
  console is not left logged in.

## v0.1.0 (2026-12-01)

Changes since v0.0.2.

### Upgrading

- The provider is now built on the Terraform Plugin Framework and
  serves plugin protocol 6, which needs Terraform 1.0 or later.
  Attribute names and types are unchanged, so state written by v0.0.x
  works without migration.
- The provider is now a single static binary with no C dependencies.
  It no longer loads a C shared library at runtime, so it works on
  musl-based systems such as Alpine.
- As before, the switch's SSH host key must already be in
  `~/.ssh/known_hosts`. A different file can now be named with the
  `AOSS_KNOWN_HOSTS` environment variable.

### New resources

- `aoss_authorization_group`: a local command-authorization group, an
  ordered list of permit/deny rules.
- `aoss_command_authorization`: enforces local command authorization.
  It refuses to enable enforcement while the provider's own login user
  is a local user, so it cannot lock itself out.
- `aoss_dhcp_snooping`: DHCP snooping, the VLANs it inspects, and the
  trusted ports and trunks.
- `aoss_igmp`: IGMP per VLAN and filtering of unknown multicast.
- `aoss_management_services`: the telnet server, plain-HTTP and HTTPS
  web management, and the TFTP server.
- `aoss_snmp_community`: SNMPv1/v2c communities.
- `aoss_spanning_tree`: whether spanning tree runs, and the bridge
  priority.
- `aoss_spanning_tree_port`: the spanning-tree priority of one port or
  trunk.
- `aoss_static_route`: IPv4 static routes.
- `aoss_system_settings`: switch-wide settings such as third-party
  transceivers and DHCP auto-update.

### New provider settings

- `save_config` (`AOSS_SAVE_CONFIG`) saves the running config to the
  startup config (`write memory`) once Terraform's changes are done, so
  they survive a reboot. It is off by default. With it on, a change
  that locks you out is saved too, so leave it off until command
  authorization is known to work.
- `session_idle_timeout` (`AOSS_SESSION_IDLE_TIMEOUT`, default `5s`)
  sets how long the SSH session stays open between operations.

### Faster runs

- Back-to-back operations share one SSH login instead of logging in
  for each one.
- A plan fetches `show running-config` once for all resources instead
  of once per resource.

### Fixes

- VLAN trunk members written as `trk1` no longer show a change on
  every plan because the switch reports them as `Trk1`.
- Member sets that name the same member twice (`["trk1", "Trk1"]`) are
  rejected.
- Destroying an `aoss_vlan` for VLAN 1 no longer fails: the default
  VLAN is left on the switch, removed from state, and a warning
  explains why. Creating one for VLAN 1 starts from its real
  membership.
- Setting an `aoss_interface` name to empty clears it instead of being
  rejected by the switch.
- Long running-config lines are no longer split at 80 columns, which
  made settings such as authorization rules read as missing. The
  provider sets the terminal width when it logs in.
- A running-config line the provider only half recognizes now fails
  the read and quotes the line, instead of being skipped and the
  setting read as absent.
- A rejected authorization rule now fails, instead of reading as
  success.
- The provider now logs out properly. The switch's question about
  unsaved changes is answered "no", so logging out never saves.
