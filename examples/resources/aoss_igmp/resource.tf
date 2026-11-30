resource "aoss_igmp" "this" {
  filter_unknown_multicast = true
  vlans                    = [aoss_vlan.media.vlan_id]
}
