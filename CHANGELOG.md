## 1.0.0

FEATURES:

* **New Resource:** `fe_mlag_port`
* **New Data Source:** `fe_mlag_peer_state`
* **New Data Source:** `fe_mlag_ports`
* **New Data Source:** `fe_mlag_ports_state`
* **New Resource:** `fe_isis_global_settings`
* **New Resource:** `fe_spbm_instance`
* **New Data Source:** `fe_isis_global_settings`
* **New Data Source:** `fe_spbm_instance`
* **New Resource:** `fe_spbm_global_settings`
* **New Data Source:** `fe_spbm_global_settings`
* **New Data Source:** `fe_ethernet_eee_states`
* **New Data Source:** `fe_ethernet_interface`
* **New Data Source:** `fe_ethernet_interface_state`
* **New Data Source:** `fe_ethernet_interfaces`
* **New Data Source:** `fe_ethernet_interfaces_state`
* **New Data Source:** `fe_ethernet_link_flap_detection`
* **New Data Source:** `fe_ethernet_link_flap_detection_state`
* **New Data Source:** `fe_ethernet_port_global`
* **New Action:** `fe_ethernet_cable_test`
* **New Action:** `fe_ethernet_interface_speed_set`
* **New Resource:** `fe_ethernet_interface`
* **New Resource:** `fe_ethernet_link_flap_detection`
* **New Resource:** `fe_ethernet_port_global`
* **New Resource:** `fe_autosense`
* **New Resource:** `fe_autosense_port`
* **New Data Source:** `fe_autosense`
* **New Data Source:** `fe_autosense_port`
* **New Data Source:** `fe_autosense_ports`
* **New Data Source:** `fe_autosense_port_states`
* **New Resource:** `fe_lag`
* **New Data Source:** `fe_lag`
* **New Data Source:** `fe_lags`
* **New Data Source:** `fe_lag_state`
* **New Data Source:** `fe_lag_states`
* **New Data Source:** `fe_openapi_state`
* **New Resource:** `fe_vlan`
* **New Data Source:** `fe_vlan`
* **New Data Source:** `fe_vlans`
* **New Data Source:** `fe_vlan_state`
* **New Data Source:** `fe_vlans_state`

ENHANCEMENTS:

* `fe_isis_global_settings`: new settings `virtual_bmac` and `lacp_smlt_sys_id`, in the resource and the data source, so that the resource manages the whole virtual IST (vIST). A switch with a configured `sys_id` does not enable IS-IS with a vIST that has no virtual BMAC. `vist_vlan_id = 0` removes the vIST. System IDs and MAC addresses in upper case are the same values as those that the switch reports in lower case.

BUG FIXES:

* `fe_vlan`: a LAG that is an SMLT can be added to a new VLAN or together with a new I-SID. LAGs are now added after the I-SID binding, and LAGs leave the VLAN before its I-SID changes or the VLAN is deleted, which the switch refuses for an SMLT otherwise.
* `fe_isis_global_settings`: a change of the vIST that the switch refuses no longer leaves the vIST removed or IS-IS disabled. The previous vIST is restored and IS-IS is enabled again, also when the switch does not enable IS-IS with the new vIST. A vIST and settings such as `sys_id` that change in one apply disable IS-IS once.
* `fe_isis_global_settings`: `sys_admin_state = "ON"` no longer requires `peer_sys_id` and `peer_ip_address`. A switch without vIST runs IS-IS.
* `fe_isis_global_settings`: the vIST VLAN is no longer checked at plan time, so the VLAN and the vIST can be created in one apply. It is checked during the apply, before IS-IS is disabled: a VLAN that does not exist, has no IP address, no I-SID or member ports, or a peer address outside its subnets, stops the apply without changing anything.
* `fe_isis_global_settings` and `fe_spbm_instance`: resources of one switch that change in the same apply, such as those of the HOME and the REMOTE area, no longer interfere while IS-IS is disabled for one of them. When the switch does not enable IS-IS in one area, the other areas are still enabled, and the error names each area in which IS-IS stays disabled.
* `fe_isis_global_settings` and `fe_spbm_instance`: settings that the switch only accepts while IS-IS is disabled, such as `sys_id` and `node_nickname`, no longer fail while IS-IS is enabled. IS-IS is disabled for the change and enabled again.

NOTES:

Provider
* Settings `host`, `base_path`, `username`, `password`, `token`, `token_ttl`, `insecure`, `ca_cert`, `timeout`, `retries`, `max_concurrent_requests`, `debug` and `debug_lvl`, each also settable through the matching `FE_*` environment variable. The provider block is validated at plan time.
* Login is lazy, so `terraform validate` and plans that need no device data do not contact the switch. After an HTTP 401 the provider logs in again once.
* `ca_cert` trusts a device certificate signed by a private CA. `insecure = true` turns off certificate checks and shows a warning on every plan and apply.
* `max_concurrent_requests` (default 3) caps the API requests in flight to one device, whatever Terraform's `-parallelism`. Configuration changes are sent one at a time.
* `token_ttl` (60-86400 seconds) sets the lifetime of the token generated at login. When unset, the device default applies.
* `debug = true` asks the device to log debug details for every API request (`debug=true&debugLvl=<n>`), `debug_lvl` (1-2) sets the log verbosity.

Client
* Retries transient failures (HTTP 429/502/503/504, and network errors on reads), never a resource POST. Sends a `User-Agent`, honours proxy variables, requires TLS 1.2+, caps the response size.
* Errors show the device's error message. The password is sent only at login: if the device's answer to the login contains it, that answer is not shown, and a login that fails while reading the answer (a malformed header, a redirect loop) shows no details (only refused connections and TLS failures do; a timeout says so). A login is never redirected (that would send the password again), and once the device has the password, TLS certificate errors show no details. API paths and device messages are shown unchanged, even when part of them matches the password (they were masked before, which corrupted them and showed which characters the password holds).

Docs and release
* Every resource, data source and action has a description and an example; the provider page explains which sensitive data the state holds and how to protect it.
* Every release archive comes with an SPDX SBOM generated by Syft.
