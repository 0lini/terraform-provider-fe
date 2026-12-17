// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

// Package snmp manages the SNMP agent: system information, groups, SNMPv1/v2c
// communities and SNMPv3 users.
//
// The schemas are handwritten: the API has lists where a map keyed by the name
// gives readable plans (a secret in a set hides the whole set).
package snmp

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"hash"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"terraform-provider-fe/internal/provider/client"
)

const (
	snmpPath = "/v0/configuration/snmp"
	// snmpReadPath is v1 because v0 returns neither engine ID nor keys.
	snmpReadPath  = "/v1/configuration/snmp"
	defaultVRF    = "GlobalRouter"
	typeNoAuth    = "NO_AUTH"
	typeAuth      = "AUTH"
	typePriv      = "PRIV"
	importIDValue = "global"
)

type snmpSettings struct {
	Name     *string     `json:"name,omitempty"`
	Contact  *string     `json:"contact,omitempty"`
	Location *string     `json:"location,omitempty"`
	EngineID string      `json:"engineId,omitempty"`
	Groups   []snmpGroup `json:"groups,omitempty"`
	V1V2     snmpV1V2    `json:"v1v2"`
	V3       snmpV3      `json:"v3"`
	Views    []snmpView  `json:"view,omitempty"`
}

type snmpGroup struct {
	GroupName      string `json:"groupName"`
	VrName         string `json:"vrName"`
	SecurityLevel  string `json:"securityLevel"`
	ReadViewName   string `json:"readViewName"`
	WriteViewName  string `json:"writeViewName"`
	NotifyViewName string `json:"notifyViewName"`
	Model          string `json:"model,omitempty"`
	SecurityName   string `json:"securityName,omitempty"`
}

type snmpView struct {
	ViewName string   `json:"viewName"`
	OIDs     []string `json:"oids"`
}

// snmpV1V2 and snmpV3 are PUT as a whole: the switch removes every entry that
// is not in the request, so the lists must never be left out by accident.
//
// Enable is one setting of the switch for all versions (measured on Fabric
// Engine 9.4.0.0): a PUT of v1v2 also sets it for v3 and the other way round,
// and a GET shows the same value in both. A PUT without it sets it to false,
// so every PUT sends the value the switch has, see lock. Only
// fe_snmp_settings changes it.
type snmpV1V2 struct {
	Enable       bool            `json:"enable"`
	Access       []snmpCommunity `json:"access"`
	TrapReceiver []snmpTrap      `json:"trapReceiver"`
}

type snmpCommunity struct {
	Index        string `json:"index"`
	Community    string `json:"community"`
	GroupName    string `json:"groupName"`
	SecurityName string `json:"securityName"`
	VrName       string `json:"vrName"`
}

type snmpAddress struct {
	Type    string `json:"ipAddressType"`
	Address string `json:"address"`
}

type snmpTrap struct {
	Name          string      `json:"name,omitempty"`    // v1/v2c: the security name of a community
	Version       string      `json:"version,omitempty"` // v1/v2c
	Username      string      `json:"username,omitempty"`
	SecurityLevel string      `json:"securityLevel,omitempty"`
	IPAddress     snmpAddress `json:"ipAddress"`
	Port          int64       `json:"port"`
	Inform        *bool       `json:"inform,omitempty"` // the switch refuses any value for v1
}

type snmpV3 struct {
	Enable       bool       `json:"enable"`
	Access       []snmpUser `json:"access"`
	TrapReceiver []snmpTrap `json:"trapReceiver"`
}

type snmpSecret struct {
	IsEncrypted bool   `json:"isEncrypted"`
	Value       string `json:"value"`
}

type snmpUser struct {
	Username               string      `json:"username"`
	Type                   string      `json:"type"`
	GroupName              string      `json:"groupName,omitempty"`
	EngineID               string      `json:"engineId,omitempty"`
	AuthenticationMethod   string      `json:"authenticationMethod,omitempty"`
	AuthenticationPassword *snmpSecret `json:"authenticationPassword,omitempty"`
	EncryptionMethod       string      `json:"encryptionMethod,omitempty"`
	EncryptionPassword     *snmpSecret `json:"encryptionPassword,omitempty"`
}

func readSNMP(ctx context.Context, apiClient *client.Client) (*snmpSettings, error) {
	var settings snmpSettings
	if err := apiClient.Do(ctx, http.MethodGet, snmpReadPath, nil, &settings); err != nil {
		return nil, err
	}
	settings.V1V2.Access = withoutDerived(settings.V1V2.Access)
	return &settings, nil
}

// locks has one lock for each switch, keyed by its *client.Client.
var locks sync.Map

// lock waits until no other resource changes the SNMP settings of the switch
// and returns the function that releases them. Hold it from the read to the
// PUT: fe_snmp_settings, fe_snmp_v1v2 and fe_snmp_v3 send values they have
// read before, and Terraform applies them in parallel.
func lock(apiClient *client.Client) (unlock func()) {
	value, _ := locks.LoadOrStore(apiClient, &sync.Mutex{})
	mutex, ok := value.(*sync.Mutex)
	if !ok { // locks only holds values stored here
		return func() {}
	}
	mutex.Lock()
	return mutex.Unlock
}

// withEnable returns the body that sets the switch for all SNMP versions on or
// off and leaves the communities and trap receivers of current as they are.
func withEnable(current snmpV1V2, enable bool) snmpV1V2 {
	body := snmpV1V2{Enable: enable, Access: append([]snmpCommunity{}, current.Access...), TrapReceiver: []snmpTrap{}}
	for _, receiver := range current.TrapReceiver {
		if receiver.Version == versionV1 {
			receiver.Inform = nil // the switch refuses any value for v1
		}
		body.TrapReceiver = append(body.TrapReceiver, receiver)
	}
	return body
}

// withoutDerived drops the entries the switch adds to a community of the
// GlobalRouter for other VRFs: index "mon" with community "secret" also gives
// "monvrf512" with "secret::512" for the MgmtRouter. They come and go with it.
func withoutDerived(communities []snmpCommunity) []snmpCommunity {
	result := []snmpCommunity{}
	for _, entry := range communities {
		derived := false
		for _, base := range communities {
			if base.VrName == defaultVRF && entry.VrName != defaultVRF && entry.Index != base.Index &&
				strings.HasPrefix(entry.Index, base.Index) && strings.HasPrefix(entry.Community, base.Community+"::") {
				derived = true
				break
			}
		}
		if !derived {
			result = append(result, entry)
		}
	}
	return result
}

// localizedKey returns the key the switch stores for a password (RFC 3414,
// A.2): it depends on the engine ID, so it differs between switches.
func localizedKey(method, password, engineID string) ([]byte, error) {
	engine, err := hex.DecodeString(strings.ReplaceAll(engineID, ":", ""))
	if err != nil || len(engine) == 0 || password == "" {
		return nil, fmt.Errorf("cannot derive a key for engine ID %q", engineID)
	}
	newHash := func() hash.Hash { return sha1.New() }
	if method == "MD5" {
		newHash = func() hash.Hash { return md5.New() }
	}
	digest := newHash()
	const length = 1 << 20
	block := []byte(strings.Repeat(password, 4096/len(password)+1))
	for written := 0; written < length; {
		// Whole repetitions, so that the next block continues the password.
		chunk := block[:len(block)/len(password)*len(password)]
		if remaining := length - written; len(chunk) > remaining {
			chunk = chunk[:remaining]
		}
		digest.Write(chunk)
		written += len(chunk)
	}
	key := digest.Sum(nil)
	digest = newHash()
	digest.Write(key)
	digest.Write(engine)
	digest.Write(key)
	return digest.Sum(nil), nil
}

// passwordMatches reports whether the key on the switch belongs to password.
func passwordMatches(method, password, engineID string, secret *snmpSecret) bool {
	if secret == nil {
		return false
	}
	stored, err := hex.DecodeString(strings.ReplaceAll(secret.Value, ":", ""))
	if err != nil || len(stored) == 0 {
		return false
	}
	key, err := localizedKey(method, password, engineID)
	return err == nil && len(stored) <= len(key) && string(key[:len(stored)]) == string(stored)
}

// warnRemoved warns at plan time about entries on the switch that the first
// apply removes; later ones show up as normal changes in the plan.
func warnRemoved(diagnostics *diag.Diagnostics, name string, removed map[string][]string) {
	var lines []string
	for kind, names := range removed {
		if len(names) != 0 {
			sort.Strings(names)
			lines = append(lines, kind+": "+strings.Join(names, ", "))
		}
	}
	if len(lines) == 0 {
		return
	}
	sort.Strings(lines)
	diagnostics.AddWarning(name+" removes existing entries",
		"The switch replaces all entries at once. These are not in the configuration and will be removed:\n\n"+strings.Join(lines, "\n"))
}

func importGlobal(req resource.ImportStateRequest, resp *resource.ImportStateResponse, name string) bool {
	if req.ID == importIDValue {
		return true
	}
	resp.Diagnostics.AddError("Invalid SNMP import ID", fmt.Sprintf("The import ID must be exactly %q because %s manages "+
		"settings that exist once per switch. Example: terraform import %s.this %s", importIDValue, name, name, importIDValue))
	return false
}

// name returns the validators of a name: the switch passes it to its CLI, which
// refuses white space and drops the entry without an error for a "?".
func name(length int) []validator.String {
	return []validator.String{
		stringvalidator.LengthBetween(1, length),
		stringvalidator.RegexMatches(regexp.MustCompile(`^[^\s?]+$`), "must not contain white space or ?"),
	}
}

// secretValidator checks a community or password. Unlike the validators of the
// library, it does not show the value in the error.
type secretValidator struct {
	min         int
	isCommunity bool
}

func (v secretValidator) Description(context.Context) string {
	if v.isCommunity {
		return "must have 1 to 32 characters and not contain white space, ?, @ or ::"
	}
	return fmt.Sprintf("must have %d to 32 characters and not contain white space or ?", v.min)
}

func (v secretValidator) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (v secretValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	if len(value) < v.min || len(value) > 32 || strings.ContainsFunc(value, unicode.IsSpace) || strings.Contains(value, "?") ||
		v.isCommunity && (strings.Contains(value, "@") || strings.Contains(value, "::")) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid secret", "The value "+v.Description(ctx)+". It is not shown because it is sensitive.")
	}
}

// receiverValidator checks the key of a trap receiver, "address:port". The
// switch identifies receivers by both.
type receiverValidator struct{}

func (receiverValidator) Description(context.Context) string {
	return "must be an IPv4 address and a port, for example 192.0.2.10:162"
}

func (v receiverValidator) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (v receiverValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	// The API fails with an internal error for IPv6 receivers.
	receiver, err := netip.ParseAddrPort(req.ConfigValue.ValueString())
	if err != nil || !receiver.Addr().Is4() || receiver.Port() == 0 || receiver.String() != req.ConfigValue.ValueString() {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid trap receiver", fmt.Sprintf("%q %s.", req.ConfigValue.ValueString(), v.Description(ctx)))
	}
}

// receiverKey returns the key of a trap receiver on the switch.
func receiverKey(entry snmpTrap) string {
	return net.JoinHostPort(entry.IPAddress.Address, strconv.FormatInt(entry.Port, 10))
}

// setReceiver sets the address and port of a trap receiver from its key.
func setReceiver(entry snmpTrap, key string) snmpTrap {
	receiver, _ := netip.ParseAddrPort(key) // validated by receiverValidator
	entry.IPAddress = snmpAddress{Type: "IPv4", Address: receiver.Addr().String()}
	entry.Port = int64(receiver.Port())
	return entry
}
