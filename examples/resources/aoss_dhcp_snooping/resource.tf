resource "aoss_dhcp_snooping" "this" {
  enabled = true
  vlans   = [10, 15, 25, 30]

  # Every port or trunk facing a legitimate DHCP server must be trusted,
  # or its replies are dropped once snooping is enabled.
  trusted_ports = ["Trk1"]
}
