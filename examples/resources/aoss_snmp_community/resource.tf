resource "aoss_snmp_community" "monitoring" {
  community  = var.snmp_community
  access     = "operator"
  restricted = true
}
