/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// TodoAppSpec は、使う人が書く「こうなってほしい」状態。
// 使う人が変えたい値だけを置く。ポート 8080 や /healthz・/readyz の probe は
// Todo API のコードと揃える約束なので、ここには出さず Controller に固定する。
type TodoAppSpec struct {
	// replicas は Todo API の Pod の数。省略すると 1。
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:default=1
	// +optional
	Replicas *int32 `json:"replicas,omitempty"`

	// image は Todo API のコンテナイメージ（例：todo-api:dev）。
	// +kubebuilder:validation:MinLength=1
	// +required
	Image string `json:"image"`

	// database は、すでにある PostgreSQL の接続先。Controller は DB を作らない。
	// TodoApp ごとに別の DB を指すことで、データが混ざらないようにする。
	// +required
	Database DatabaseSpec `json:"database"`

	// secretName は、同じ namespace にある Secret の名前。
	// その Secret には POSTGRES_PASSWORD と JWT_SECRET のキーが必要。
	// パスワードの値そのものは spec に書かない（TodoApp を読める人全員に見えてしまい、RBAC で分けられないため）。
	// +kubebuilder:validation:MinLength=1
	// +required
	SecretName string `json:"secretName"`
}

// DatabaseSpec は PostgreSQL の接続先。パスワードは SecretName の Secret から読む。
type DatabaseSpec struct {
	// host は DB の Service 名など（例：db）。
	// +kubebuilder:validation:MinLength=1
	// +required
	Host string `json:"host"`

	// port は DB のポート。省略すると 5432。
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +kubebuilder:default=5432
	// +optional
	Port int32 `json:"port,omitempty"`

	// user は DB のユーザー名。
	// +kubebuilder:validation:MinLength=1
	// +required
	User string `json:"user"`

	// name は DB の名前。
	// +kubebuilder:validation:MinLength=1
	// +required
	Name string `json:"name"`
}

// TodoAppStatus は、Controller が書く「今こうなっている」状態。
// +kubebuilder:subresource:status により /status からしか書けないので、
// 使う人の kubectl apply とは書き換え合わない。
type TodoAppStatus struct {
	// readyReplicas は、Ready（/readyz が 200）になっている Todo API の Pod の数。
	// Controller が Deployment の status から写す。
	// +optional
	ReadyReplicas int32 `json:"readyReplicas"` // omitempty を付けると、0 のとき kubectl get の READY が空欄になる

	// conditions は、TodoApp の状態を種類ごとに表す。今は Available だけ。
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Replicas",type=integer,JSONPath=`.spec.replicas`
// +kubebuilder:printcolumn:name="Ready",type=integer,JSONPath=`.status.readyReplicas`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// TodoApp is the Schema for the todoapps API
type TodoApp struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of TodoApp
	// +required
	Spec TodoAppSpec `json:"spec"`

	// status defines the observed state of TodoApp
	// +optional
	Status TodoAppStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// TodoAppList contains a list of TodoApp
type TodoAppList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []TodoApp `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &TodoApp{}, &TodoAppList{})
		return nil
	})
}
