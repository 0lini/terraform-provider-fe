/* 
SAMPLE USAGE:
TF_VAR_fe_username='your-user' \
TF_VAR_fe_password='your-password' \
TF_VAR_fe_host='https://your-host:9443' \
terraform plan -parallelism=3
*/

# Managing several devices: declare the provider once per device with an alias,
# then select it on each resource or data source with `provider = fe.<alias>`.
/*
provider "fe" {
  alias    = "core2"
  host     = "https://10.0.0.2"
  username = var.fe_username
  password = var.fe_password
}

data "fe_openapi_state" "core2" {
  provider = fe.core2
} 
*/


terraform {
  required_providers {
    fe = {
      source = "extremenetworks/fe"
    }
  }
}

provider "fe" {
  host      = var.fe_host
  base_path = "rest/openapi"
  username  = var.fe_username
  password  = var.fe_password
  insecure  = true # Lab use only.
}

variable "fe_host" {
  type = string
}

variable "fe_username" {
  type = string
}

variable "fe_password" {
  type      = string
  sensitive = true
}

data "fe_openapi_state" "device" {}

output "application_version" {
  value = data.fe_openapi_state.device.application_version
}

output "schema_version" {
  value = data.fe_openapi_state.device.schema_version
}

