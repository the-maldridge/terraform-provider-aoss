# Prefer the uplink trunks as root ports.
resource "aoss_spanning_tree_port" "uplink" {
  for_each = toset(["Trk1", "Trk2"])

  port     = each.key
  priority = 4
}
