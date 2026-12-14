# Run with: terraform apply -invoke=action.fe_http_req.inspect
action "fe_http_req" "inspect" {
  config {
    method = "POST"
    path   = "/v0/operation/system/cli?continue_on_failure=false"
    body   = jsonencode(["show sys-info"])
  }
}