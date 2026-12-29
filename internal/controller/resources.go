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
	"fmt"
	"maps"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"

	todov1alpha1 "github.com/iori-sutani/todoapp-controller/api/v1alpha1"
)

// Todo API のコードと揃える約束の値。使う人が変えると壊れるので、spec には出さない。
const (
	containerName = "app"
	appPort       = 8080
	livenessPath  = "/healthz"
	readinessPath = "/readyz"

	passwordKey  = "POSTGRES_PASSWORD"
	jwtSecretKey = "JWT_SECRET"
)

// labelsFor は、Deployment が Pod に付け、Service が Pod を探すのに使うラベル。
// instance に TodoApp の名前を入れるので、TodoApp が2つあっても Pod が混ざらない。
func labelsFor(app *todov1alpha1.TodoApp) map[string]string {
	return map[string]string{
		"app.kubernetes.io/name":     "todoapp",
		"app.kubernetes.io/instance": app.Name,
	}
}

// setDeployment は、d を TodoApp の spec に合わせて書き換える（Step 2 の app.yaml の Deployment に当たる）。
//
// d.Spec を丸ごと置き換えず、決めたい項目だけを書く。API サーバーは、書かなかった項目にデフォルト値を入れて保存する。
// 丸ごと置き換えるとそれが消え、「違う」と判定されて、呼ばれるたびに無駄な Update をしてしまう。
func setDeployment(d *appsv1.Deployment, app *todov1alpha1.TodoApp) {
	labels := labelsFor(app)

	// API サーバーがデフォルトの 1 を入れるので、ふつうは nil にならない。nil でも panic しないようにしておく。
	d.Spec.Replicas = new(ptr.Deref(app.Spec.Replicas, 1))
	// selector は、作ったあとは変えられない。ラベルは TodoApp の名前だけで決まるので、いつも同じ値になる。
	d.Spec.Selector = &metav1.LabelSelector{MatchLabels: labels}

	if d.Spec.Template.Labels == nil {
		d.Spec.Template.Labels = map[string]string{}
	}
	// 足すだけにする。kubectl rollout restart などが template に書いたものを消さないため。
	maps.Copy(d.Spec.Template.Labels, labels)

	pod := &d.Spec.Template.Spec
	// アプリは SIGTERM のあと5秒待ち、Shutdown を最大20秒待つ。合計25秒より長くする。
	pod.TerminationGracePeriodSeconds = new(int64(30))

	// コンテナは1つだけ。今あるものを元にして、デフォルト値を残す。
	if len(pod.Containers) != 1 || pod.Containers[0].Name != containerName {
		pod.Containers = []corev1.Container{{Name: containerName}}
	}
	c := &pod.Containers[0]
	c.Image = app.Spec.Image
	c.ImagePullPolicy = corev1.PullIfNotPresent
	c.Ports = []corev1.ContainerPort{{ContainerPort: appPort, Protocol: corev1.ProtocolTCP}}
	c.Env = envFor(app)
	c.LivenessProbe = httpProbe(livenessPath, 10, 3)
	c.ReadinessProbe = httpProbe(readinessPath, 5, 2)
	c.Resources = corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("50m"),
			corev1.ResourceMemory: resource.MustParse("64Mi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse("256Mi"),
		},
	}
}

// setService は、s を書き換える。クラスタの中から「TodoApp の名前:8080」で届くようにする。
func setService(s *corev1.Service, app *todov1alpha1.TodoApp) {
	// NodePort にすると、TodoApp が2つあるとき番号がぶつかるので、クラスタの中だけに見せる。
	s.Spec.Type = corev1.ServiceTypeClusterIP
	s.Spec.Selector = labelsFor(app)
	s.Spec.Ports = []corev1.ServicePort{{
		Port:       appPort,
		TargetPort: intstr.FromInt32(appPort),
		Protocol:   corev1.ProtocolTCP,
	}}
}

// conditionAvailable は、頼まれた数の Pod がすべて Ready かを表す condition の種類。
const conditionAvailable = "Available"

// setStatus は、Deployment の状態をもとに app.Status を書き換える（API サーバーにはまだ送らない）。
func setStatus(app *todov1alpha1.TodoApp, d *appsv1.Deployment) {
	want, ready := ptr.Deref(d.Spec.Replicas, 1), d.Status.ReadyReplicas
	app.Status.ReadyReplicas = ready

	condition := metav1.Condition{
		Type:    conditionAvailable,
		Status:  metav1.ConditionTrue,
		Reason:  "AllReplicasReady",
		Message: fmt.Sprintf("%d個の Pod のうち%d個が Ready です", want, ready),
		// どの版の spec を見て書いたか。metadata.generation より小さければ、まだ新しい spec を見ていない。
		ObservedGeneration: app.Generation,
	}
	if ready < want {
		condition.Status = metav1.ConditionFalse
		condition.Reason = "ReplicasNotReady"
		// Secret を読む権限を持たないので、原因までは書けない。調べ方だけを伝える。
		condition.Message += "。続くときは kubectl describe pod で原因を確かめてください"
	}
	// 同じ種類の condition があれば書き換える。lastTransitionTime は、True と False が入れ替わったときだけ変わる。
	meta.SetStatusCondition(&app.Status.Conditions, condition)
}

// setFailedStatus は、Deployment や Service を合わせられなかった理由を app.Status に書く。
// readyReplicas は変えない。今の数を確かめられていないので、最後に分かっていた値のままにする。
func setFailedStatus(app *todov1alpha1.TodoApp, err error) {
	meta.SetStatusCondition(&app.Status.Conditions, metav1.Condition{
		Type:               conditionAvailable,
		Status:             metav1.ConditionFalse,
		Reason:             "ReconcileFailed",
		Message:            err.Error(),
		ObservedGeneration: app.Generation,
	})
}

// envFor は、アプリに渡す環境変数。
// パスワードと JWT の鍵は、値ではなく「どの Secret のどのキーか」だけを書く。値を読むのは kubelet なので、
// Controller に Secret を読む権限は要らない。
func envFor(app *todov1alpha1.TodoApp) []corev1.EnvVar {
	db := app.Spec.Database
	return []corev1.EnvVar{
		// $(名前) で参照できるのは前に書いた変数だけなので、DATABASE_URL より先に置く。
		secretEnv(passwordKey, app.Spec.SecretName),
		{
			Name: "DATABASE_URL",
			Value: fmt.Sprintf("host=%s port=%d user=%s password=$(%s) dbname=%s sslmode=disable",
				db.Host, db.Port, db.User, passwordKey, db.Name),
		},
		secretEnv(jwtSecretKey, app.Spec.SecretName),
	}
}

// secretEnv は、Secret の key の値を、同じ名前の環境変数に入れる。
func secretEnv(key, secretName string) corev1.EnvVar {
	return corev1.EnvVar{
		Name: key,
		ValueFrom: &corev1.EnvVarSource{
			SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: secretName},
				Key:                  key,
			},
		},
	}
}

// httpProbe は、アプリに HTTP で問い合わせる probe。
// 丸ごと作り直すので、API サーバーが入れるデフォルト値（Scheme と SuccessThreshold）もここに書いておく。
func httpProbe(path string, periodSeconds, failureThreshold int32) *corev1.Probe {
	return &corev1.Probe{
		ProbeHandler: corev1.ProbeHandler{
			HTTPGet: &corev1.HTTPGetAction{
				Path:   path,
				Port:   intstr.FromInt32(appPort),
				Scheme: corev1.URISchemeHTTP,
			},
		},
		PeriodSeconds:    periodSeconds,
		TimeoutSeconds:   1,
		SuccessThreshold: 1,
		FailureThreshold: failureThreshold,
	}
}
