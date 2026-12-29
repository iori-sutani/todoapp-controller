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

package controller

import (
	"context"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	todov1alpha1 "github.com/iori-sutani/todoapp-controller/api/v1alpha1"
)

// TodoAppReconciler は、TodoApp の spec に合わせて Deployment と Service を保つ。
type TodoAppReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=todo.example.com,resources=todoapps,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=todo.example.com,resources=todoapps/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=todo.example.com,resources=todoapps/finalizers,verbs=update
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;create;update
// +kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch;create;update

// Reconcile は「なければ作る、違えば直す、同じなら何もしない」を行う。
// req に入っているのは TodoApp の namespace と名前だけで、何が起きたかは分からない。
// だから、どのきっかけで呼ばれても、毎回今の状態を見て spec と比べる。
func (r *TodoAppReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var app todov1alpha1.TodoApp
	if err := r.Get(ctx, req.NamespacedName, &app); err != nil {
		// TodoApp がもうないなら、することはない。Deployment と Service はガベージコレクターが消す。
		// それ以外のエラーは返す。返すと、controller-runtime が間隔を空けてリトライする。
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !app.DeletionTimestamp.IsZero() {
		// 削除の途中。ここで作り直すと、ガベージコレクターと逆のことをしてしまう。
		return ctrl.Result{}, nil
	}

	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
	if err := r.apply(ctx, &app, deployment, func() { setDeployment(deployment, &app) }); err != nil {
		return ctrl.Result{}, fmt.Errorf("deployment を合わせられません: %w", err)
	}

	service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}}
	if err := r.apply(ctx, &app, service, func() { setService(service, &app) }); err != nil {
		return ctrl.Result{}, fmt.Errorf("service を合わせられません: %w", err)
	}

	return ctrl.Result{}, nil
}

// apply は、obj を set で決めた形に合わせ、持ち主として app を書く。
//
// CreateOrUpdate は、今の obj を読み（なければ空のまま）、渡した関数で書き換え、
// なければ Create、読んだときと違えば Update、同じなら何もしない。
func (r *TodoAppReconciler) apply(ctx context.Context, app *todov1alpha1.TodoApp, obj client.Object, set func()) error {
	result, err := controllerutil.CreateOrUpdate(ctx, r.Client, obj, func() error {
		// 同じ名前のものがすでにあり、この TodoApp のものでなければ、触らずにエラーにする。
		// 例：手で作った db という Service があるところに、db という名前の TodoApp を作ると、
		// Service の selector を書き換えて、転送先を変えてしまう。
		// （Deployment の selector は変えられないので、ラベルが違えば API サーバーが更新を断る）
		exists := obj.GetResourceVersion() != ""
		if exists && !metav1.IsControlledBy(obj, app) {
			return fmt.Errorf("%s は、この TodoApp が作ったものではありません", obj.GetName())
		}
		set()
		return controllerutil.SetControllerReference(app, obj, r.Scheme)
	})
	if err != nil {
		return err
	}
	if result != controllerutil.OperationResultNone {
		logf.FromContext(ctx).Info("合わせました", "type", fmt.Sprintf("%T", obj), "result", result)
	}
	return nil
}

// SetupWithManager は、何が変わったら Reconcile を呼ぶかを決める。
func (r *TodoAppReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&todov1alpha1.TodoApp{}).
		// Deployment と Service の変化（手で消された、書き換えられたなど）も知らせてもらう。
		// OwnerReference を見て、持ち主の TodoApp の名前で Reconcile を呼ぶ。
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Named("todoapp").
		Complete(r)
}
