# A read-only monitoring group. Assign local users to it on the switch:
#   aaa authentication local-user "monitor" group "readonly" password sha256
resource "aoss_authorization_group" "readonly" {
  name = "readonly"
  rules = [
    { command = "no page" },
    { command = "show interface" },
    { command = "show version" },
    { command = "^config.*", action = "deny", log = true },
  ]
}
