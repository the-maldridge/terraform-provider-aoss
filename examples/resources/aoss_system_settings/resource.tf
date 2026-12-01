resource "aoss_system_settings" "this" {
  allow_unsupported_transceivers = true
  dhcp_config_file_update        = false
  dhcp_image_file_update         = false
  activate_software_update       = false
  activate_provision             = false
}
