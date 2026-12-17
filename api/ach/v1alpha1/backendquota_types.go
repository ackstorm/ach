// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// CallQuota is a call limit per calendar window in UTC.
type CallQuota struct {
	// Calls is the number of calls admitted per Period.
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Minimum=1
	Calls int64 `json:"calls"`

	// Period is the window: day resets at 00:00 UTC, week on Monday 00:00
	// UTC, month on the 1st of the month 00:00 UTC.
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Enum=day;week;month
	Period string `json:"period"`
}

// TeamCallQuota is the call pool of one team.
type TeamCallQuota struct {
	// Team is the team alias, the one budgets use: a caller counts against
	// the pool of their primary team.
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Team string `json:"team"`

	CallQuota `json:",inline"`
}

// BackendQuotaSpec caps the calls the forwarder admits to one MCP server or
// A2A agent from callers with an ACH key. A call is an MCP tools/call, an A2A
// message/send or message/stream (SendMessage, SendStreamingMessage), or a
// /v1 request for one of Models. Every limit that applies to the caller is
// checked; a call past one is answered 429.
type BackendQuotaSpec struct {
	// Target is the route the quota counts: /mcp/<name> or /a2a/<name>.
	//
	// +kubebuilder:validation:Required
	Target BackendTargetRef `json:"target"`

	// Models are the LiteLLM model names that reach the same A2A agent through
	// /v1 (for example agent.codex). Their calls count against the same limits.
	//
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:MinLength=1
	Models []string `json:"models,omitempty"`

	// PerUser limits each person, counted by the key owner's e-mail (an ek_
	// counts against its owner).
	//
	// +optional
	PerUser *CallQuota `json:"perUser,omitempty"`

	// PerTeam limits the calls of each listed team's members together. A
	// caller counts against their primary team's entry, the team their spend
	// counts toward; a caller whose primary team is not listed has none.
	//
	// +optional
	// +listType=map
	// +listMapKey=team
	// +kubebuilder:validation:MaxItems=64
	PerTeam []TeamCallQuota `json:"perTeam,omitempty"`

	// Total limits all callers together.
	//
	// +optional
	Total *CallQuota `json:"total,omitempty"`
}

// BackendQuotaStatus is the observed state of a BackendQuota.
type BackendQuotaStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Conditions carries Synced=False/NameConflict when another BackendQuota
	// with an alphabetically earlier name claims the same target or model;
	// the forwarder applies that one for the shared key.
	//
	// +optional
	// +patchMergeKey=type
	// +patchStrategy=merge
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=bq
// +kubebuilder:validation:XValidation:rule="has(self.spec.perUser) || has(self.spec.perTeam) || has(self.spec.total)",message="set perUser, perTeam or total"
// +kubebuilder:validation:XValidation:rule="!has(self.spec.models) || self.spec.target.kind == 'A2AAgent'",message="models is only valid for A2AAgent targets"
// +kubebuilder:printcolumn:name="Target-Kind",type=string,JSONPath=".spec.target.kind"
// +kubebuilder:printcolumn:name="Target-Name",type=string,JSONPath=".spec.target.name"
// +kubebuilder:printcolumn:name="Per-User",type=integer,JSONPath=".spec.perUser.calls"
// +kubebuilder:printcolumn:name="Per-User-Period",type=string,JSONPath=".spec.perUser.period"
// +kubebuilder:printcolumn:name="Total",type=integer,JSONPath=".spec.total.calls"
// +kubebuilder:printcolumn:name="Total-Period",type=string,JSONPath=".spec.total.period"
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"

// BackendQuota is the Schema for the backendquotas API.
type BackendQuota struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   BackendQuotaSpec   `json:"spec,omitempty"`
	Status BackendQuotaStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// BackendQuotaList contains a list of BackendQuota.
type BackendQuotaList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []BackendQuota `json:"items"`
}

func init() {
	SchemeBuilder.Register(&BackendQuota{}, &BackendQuotaList{})
}
