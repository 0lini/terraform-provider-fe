data "fe_openapi_state" "device" {}

# The OpenAPI version the device serves, for example "0.1.15.9".
output "openapi_application_version" {
  value = data.fe_openapi_state.device.application_version
}
