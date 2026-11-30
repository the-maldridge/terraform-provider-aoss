# Disable clear-text management. Attributes left unset are not managed.
resource "aoss_management_services" "this" {
  telnet_server            = false
  web_management_plaintext = false
  web_management_ssl       = true
  tftp_server              = false
}
