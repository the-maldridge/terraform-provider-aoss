# Enforce the local authorization groups. Create the groups first, so
# their users are never left without rules.
resource "aoss_command_authorization" "this" {
  method = "local"

  depends_on = [aoss_authorization_group.readonly]
}
