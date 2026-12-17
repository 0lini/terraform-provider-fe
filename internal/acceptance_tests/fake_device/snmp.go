// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package fakedevice

import (
	"bytes"
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// The SNMP behaviour was measured on Fabric Engine 9.4.0.0.
//
// The device has one setting that enables SNMP for all versions. Both PUT
// endpoints set it with "enable", and false when it is left out; the GET shows
// it in v1v2.enable and v3.enable. PATCH cannot change it.

const (
	snmpPath = "/v0/configuration/snmp"
	// SNMPEngineID is the engine ID of the simulated device.
	SNMPEngineID = "80:00:08:E0:03:0C:BB:4C:B8:00:00"
)

// SNMP holds the SNMP settings as the API returns them.
type SNMP struct {
	Name     string      `json:"name"`
	Contact  string      `json:"contact"`
	Location string      `json:"location"`
	EngineID string      `json:"engineId"`
	Groups   []SNMPGroup `json:"groups"`
	V1V2     SNMPV1V2    `json:"v1v2"`
	V3       SNMPV3      `json:"v3"`
	Views    []SNMPView  `json:"view"`
}

type SNMPView struct {
	ViewName string   `json:"viewName"`
	OIDs     []string `json:"oids"`
}

type SNMPGroup struct {
	GroupName      string `json:"groupName"`
	VrName         string `json:"vrName"`
	SecurityLevel  string `json:"securityLevel"`
	ReadViewName   string `json:"readViewName"`
	WriteViewName  string `json:"writeViewName"`
	NotifyViewName string `json:"notifyViewName"`
	Model          string `json:"model"`
	SecurityName   string `json:"securityName"`
}

type SNMPV1V2 struct {
	Enable       bool            `json:"enable"`
	Access       []SNMPCommunity `json:"access"`
	TrapReceiver []SNMPTrap      `json:"trapReceiver"`
}

type SNMPCommunity struct {
	Index        string `json:"index"`
	Community    string `json:"community"`
	GroupName    string `json:"groupName"`
	SecurityName string `json:"securityName"`
	VrName       string `json:"vrName"`
}

type SNMPTrap struct {
	IPAddress struct {
		Type    string `json:"ipAddressType"`
		Address string `json:"address"`
	} `json:"ipAddress"`
	Port          int64  `json:"port"`
	Inform        bool   `json:"inform"`
	Name          string `json:"name,omitempty"` // security name of a community
	Version       string `json:"version,omitempty"`
	Username      string `json:"username,omitempty"`
	SecurityLevel string `json:"securityLevel,omitempty"`
}

type SNMPV3 struct {
	Enable       bool       `json:"enable"`
	Access       []SNMPUser `json:"access"`
	TrapReceiver []SNMPTrap `json:"trapReceiver"`
}

type SNMPSecret struct {
	IsEncrypted bool   `json:"isEncrypted"`
	Value       string `json:"value"`
}

type SNMPUser struct {
	Username               string      `json:"username"`
	Type                   string      `json:"type"`
	GroupName              string      `json:"groupName"`
	EngineID               string      `json:"engineId"`
	AuthenticationMethod   string      `json:"authenticationMethod,omitempty"`
	AuthenticationPassword *SNMPSecret `json:"authenticationPassword,omitempty"`
	EncryptionMethod       string      `json:"encryptionMethod,omitempty"`
	EncryptionPassword     *SNMPSecret `json:"encryptionPassword,omitempty"`
}

// snmpDefaults returns the factory settings.
func snmpDefaults() *SNMP {
	settings := &SNMP{
		Name: "7520-48YE-8CE-FabricEngine", Contact: "http://www.extremenetworks.com/contact/", EngineID: SNMPEngineID,
		V1V2: SNMPV1V2{Enable: true, Access: []SNMPCommunity{
			{"first", "public", "readgrp", "readview", "GlobalRouter"},
			{"firstisisRemote", "public::isisRemote", "readgrp", "readview", "isisRemote"},
			{"firstvrf512", "public::512", "readgrp", "readview", "MgmtRouter"},
			{"second", "private", "v1v2grp", "initialview", "GlobalRouter"},
			{"secondisisRemote", "private::isisRemote", "v1v2grp", "initialview", "isisRemote"},
			{"secondvrf512", "private::512", "v1v2grp", "initialview", "MgmtRouter"},
		}, TrapReceiver: []SNMPTrap{}},
		V3:    SNMPV3{Enable: true, Access: []SNMPUser{{Username: "initial", Type: "NO_AUTH", GroupName: "initial", EngineID: SNMPEngineID}}, TrapReceiver: []SNMPTrap{}},
		Views: []SNMPView{{"org", []string{"+1.3"}}, {"root", []string{"+1"}}},
	}
	for _, model := range []string{"1", "2"} {
		settings.Groups = append(settings.Groups,
			SNMPGroup{"readgrp", "GlobalRouter", "NO_AUTH_NO_PRIV", "v1v2only", "", "org", model, "readview"},
			SNMPGroup{"v1v2grp", "GlobalRouter", "NO_AUTH_NO_PRIV", "v1v2only", "v1v2only", "v1v2only", model, "initialview"})
	}
	for _, level := range []string{"AUTH_PRIV", "NO_AUTH_NO_PRIV"} {
		settings.Groups = append(settings.Groups, SNMPGroup{"initial", "GlobalRouter", level, "root", "root", "root", "3", "initial"})
	}
	return settings
}

// SNMP returns a copy of the SNMP settings.
func (d *Device) SNMP() SNMP {
	d.mu.Lock()
	defer d.mu.Unlock()
	data, _ := json.Marshal(d.snmp)
	var settings SNMP
	_ = json.Unmarshal(data, &settings)
	return settings
}

// ChangeSNMP changes the SNMP settings without the device's checks.
func (d *Device) ChangeSNMP(change func(*SNMP)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	change(d.snmp)
}

// SNMPKey returns the key the device stores for a password (RFC 3414, A.2).
func SNMPKey(method, password string) string {
	sum := func(data []byte) []byte {
		if method == "MD5" {
			digest := md5.Sum(data)
			return digest[:]
		}
		digest := sha1.Sum(data)
		return digest[:]
	}
	engine, _ := hex.DecodeString(strings.ReplaceAll(SNMPEngineID, ":", ""))
	key := sum(bytes.Repeat([]byte(password), 1<<20/len(password)+1)[:1<<20])
	return colonHex(sum(slices.Concat(key, engine, key)))
}

func colonHex(data []byte) string {
	parts := make([]string, len(data))
	for i, b := range data {
		parts[i] = fmt.Sprintf("%02x", b)
	}
	return strings.Join(parts, ":")
}

// routeSNMP serves the SNMP endpoints and reports whether path is one.
func (d *Device) routeSNMP(w http.ResponseWriter, method, path string, body []byte) bool {
	fail := func(status int, message string) { writeError(w, status, path, message) }
	switch {
	case path == "/v1/configuration/snmp" && method == http.MethodGet:
		settings := *d.snmp
		settings.V1V2.Access = slices.Clone(settings.V1V2.Access)
		slices.Reverse(settings.V1V2.Access) // the order varies on the device
		writeJSON(w, settings)
	case path == snmpPath && method == http.MethodPatch:
		settings, err := decodeSettings(body, map[string]any{"name": "string", "contact": "string", "location": "string"})
		if err != nil {
			fail(http.StatusBadRequest, err.Error())
			return true
		}
		if name, ok := settings["name"].(string); ok {
			if strings.Contains(name, " ") {
				fail(http.StatusUnprocessableEntity, "White spaces are not allowed in prompt or hostname.")
				return true
			}
			d.snmp.Name = name
		}
		if contact, ok := settings["contact"].(string); ok {
			d.snmp.Contact = contact
		}
		if location, ok := settings["location"].(string); ok {
			d.snmp.Location = location
		}
		w.WriteHeader(http.StatusNoContent)
	case path == snmpPath+"/group" && method == http.MethodPost:
		d.createSNMPGroup(w, path, body)
	case strings.HasPrefix(path, snmpPath+"/group/") && method == http.MethodDelete:
		name, vrf, _ := strings.Cut(strings.TrimPrefix(path, snmpPath+"/group/"), "/vr/")
		name, _ = url.PathUnescape(name)
		count := len(d.snmp.Groups)
		// Every security model and level goes at once.
		d.snmp.Groups = slices.DeleteFunc(d.snmp.Groups, func(group SNMPGroup) bool { return group.GroupName == name && group.VrName == vrf })
		if len(d.snmp.Groups) == count {
			fail(http.StatusUnprocessableEntity, "Group "+name+" does not exist")
			return true
		}
		w.WriteHeader(http.StatusNoContent)
	case path == snmpPath+"/v1v2" && method == http.MethodPut:
		d.putSNMPV1V2(w, path, body)
	case path == snmpPath+"/v3" && method == http.MethodPut:
		d.putSNMPV3(w, path, body)
	default:
		return false
	}
	return true
}

func (d *Device) createSNMPGroup(w http.ResponseWriter, path string, body []byte) {
	var group SNMPGroup
	if err := decodeStrict(body, &group); err != nil {
		writeError(w, http.StatusBadRequest, path, err.Error())
		return
	}
	if group.VrName == "" {
		writeError(w, http.StatusUnprocessableEntity, path, "Cannot create group without vr_name attribute in payload")
		return
	}
	group.Model = "3"
	for _, existing := range d.snmp.Groups {
		if existing.GroupName == group.GroupName && existing.VrName == group.VrName && existing.Model == "3" && existing.SecurityLevel == group.SecurityLevel {
			writeError(w, http.StatusUnprocessableEntity, path, "Group "+group.GroupName+" already exists")
			return
		}
	}
	d.snmp.Groups = append(d.snmp.Groups, group)
	w.WriteHeader(http.StatusCreated)
}

// snmpReceiversError checks the trap receivers of a request against those of
// the other SNMP version.
func snmpReceiversError(receivers, other []SNMPTrap) (int, string) {
	for _, receiver := range receivers {
		if receiver.IPAddress.Type != "IPv4" {
			return http.StatusInternalServerError, "The server encountered an internal error and was unable to complete your request."
		}
		for _, existing := range other {
			if existing.IPAddress == receiver.IPAddress && existing.Port == receiver.Port {
				return http.StatusUnprocessableEntity, "Duplicate target address"
			}
		}
	}
	return 0, ""
}

func (d *Device) putSNMPV1V2(w http.ResponseWriter, path string, body []byte) {
	var settings SNMPV1V2
	if err := decodeStrict(body, &settings); err != nil {
		writeError(w, http.StatusBadRequest, path, err.Error())
		return
	}
	if status, message := snmpReceiversError(settings.TrapReceiver, d.snmp.V3.TrapReceiver); status != 0 {
		writeError(w, status, path, message)
		return
	}
	var raw struct {
		TrapReceiver []map[string]any `json:"trapReceiver"`
	}
	_ = json.Unmarshal(body, &raw)
	for _, receiver := range raw.TrapReceiver {
		if _, hasInform := receiver["inform"]; hasInform && receiver["version"] == "v1" {
			writeError(w, http.StatusUnprocessableEntity, path, "Cannot set inform setting for trap receiver v1 version")
			return
		}
	}
	access := []SNMPCommunity{}
	for i, entry := range settings.Access {
		for _, other := range settings.Access[:i] {
			if other.Index == entry.Index || other.Community == entry.Community {
				writeError(w, http.StatusUnprocessableEntity, path, "Unique values are required for the following attributes: community and index")
				return
			}
		}
		access = append(access, entry)
		if entry.VrName == "GlobalRouter" {
			derived := entry
			derived.Index, derived.Community, derived.VrName = entry.Index+"vrf512", entry.Community+"::512", "MgmtRouter"
			access = append(access, derived)
		}
	}
	settings.Access = access
	if settings.TrapReceiver == nil {
		settings.TrapReceiver = []SNMPTrap{}
	}
	d.snmp.V1V2 = settings
	d.snmp.V3.Enable = settings.Enable // one setting for all versions
	w.WriteHeader(http.StatusNoContent)
}

func (d *Device) putSNMPV3(w http.ResponseWriter, path string, body []byte) {
	var settings SNMPV3
	if err := decodeStrict(body, &settings); err != nil {
		writeError(w, http.StatusBadRequest, path, err.Error())
		return
	}
	if status, message := snmpReceiversError(settings.TrapReceiver, d.snmp.V1V2.TrapReceiver); status != 0 {
		writeError(w, status, path, message)
		return
	}
	d.snmp.V3.Access = []SNMPUser{} // also gone when the request fails below
	users := []SNMPUser{}
	for _, user := range settings.Access {
		hasAuth, hasPriv := user.AuthenticationPassword != nil, user.EncryptionPassword != nil
		switch {
		case user.Type == "NO_AUTH" && (hasAuth || hasPriv):
			writeError(w, http.StatusUnprocessableEntity, path, "Cannot update user settings(authentication, encryption) with NO_AUTH type")
			return
		case user.Type == "AUTH" && hasPriv:
			writeError(w, http.StatusUnprocessableEntity, path, "Cannot update user settings(encryption) with AUTH type")
			return
		case user.Type == "PRIV" && (!hasAuth || !hasPriv):
			writeError(w, http.StatusUnprocessableEntity, path, "Cannot update user settings with PRIV type without attributes for encryption and authentication")
			return
		case user.Type == "AUTH" && !hasAuth:
			user.Type = "NO_AUTH"
		}
		if hasAuth {
			key := SNMPKey(user.AuthenticationMethod, user.AuthenticationPassword.Value)
			user.AuthenticationPassword = &SNMPSecret{IsEncrypted: true, Value: key}
		}
		if hasPriv { // 16 bytes
			key := SNMPKey(user.AuthenticationMethod, user.EncryptionPassword.Value)
			user.EncryptionPassword = &SNMPSecret{IsEncrypted: true, Value: key[:16*3-1]}
		}
		user.EngineID = SNMPEngineID
		users = append(users, user)
	}
	settings.Access = users
	if settings.TrapReceiver == nil {
		settings.TrapReceiver = []SNMPTrap{}
	}
	d.snmp.V3 = settings
	d.snmp.V1V2.Enable = settings.Enable // one setting for all versions
	w.WriteHeader(http.StatusNoContent)
}
