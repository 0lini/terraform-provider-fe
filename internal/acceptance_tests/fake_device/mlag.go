// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package fakedevice

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// The MLAG peer (vIST) and the IS-IS state it depends on. The behaviour and the
// messages were measured on Fabric Engine 9.4.0.0.

const (
	mlagPeersPath = "/v0/configuration/mlag/peers"
	isisPath      = "/v0/configuration/spbm/isis"
	isidPath      = "/v0/configuration/spbm/l2/isid"

	// SysID and VirtualBmac are the IS-IS system ID of the simulated device
	// until one is configured, and the virtual backbone MAC address it chooses
	// for a cluster.
	SysID       = "0cca.2bb0.0084"
	VirtualBmac = "0c:bb:4c:b8:00:85"
)

var mlagPeerFields = map[string]any{
	"peerIpAddress": map[string]any{"ipAddressType": "string", "address": "string"},
	"vistVlanId":    "int", "peerSysId": "string", "virtualBmac": "string", "lacpSmltSysId": "string",
}

// MlagPeerDefaults returns the settings of a device without vIST.
func MlagPeerDefaults() map[string]any {
	return map[string]any{
		"peerIpAddress": map[string]any{"ipAddressType": "IPv4", "address": "0.0.0.0"},
		"vistVlanId":    int64(0), "peerSysId": "0000.0000.0000", "virtualBmac": "00:00:00:00:00:00", "lacpSmltSysId": "00:00:00:00:00:00",
	}
}

// MlagPeer returns the settings of the peer.
func (d *Device) MlagPeer() map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	return deepCopy(d.mlagPeer)
}

// PatchMlagPeer changes the settings of the peer without the device's checks.
func (d *Device) PatchMlagPeer(settings map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	merge(d.mlagPeer, settings)
}

// IsisState returns the administrative state of IS-IS in an area.
func (d *Device) IsisState(area string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.isisAreas[area]
}

// SetManualSysID makes the device one with a configured IS-IS system ID: it
// keeps a configured virtual BMAC, and does not enable IS-IS without one.
func (d *Device) SetManualSysID() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.manualSysID = true
}

// IsisSysID returns the IS-IS system ID of the device.
func (d *Device) IsisSysID() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sysID
}

// SetIsisState changes the administrative state of IS-IS in an area.
func (d *Device) SetIsisState(area, state string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.isisAreas[area] = state
}

// routeMLAG serves the MLAG peer, IS-IS state and VLAN I-SID endpoints and
// reports whether path is one.
func (d *Device) routeMLAG(w http.ResponseWriter, method, path string, body []byte) bool {
	area, isArea := strings.CutPrefix(path, isisPath+"/areas/")
	switch {
	case path == mlagPeersPath && method == http.MethodGet:
		peer := deepCopy(d.mlagPeer)
		peer["peerId"] = "Default"
		writeJSON(w, []any{peer})
	case path == "/v0/state/mlag/peers" && method == http.MethodGet:
		// The other switch does not exist: the vIST stays down.
		writeJSON(w, []any{map[string]any{
			"peerId": "Default", "peerIpAddress": d.mlagPeer["peerIpAddress"], "peerIdentifier": d.mlagPeer["peerSysId"], "localIdentifier": d.sysID,
			"localVlanId": d.mlagPeer["vistVlanId"], "chkptState": "DOWN", "smltSplitBeb": "SECONDARY", "counters": map[string]any{"helloTx": 3, "helloRx": 0},
		}})
	case path == mlagPeersPath+"/Default" && method == http.MethodPatch:
		d.patchMlagPeer(w, path, body)
	case path == mlagPeersPath+"/Default/ports" && method == http.MethodGet:
		ports := []any{}
		for _, id := range d.smlts {
			ports = append(ports, map[string]any{"portId": id})
		}
		writeJSON(w, ports)
	case path == mlagPeersPath+"/Default/ports" && method == http.MethodPut:
		d.putSMLTs(w, path, body)
	case path == "/v0/state/mlag/peers/Default/ports" && method == http.MethodGet:
		writeJSON(w, []any{}) // the vIST is down
	case path == isisPath && method == http.MethodGet:
		areas := []any{}
		for _, name := range slices.Sorted(maps.Keys(d.isisAreas)) {
			settings := map[string]any{"areaType": name, "sysAdminState": d.isisAreas[name], "sysId": d.sysID}
			maps.Copy(settings, d.isisSettings[name])
			areas = append(areas, settings)
		}
		writeJSON(w, areas)
	case isArea && method == http.MethodPatch:
		settings, err := decodeSettings(body, map[string]any{"areaType": "string", "sysAdminState": "string", "sysId": "string", "manualAreaAddress": "string"})
		if err != nil || d.isisAreas[area] == "" {
			writeError(w, http.StatusBadRequest, path, fmt.Sprintf("area %s: %v", area, err))
			return true
		}
		sysID, hasSysID := settings["sysId"].(string)
		if hasSysID = hasSysID && sysID != d.sysID; hasSysID {
			// sysid_probe.py: the system ID only changes while IS-IS is disabled.
			for _, state := range d.isisAreas {
				if state == "ON" {
					writeError(w, http.StatusUnprocessableEntity, path, "ISIS - IS-IS is enabled, runtime change not allowed.")
					return true
				}
			}
		}
		state, hasState := settings["sysAdminState"].(string)
		if state == "ON" && d.mlagPeer["peerSysId"] != "0000.0000.0000" {
			switch {
			case !d.manualSysID && !hasSysID: // sysid_probe.py: replaced by the system ID of the primary switch + 1
				d.mlagPeer["virtualBmac"] = VirtualBmac
			case d.mlagPeer["virtualBmac"] == "00:00:00:00:00:00":
				writeError(w, http.StatusUnprocessableEntity, path, "SPBM SMLT virtual-bmac must be set to non-zero")
				return true
			}
		}
		if hasSysID {
			// A configured system ID, as after SetManualSysID.
			d.sysID, d.manualSysID = sysID, true
		}
		if address, found := settings["manualAreaAddress"]; found {
			d.isisSettings[area]["manualAreaAddress"] = address
		}
		if hasState {
			d.isisAreas[area] = state
		}
		w.WriteHeader(http.StatusNoContent)
	case path == isidPath && method == http.MethodGet:
		bindings := []any{}
		for _, vlan := range slices.Sorted(maps.Keys(d.cvlans)) {
			bindings = append(bindings, d.cvlans[vlan])
		}
		writeJSON(w, map[string]any{"cvlan": bindings, "suni": []any{}, "tuni": []any{}})
	case path == isidPath && method == http.MethodPost:
		settings, err := decodeSettings(body, map[string]any{"isidType": "string", "isid": "int", "name": "string", "platformVlanId": "int"})
		vlan, _ := settings["platformVlanId"].(int64)
		if err != nil || d.vlans[strconv.FormatInt(vlan, 10)] == nil {
			writeError(w, http.StatusUnprocessableEntity, path, fmt.Sprintf("VLAN %d: %v", vlan, err))
			return true
		}
		d.cvlans[vlan] = settings
		w.WriteHeader(http.StatusNoContent)
	case strings.HasPrefix(path, isidPath+"/") && method == http.MethodDelete: // <isid>/cvlan/<vlan>
		vlan, _ := strconv.ParseInt(path[strings.LastIndex(path, "/")+1:], 10, 64)
		if d.mlagPeer["vistVlanId"] == vlan {
			writeError(w, http.StatusUnprocessableEntity, path, "Cannot change i-sid on virtual IST VLAN when virtual IST exists.")
			return true
		}
		// With a virtual IST the device refuses (smlt_e2e.py); without one
		// the SMLTs are no longer members of the VLAN, without a message
		// (smlt_probe.py).
		if settings := d.vlans[strconv.FormatInt(vlan, 10)]; settings != nil {
			if d.mlagPeer["vistVlanId"] != int64(0) && len(d.smltMembers(settings["taggedInterfaces"]))+len(d.smltMembers(settings["untaggedInterfaces"])) != 0 {
				writeError(w, http.StatusUnprocessableEntity, path, smltNeedsISID)
				return true
			}
			for _, field := range []string{"taggedInterfaces", "untaggedInterfaces"} {
				entries, _ := settings[field].([]any)
				settings[field] = slices.DeleteFunc(entries, func(entry any) bool { return len(d.smltMembers([]any{entry})) != 0 })
			}
		}
		delete(d.cvlans, vlan)
		w.WriteHeader(http.StatusNoContent)
	default:
		return false
	}
	return true
}

// SMLTs returns the IDs of the LAGs that are SMLTs.
func (d *Device) SMLTs() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.smlts)
}

// SetSMLTs replaces the SMLTs without the device's checks.
func (d *Device) SetSMLTs(ids ...string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.smlts = ids
}

// putSMLTs replaces the whole list, or nothing when a LAG does not exist.
func (d *Device) putSMLTs(w http.ResponseWriter, path string, body []byte) {
	var ports []struct {
		ID string `json:"portId"`
	}
	if err := json.Unmarshal(body, &ports); err != nil {
		writeError(w, http.StatusBadRequest, path, err.Error())
		return
	}
	ids := []string{}
	for _, port := range ports {
		if d.lags[port.ID] == nil {
			writeError(w, http.StatusNotFound, path, "LAG "+port.ID+" does not exist")
			return
		}
		if !slices.Contains(d.smlts, port.ID) && d.vlansWithoutISID(port.ID) {
			writeError(w, http.StatusUnprocessableEntity, path, smltNeedsISID)
			return
		}
		ids = append(ids, port.ID)
	}
	d.smlts = ids
	w.WriteHeader(http.StatusNoContent)
}

// smltMembers returns the SMLTs among the interfaces of a VLAN.
func (d *Device) smltMembers(interfaces any) []string {
	var members []string
	entries, _ := interfaces.([]any)
	for _, entry := range entries {
		member, _ := entry.(map[string]any)
		name, _ := member["interfaceName"].(string)
		if member["interfaceType"] == "LAG" && slices.Contains(d.smlts, name) {
			members = append(members, name)
		}
	}
	return members
}

const smltNeedsISID = "SMLT VLAN must have i-sid association."

// vlansWithoutISID reports whether a LAG is member of a VLAN without I-SID.
func (d *Device) vlansWithoutISID(lag string) bool {
	for id, vlan := range d.vlans {
		number, _ := strconv.ParseInt(id, 10, 64)
		if d.cvlans[number] != nil {
			continue
		}
		for _, field := range []string{"taggedInterfaces", "untaggedInterfaces"} {
			entries, _ := vlan[field].([]any)
			for _, entry := range entries {
				if member, _ := entry.(map[string]any); member["interfaceType"] == "LAG" && member["interfaceName"] == lag {
					return true
				}
			}
		}
	}
	return false
}

func (d *Device) patchMlagPeer(w http.ResponseWriter, path string, body []byte) {
	settings, err := decodeSettings(body, mlagPeerFields)
	if err != nil {
		writeError(w, http.StatusBadRequest, path, err.Error())
		return
	}
	if message := d.mlagPeerError(settings); message != "" {
		writeError(w, http.StatusUnprocessableEntity, path, message)
		return
	}
	merge(d.mlagPeer, settings)
	w.WriteHeader(http.StatusNoContent)
}

func (d *Device) mlagPeerError(settings map[string]any) string {
	address, hasAddress := settings["peerIpAddress"].(map[string]any)
	vlan, hasVLAN := settings["vistVlanId"].(int64)
	sysID, hasSysID := settings["peerSysId"].(string)
	if hasAddress || hasVLAN || hasSysID {
		for _, state := range d.isisAreas {
			if state == "ON" {
				return "ISIS - IS-IS is enabled, runtime change not allowed."
			}
		}
	}
	if sysID == d.sysID {
		return "ISIS system-id cannot be the same as IST peer system-id"
	}
	if mac, _ := settings["virtualBmac"].(string); mac != "" && mac != "00:00:00:00:00:00" {
		if d.isisAreas["HOME"] == "ON" {
			return "ISIS - IS-IS is enabled, runtime change not allowed."
		}
	} else if mac != "" && sysID != "0000.0000.0000" && (hasSysID || d.mlagPeer["peerSysId"] != "0000.0000.0000") {
		return "When set SMLT virtual-bmac to zero, SMLT peer-system-id must be zero."
	}
	if hasAddress != hasVLAN {
		return "Virtual ist VLAN and peer IP must be set in the same time"
	}
	if !hasVLAN || vlan == 0 {
		return ""
	}
	if current := d.mlagPeer["vistVlanId"]; current != int64(0) && (current != vlan || !equalJSON(d.mlagPeer["peerIpAddress"], address)) {
		return "Virtual IST already exists."
	}
	configuration, exists := d.vlans[strconv.FormatInt(vlan, 10)]
	if !exists {
		return "Vlan does not exist."
	}
	if d.cvlans[vlan] == nil {
		return "Virtual IST VLAN must have i-sid association."
	}
	var typed struct {
		AddressList []struct {
			Address struct {
				Address    string `json:"address"`
				MaskLength int    `json:"maskLength"`
			} `json:"address"`
		} `json:"addressList"`
	}
	data, _ := json.Marshal(configuration)
	_ = json.Unmarshal(data, &typed)
	if len(typed.AddressList) == 0 {
		return "IST local IP interface does not exist"
	}
	text, _ := address["address"].(string)
	peer, _ := netip.ParseAddr(text)
	local, _ := netip.ParseAddr(typed.AddressList[0].Address.Address)
	if peer == local {
		return "Peer ip and Local Ip cannot be the same"
	}
	if !netip.PrefixFrom(local, typed.AddressList[0].Address.MaskLength).Contains(peer) {
		return "Peer ip and IST vlan must be in the same subnet"
	}
	return ""
}

func equalJSON(a, b any) bool {
	first, _ := json.Marshal(a)
	second, _ := json.Marshal(b)
	return string(first) == string(second)
}
