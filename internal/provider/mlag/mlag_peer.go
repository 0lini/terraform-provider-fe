// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

// Package mlag manages the SMLTs of a cluster, the ports of its MLAG peer, and
// reads the state of that peer: the virtual IST (vIST) between the two
// switches. The settings of the vIST are managed by fe_isis_global_settings,
// in package spbm.
package mlag

// peerPath is the only peer Fabric Engine supports.
const peerPath = "/v0/configuration/mlag/peers/Default"
