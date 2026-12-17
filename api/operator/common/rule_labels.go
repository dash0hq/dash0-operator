// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package common

// RuleLabels are the labels of a SignalControl rule. Each label is 1 to 128 characters of letters, digits, ".", "_",
// ":", "/", "=" and "-", and starts and ends with a letter or digit. Labels are case-sensitive, "key:value" is a
// convention only. A rule has at most 32 labels, each at most once.
//
// +kubebuilder:validation:MaxItems=32
// +kubebuilder:validation:items:MinLength=1
// +kubebuilder:validation:items:MaxLength=128
// +kubebuilder:validation:items:Pattern=`^[A-Za-z0-9]([A-Za-z0-9._:/=-]{0,126}[A-Za-z0-9])?$`
// +listType=set
type RuleLabels []string
