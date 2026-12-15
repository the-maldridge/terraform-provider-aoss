# Terraform Provider for HP AOS-S Switches

This provider allows for idempotent configuration of switches running
the HP AOS-S operating system.  Switches in this line include the
popular (and cheap) HP2350 series gigabit Ethernet switches.

This switch works by initiating an SSH connection towards the switch
and remotely driving the config interface.  Technically AOS-S has an
API, but when I tried to get the documentation for this from HP's
Networking Support site I encountered broken auth walls, expired
certs, and broken HSTS pins (in that order).  I then saw a number of
reports on the forums that the API regularly gets broken by point
releases and has poor feature coverage.  Given those limitations,
driving the CLI seemed like the better approach, and would let me use
this provider as a proving ground before writing more complex
providers that use this same kind of "drive the CLI" workflow.

The provider drives the switch with bowden, a pure Go library for
driving device CLIs, so it builds as a single static binary with no C
dependencies.

> [!NOTE]
>
> This provider was developed with extensive use of a local LLM
> cluster running Qwen3.8.  I started with an entire design for how
> this needed to fit together and then farmed out the shockingly
> tedious tasks of Terraform's type-system-in-a-type-system to a tool
> rather than my already headache saturated meat brain.

## Requirements

- [Terraform](https://developer.hashicorp.com/terraform) >= 1.0
- Go >= 1.26 (for development).

## Provider configuration

```hcl
provider "aoss" {
  host     = var.switch_host
  username = var.switch_user
  password = var.switch_pass
}
```

The connection values may also be supplied via the `AOSS_HOST`,
`AOSS_USERNAME`, and `AOSS_PASSWORD` environment variables.

The switch's SSH host key must already be trusted: it is checked
against `~/.ssh/known_hosts`, or the file named by `AOSS_KNOWN_HOSTS`.
`ssh-keyscan <host> >> ~/.ssh/known_hosts` adds it.

To manage the switch over its serial console instead, set
`serial_device` in place of `host`:

```hcl
provider "aoss" {
  serial_device = "/dev/serial/by-id/usb-FTDI_FT232R_USB_UART_XXXXXXXX-if00-port0"
  username      = var.switch_user
  password      = var.switch_pass
}
```

The console runs at 9600 8N1 unless `serial_baud` says otherwise.
`AOSS_SERIAL_DEVICE` and `AOSS_SERIAL_BAUD` set the same from the
environment. The provider logs in on the console, runs `enable` with
`username` and `password` when the console lands at operator level,
and logs out when it is done. It takes the port for itself while it
runs, so close any terminal program attached to it first. At 9600
baud it is much slower than SSH (the `aoss_interfaces` data source
reads each port separately, about two seconds a port), so expect a
plan to take a minute or more.

`session_idle_timeout` (or `AOSS_SESSION_IDLE_TIMEOUT`) sets how long
the session stays open between operations so they can share one
login, as a duration such as `"5s"` (the default) or `"1m"`. `"0s"`
logs in and out for every operation.

`save_config = true` (or `AOSS_SAVE_CONFIG=true`) saves the running
config to the startup config (`write memory`) once Terraform's changes
are done, so they survive a reboot. The save runs when a change
finishes and no other operation is waiting for the switch, so a batch
of changes is saved once; a configuration with dependencies may save
once per step. It saves the whole running config, including changes
made outside Terraform. A failed save fails the operation that ran it,
and the next apply retries. By default changes are made to the running
config only.

To see the provider reuse sessions and cached `show` output, run with
`TF_LOG=DEBUG` and look for `aoss:` lines. Terraform writes logs to
stderr, so redirect it when filtering:
`TF_LOG=DEBUG terraform plan 2>&1 | grep 'aoss:'`.

## Resources

### `aoss_authorization_group`

Manages a local command-authorization group (`aaa authorization
group`): an ordered list of rules, each a regular expression matched
against the command line with `permit` (default) or `deny` and an
optional `log`. The first rule is sequence number 1. Rules take effect
only while command authorization is enabled; check `show authorization`.

Local users and passwords are not managed. The switch refuses to move
an existing user to another group without recreating it (and losing
its password), so assign users on the switch. The users assigned to a
group are exported as the read-only `users` attribute, and destroying a
group that still has users fails. The switch cannot overwrite a
sequence number, so inserting or removing a rule removes and re-adds
every rule after it; appending sends one line. A group that already
exists with identical rules is adopted without changes.

```hcl
resource "aoss_authorization_group" "readonly" {
  name = "readonly"
  rules = [
    { command = "show version" },
    { command = "^config.*", action = "deny", log = true },
  ]
}
```

### `aoss_command_authorization`

Enforces local command authorization (`aaa authorization commands
local`), limiting local users to the rules of their
`aoss_authorization_group`. Declare it once per switch. Enforcement
applies immediately, including in sessions already open, so the
provider refuses to enable it while its own login user is a local user;
log in as an account that is not, such as manager. `method = "none"` or
destroying the resource turns enforcement off. RADIUS and TACACS+
methods are not supported.

Unless `save_config` is set, the provider never runs `write memory`,
so if a change locks you out, reloading the switch restores the saved
startup configuration. With `save_config`, a lockout is saved too:
leave it off until enforcement is known to work.

```hcl
resource "aoss_command_authorization" "this" {
  depends_on = [aoss_authorization_group.readonly]
}
```

### `aoss_dhcp_snooping`

Manages DHCP snooping: whether it is enabled (`dhcp-snooping`), the
VLANs it inspects (`dhcp-snooping vlan`), and the ports and trunks
trusted to carry DHCP server replies (`dhcp-snooping trust` in their
`interface` blocks, including `interface Trk<N>`). Declare it once per
switch. Once snooping is enabled, DHCP replies on untrusted ports are
dropped, so trust every port or trunk facing a legitimate DHCP server.
Trust and VLANs are set before snooping is enabled and snooping is
disabled before they are removed. Destroying the resource disables
snooping and removes its VLANs and trust.

```hcl
resource "aoss_dhcp_snooping" "this" {
  vlans         = [10, 15, 25, 30]
  trusted_ports = ["Trk1"]
}
```

### `aoss_hostname`

Sets the switch hostname (`hostname <name>` in configuration mode).

```hcl
resource "aoss_hostname" "this" {
  hostname = "core0"
}
```

### `aoss_igmp`

Manages IGMP: the VLANs with IGMP enabled (`ip igmp`) and whether
multicast for unjoined groups is filtered (`igmp filter-unknown-mcast`,
default off). Declare it once per switch. Every VLAN must already
exist, because configuring IGMP on a missing VLAN would create it; the
apply is refused otherwise, so reference `aoss_vlan` resources to get
the ordering right. The filter is turned on after IGMP is enabled on
VLANs and off before it is removed. Per-VLAN sub-settings (querier,
static groups, per-port forward/blocked/fastleave) are not managed.
Destroying the resource turns the filter off and IGMP off on every
VLAN.

```hcl
resource "aoss_igmp" "this" {
  filter_unknown_multicast = true
  vlans                    = [aoss_vlan.media.vlan_id]
}
```

### `aoss_interface`

Manages a single physical port's `interface <n>` configuration block.
`interface` is the port number (1-255). `name` is the port name to assign
(empty for the default); `shutdown` (default `false`) administratively
shuts the port down. Removing the resource clears the port's name and
shutdown, leaving the port at its defaults.

```hcl
resource "aoss_interface" "uplink" {
  interface = 24
  name      = "OPTIMUX-TIE"
  shutdown  = false
}
```

### `aoss_management_services`

Enables or disables the switch's management-plane services: the telnet
server, plain-HTTP and HTTPS web management, and the TFTP server.
Declare it once per switch. Only the attributes you set are managed;
the rest are read from the switch. Destroying it leaves the services as
they are, so it never re-enables telnet behind your back. After each
change the running config is read back and the apply fails if the
switch did not end up as requested.

```hcl
resource "aoss_management_services" "this" {
  telnet_server            = false
  web_management_plaintext = false
  web_management_ssl       = true
  tftp_server              = false
}
```

### `aoss_management_vlan`

Sets the management VLAN (`management-vlan <id>` in configuration mode).
`vlan_id` must be between 1 and 4094.

```hcl
resource "aoss_management_vlan" "this" {
  vlan_id = 30
}
```

### `aoss_primary_vlan`

Sets the primary VLAN (`primary-vlan <id>` in configuration mode).
`vlan_id` must be between 1 and 4094.

```hcl
resource "aoss_primary_vlan" "this" {
  vlan_id = 1
}
```

### `aoss_snmp_community`

Manages an SNMPv1/v2c community (`snmp-server community`). `access` is
`operator` (default) or `manager`; `restricted` (default `true`) limits
the community to the switch's own MIB view. The community string is
marked sensitive, kept out of the resource id and redacted from error
messages, but it is still stored in Terraform state. Import with the
community string as the id.

```hcl
resource "aoss_snmp_community" "monitoring" {
  community = var.snmp_community
}
```

### `aoss_spanning_tree`

Manages spanning tree switch-wide: whether it runs (`spanning-tree`,
default on) and the bridge priority (`spanning-tree priority`, 0-15,
default 8; the switch multiplies it by 4096). Declare it once per
switch. Only the default MSTP mode is supported: changing the mode
prompts and resets the SSH session, so a switch in another mode is
refused. Enabling spanning tree makes ports re-converge, which can
briefly interrupt traffic. The priority is set before spanning tree
starts. Destroying the resource turns spanning tree off and restores
the default priority. Per-port priorities stay with
`aoss_spanning_tree_port`.

```hcl
resource "aoss_spanning_tree" "this" {
  priority = 8
}
```

### `aoss_spanning_tree_port`

Sets the spanning-tree port priority of one port or trunk
(`spanning-tree <port> priority <n>`, 0-15, default 8; the switch
multiplies it by 16). Destroying the resource restores the default. It
takes effect only while spanning tree is running; enable it with
`aoss_spanning_tree`. If the port or trunk disappears
from the switch the resource drops out of state. Import with the port
number or trunk name as the id.

```hcl
resource "aoss_spanning_tree_port" "uplink" {
  port     = "Trk1"
  priority = 4
}
```

### `aoss_static_route`

Manages one IPv4 static route (`ip route <network> <mask> <next-hop>`).
`destination` is a CIDR network with no host bits set; `next_hop` is a
gateway address, `blackhole` or `reject`. A destination may have
several routes with different next hops. Changing either attribute
replaces the route. Import with `<destination>,<next-hop>`.

```hcl
resource "aoss_static_route" "default" {
  destination = "0.0.0.0/0"
  next_hop    = "172.16.34.1"
}
```

### `aoss_system_settings`

Manages switch-wide settings: third-party transceivers
(`allow-unsupported-transceiver`), DHCP auto-update of the config file
and firmware image (`dhcp config-file-update`, `dhcp image-file-update`)
and HPE Activate (`activate software-update`, `activate provision`).
Declare it once per switch. Only the attributes you set are managed,
and destroying the resource leaves the settings as they are.

Unsupported transceivers are only ever turned on, using the `confirm`
form to skip the warranty prompt. Turning them off takes third-party
optics down until they are reseated or the switch is power cycled, so
the provider refuses it; do it on the console if you mean it. Modules
already inserted stay down after turning it on until they are
reseated.

```hcl
resource "aoss_system_settings" "this" {
  allow_unsupported_transceivers = true
  dhcp_config_file_update        = false
  dhcp_image_file_update         = false
  activate_software_update       = false
  activate_provision             = false
}
```

### `aoss_trunk`

Creates a trunk circuit (`trunk <ports> <name> <mode>` in the root
configuration context). `ports` is a set of port numbers (1-255);
consecutive ports are collapsed into ranges in the emitted line. `name`
must be of the form `trk<N>` and `mode` must be `trunk` or `lacp`
(default `lacp`).

```hcl
resource "aoss_trunk" "uplink" {
  ports = [9, 10]
  name  = "trk1"
  mode  = "lacp"
}
```

### `aoss_vlan`

Manages a VLAN and its member ports and trunk circuits. `tagged` and
`untagged` are sets of member references, each either a port number or a
trunk circuit name of the form `Trk<N>` (the `trk` prefix is matched
case-insensitively; state is stored in the canonical `Trk<N>` spelling).
`dhcp` (default `false`) controls whether the VLAN interface obtains its IP
address via DHCP.

```hcl
resource "aoss_vlan" "lan" {
  vlan_id  = 10
  name     = "LAN"
  untagged = [for i in range(1, 24) : tostring(i)]
  tagged   = ["24", "25", "26", "27", "28", "Trk1"]
}
```

## Data sources

### `aoss_version`

Reads the software version reported by the switch.

```hcl
data "aoss_version" "this" {}
```

### `aoss_interfaces`

Returns the list of all interfaces on the switch: every physical port and
every trunk circuit. Each entry has:

- `name` - the configured port name (empty string when a port has no
  configured name), or the trunk name (`trk<N>`) for logical interfaces.
- `number` - the port number for physical interfaces; `0` for logical (trunk)
  interfaces.
- `type` - one of `physical` (standalone port), `trunk-member` (a port
  enslaved to a trunk circuit), or `logical` (a trunk circuit).
- `shutdown` - whether the port is administratively shut down (the inverse
  of the `Port Enabled` state); always `false` for logical interfaces.
- `running` - whether the link is up (the `Link Status`); for logical
  interfaces, `true` when at least one member port is running.

```hcl
data "aoss_interfaces" "this" {}

output "interfaces" {
  value = data.aoss_interfaces.this.interfaces
}
```
