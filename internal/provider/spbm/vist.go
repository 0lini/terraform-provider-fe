// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package spbm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strconv"
	"strings"

	"terraform-provider-fe/internal/provider/client"
)

// The virtual IST (vIST) to the other switch of a cluster is the MLAG peer
// "Default", the only peer Fabric Engine supports.

const (
	mlagPeerPath = mlagPeersPath + "/Default"

	noAddress = "0.0.0.0"
	noSysID   = "0000.0000.0000"
	noMAC     = "00:00:00:00:00:00"
)

// vistAttributes are the attributes of fe_isis_global_settings that are
// settings of the peer, not of the IS-IS area.
var vistAttributes = []string{"peer_ip_address", "vist_vlan_id", "peer_sys_id", "virtual_bmac", "lacp_smlt_sys_id"}

// vist has the settings of the peer. A setting that the switch does not have
// has its empty value: VLAN 0, 0.0.0.0, 0000.0000.0000 or 00:00:00:00:00:00.
type vist struct {
	AddressType   string
	Address       string
	VLAN          int64
	SysID         string
	VirtualBmac   string
	LacpSmltSysID string
}

// noVist has the settings of a switch without vIST.
var noVist = vist{AddressType: "IPv4", Address: noAddress, SysID: noSysID, VirtualBmac: noMAC, LacpSmltSysID: noMAC}

// body returns the settings for a PATCH that follows a PATCH of noVist: only
// those that are not empty. The switch wants the address and the VLAN in the
// same request ("Virtual ist VLAN and peer IP must be set in the same time"),
// and refuses an empty virtual BMAC next to a peer system ID ("When set SMLT
// virtual-bmac to zero, SMLT peer-system-id must be zero.").
func (v vist) body() map[string]any {
	body := map[string]any{}
	if v.VLAN != 0 {
		body["peerIpAddress"] = map[string]any{"ipAddressType": v.AddressType, "address": v.Address}
		body["vistVlanId"] = v.VLAN
	}
	if v.SysID != noSysID {
		body["peerSysId"] = v.SysID
	}
	if v.VirtualBmac != noMAC {
		body["virtualBmac"] = v.VirtualBmac
	}
	if v.LacpSmltSysID != noMAC {
		body["lacpSmltSysId"] = v.LacpSmltSysID
	}
	return body
}

// clearBody is the PATCH that removes the vIST.
func clearBody() map[string]any {
	return map[string]any{
		"peerIpAddress": map[string]any{"ipAddressType": noVist.AddressType, "address": noVist.Address},
		"vistVlanId":    0, "peerSysId": noVist.SysID, "virtualBmac": noVist.VirtualBmac, "lacpSmltSysId": noVist.LacpSmltSysID,
	}
}

// values returns the settings as attributes.
func (v vist) values() map[string]any {
	return map[string]any{
		"peer_ip_address": map[string]any{"ip_address_type": v.AddressType, "address": v.Address},
		"vist_vlan_id":    v.VLAN, "peer_sys_id": v.SysID, "virtual_bmac": v.VirtualBmac, "lacp_smlt_sys_id": v.LacpSmltSysID,
	}
}

// onlyLacpDiffers reports whether the LACP system ID is the only difference:
// the switch accepts a change of that one while IS-IS is enabled.
func (v vist) onlyLacpDiffers(other vist) bool {
	other.LacpSmltSysID = v.LacpSmltSysID
	return v == other
}

// readVist reads the peer. found is false when the switch does not report it.
func readVist(ctx context.Context, apiClient *client.Client) (settings vist, found bool, err error) {
	var peers []json.RawMessage
	if err := apiClient.Do(ctx, http.MethodGet, mlagPeersPath, nil, &peers); err != nil {
		return noVist, false, err
	}
	settings = noVist
	for _, raw := range peers {
		var peer *struct {
			ID        string `json:"peerId"`
			IPAddress *struct {
				Type    string `json:"ipAddressType"`
				Address string `json:"address"`
			} `json:"peerIpAddress"`
			VistVlanID    *int64  `json:"vistVlanId"`
			SysID         *string `json:"peerSysId"`
			VirtualBmac   *string `json:"virtualBmac"`
			LacpSmltSysID *string `json:"lacpSmltSysId"`
		}
		if err := json.Unmarshal(raw, &peer); err != nil || peer == nil {
			return noVist, false, fmt.Errorf("invalid MLAG peer response from %s: expected MLAG peer objects", mlagPeersPath)
		}
		if peer.ID != "Default" {
			continue
		}
		if found {
			return noVist, false, fmt.Errorf("invalid MLAG peer response from %s: multiple peers have peerId Default; Fabric Engine supports only one peer", mlagPeersPath)
		}
		found = true
		if peer.IPAddress != nil {
			settings.AddressType, settings.Address = peer.IPAddress.Type, peer.IPAddress.Address
		}
		for target, value := range map[*string]*string{&settings.SysID: peer.SysID, &settings.VirtualBmac: peer.VirtualBmac, &settings.LacpSmltSysID: peer.LacpSmltSysID} {
			if value != nil {
				*target = *value
			}
		}
		if peer.VistVlanID != nil {
			settings.VLAN = *peer.VistVlanID
		}
	}
	return settings, found, nil
}

// setVist replaces the settings of the peer. IS-IS must be disabled.
func setVist(ctx context.Context, apiClient *client.Client, want vist) error {
	// The switch does not change the address or the VLAN of a vIST:
	// "Virtual IST already exists."
	if err := apiClient.Do(ctx, http.MethodPatch, mlagPeerPath, clearBody(), nil); err != nil {
		return err
	}
	if want == noVist {
		return nil
	}
	return apiClient.Do(ctx, http.MethodPatch, mlagPeerPath, want.body(), nil)
}

// vistChange returns the change of the peer from current to want, and how to
// take it back, for isis.PatchWith: the switch only accepts it while IS-IS is
// disabled. When the switch refuses the new settings, change restores the
// previous ones.
func vistChange(apiClient *client.Client, current, want vist) (change, undo func(context.Context) error) {
	undo = func(ctx context.Context) error { return setVist(ctx, apiClient, current) }
	change = func(ctx context.Context) error {
		err := setVist(ctx, apiClient, want)
		if err == nil || current == noVist {
			return err
		}
		if restoreErr := undo(ctx); restoreErr != nil {
			return errors.Join(err, fmt.Errorf("the previous vIST was removed and could not be restored: %w", restoreErr))
		}
		return fmt.Errorf("%w\n\nThe previous vIST was restored", err)
	}
	return change, undo
}

// checkVistVLAN reads the VLAN of a vIST and its I-SID, and returns the
// summary and the detail of an error when the switch would refuse the vIST
// for them: the switch only accepts the vIST while IS-IS is disabled, so that
// the refusal would cost an interruption of IS-IS.
func checkVistVLAN(ctx context.Context, apiClient *client.Client, want vist) (summary, detail string) {
	var vlan struct {
		AddressList []struct {
			Address struct {
				Address    string `json:"address"`
				MaskLength *int   `json:"maskLength"`
			} `json:"address"`
		} `json:"addressList"`
		TaggedInterfaces   []json.RawMessage `json:"taggedInterfaces"`
		UntaggedInterfaces []json.RawMessage `json:"untaggedInterfaces"`
	}
	if err := apiClient.Do(ctx, http.MethodGet, "/v0/configuration/vlan/"+strconv.FormatInt(want.VLAN, 10), nil, &vlan); client.NotFound(err) {
		return "Missing vIST VLAN", fmt.Sprintf("The vIST VLAN %d does not exist.", want.VLAN)
	} else if err != nil {
		return "Error reading vIST VLAN", err.Error()
	}
	var isids struct {
		Cvlan []struct {
			Isid           int64  `json:"isid"`
			PlatformVlanID *int64 `json:"platformVlanId"`
		} `json:"cvlan"`
	}
	if err := apiClient.Do(ctx, http.MethodGet, "/v0/configuration/spbm/l2/isid", nil, &isids); err != nil {
		return "Error reading vIST CVLAN I-SID bindings", err.Error()
	}
	if len(vlan.TaggedInterfaces) != 0 || len(vlan.UntaggedInterfaces) != 0 {
		return "Invalid vIST VLAN port members", "Virtual-IST VLAN cannot have any port members: tagged_interfaces and untagged_interfaces must be empty."
	}
	bound := false
	for _, entry := range isids.Cvlan {
		bound = bound || (entry.PlatformVlanID != nil && *entry.PlatformVlanID == want.VLAN && entry.Isid > 0)
	}
	if !bound {
		return "Missing vIST CVLAN I-SID binding", fmt.Sprintf("The chosen vIST VLAN %d must appear in the cvlan section with a configured positive isid and a matching platformVlanId.", want.VLAN)
	}
	if len(vlan.AddressList) == 0 {
		return "Missing vIST local IP interface", "IST local IP interface does not exist: the chosen VLAN must have an IP address in address_list."
	}
	peer, err := netip.ParseAddr(want.Address)
	if err != nil {
		return "Invalid peer IP address", err.Error()
	}
	sameSubnet := false
	localAddresses := make([]string, 0, len(vlan.AddressList))
	for _, entry := range vlan.AddressList {
		local, err := netip.ParseAddr(entry.Address.Address)
		if err != nil || entry.Address.MaskLength == nil {
			return "Invalid vIST VLAN address response", "Each VLAN address must contain a valid IP address and maskLength."
		}
		prefix := netip.PrefixFrom(local, *entry.Address.MaskLength)
		if !prefix.IsValid() {
			return "Invalid vIST VLAN address response", "The VLAN address maskLength is invalid for its address family."
		}
		localAddresses = append(localAddresses, prefix.String())
		if peer == local {
			return "Invalid vIST peer IP address", "Peer IP and local IP cannot be the same."
		}
		sameSubnet = sameSubnet || prefix.Contains(peer)
	}
	if !sameSubnet {
		return "Invalid vIST peer subnet", fmt.Sprintf("Peer IP and IST VLAN must be in the same subnet. Peer IP: %s. IST VLAN %d local IP addresses: %s.", peer, want.VLAN, strings.Join(localAddresses, ", "))
	}
	return "", ""
}
