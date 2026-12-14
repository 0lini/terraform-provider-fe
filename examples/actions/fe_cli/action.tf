# Run with: terraform apply -invoke=action.fe_cli.inspect
action "fe_cli" "inspect" {
  config {
    commands            = <<-EOT
      show sys-info
    EOT
    continue_on_failure = false
  }
}