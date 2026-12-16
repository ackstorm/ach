// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// CallQuota is a daily call limit. The day is the UTC calendar day.
type CallQuota struct {
	// CallsPerDay is the number of calls admitted per UTC day.
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Minimum=1
	CallsPerDay int64 `json:"callsPerDay"`
}

// BackendQuotaSpec caps the calls the forwarder admits to one MCP server or
// A2A agent from callers with an ACH key. A call is an MCP tools/call, an A2A
// message/send or message/stream (SendMessage, SendStreamingMessage), or a
// /v1 request for one of Models. A refused call is answered 429.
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
// +kubebuilder:validation:XValidation:rule="has(self.spec.perUser) || has(self.spec.total)",message="set perUser, total or both"
// +kubebuilder:validation:XValidation:rule="!has(self.spec.models) || self.spec.target.kind == 'A2AAgent'",message="models is only valid for A2AAgent targets"
// +kubebuilder:printcolumn:name="Target-Kind",type=string,JSONPath=".spec.target.kind"
// +kubebuilder:printcolumn:name="Target-Name",type=string,JSONPath=".spec.target.name"
// +kubebuilder:printcolumn:name="Per-User",type=integer,JSONPath=".spec.perUser.callsPerDay"
// +kubebuilder:printcolumn:name="Total",type=integer,JSONPath=".spec.total.callsPerDay"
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
