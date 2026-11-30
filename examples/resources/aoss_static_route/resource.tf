resource "aoss_static_route" "default" {
  destination = "0.0.0.0/0"
  next_hop    = "172.16.34.1"
}

resource "aoss_static_route" "bogons" {
  destination = "192.0.2.0/24"
  next_hop    = "blackhole"
}
