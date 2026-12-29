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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	todov1alpha1 "github.com/iori-sutani/todoapp-controller/api/v1alpha1"
)

// envtest で動くのは API サーバーと etcd だけ。Deployment コントローラーもガベージコレクターもいないので、
// Pod は作られず、TodoApp を消しても Deployment は残る。ここでは自作の Controller がすることだけを確かめる。
var _ = Describe("TodoApp Controller", func() {
	var (
		namespace string
		app       *todov1alpha1.TodoApp
		r         *TodoAppReconciler
	)

	// テストごとに新しい namespace を使い、前のテストで残ったものとまざらないようにする。
	BeforeEach(func() {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "todoapp-test-"}}
		Expect(k8sClient.Create(ctx, ns)).To(Succeed())
		namespace = ns.Name

		app = &todov1alpha1.TodoApp{
			ObjectMeta: metav1.ObjectMeta{Name: "shop-a", Namespace: namespace},
			Spec: todov1alpha1.TodoAppSpec{
				Replicas:   new(int32(2)),
				Image:      "todo-api:dev",
				Database:   todov1alpha1.DatabaseSpec{Host: "db", User: "postgres", Name: "todo_db"},
				SecretName: "todo-secret",
			},
		}
		Expect(k8sClient.Create(ctx, app)).To(Succeed())
		r = &TodoAppReconciler{Client: k8sClient, Scheme: scheme.Scheme}
	})

	reconcileApp := func() error {
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(app)})
		return err
	}
	getDeployment := func(g Gomega) *appsv1.Deployment {
		d := &appsv1.Deployment{}
		g.Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(app), d)).To(Succeed())
		return d
	}
	getService := func(g Gomega) *corev1.Service {
		s := &corev1.Service{}
		g.Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(app), s)).To(Succeed())
		return s
	}

	It("なければ Deployment と Service を作り、持ち主を書く", func() {
		Expect(reconcileApp()).To(Succeed())

		d := getDeployment(Default)
		Expect(*d.Spec.Replicas).To(Equal(int32(2)))
		Expect(metav1.IsControlledBy(d, app)).To(BeTrue())
		c := d.Spec.Template.Spec.Containers[0]
		Expect(c.Image).To(Equal("todo-api:dev"))
		Expect(c.LivenessProbe.HTTPGet.Path).To(Equal("/healthz"))
		Expect(c.ReadinessProbe.HTTPGet.Path).To(Equal("/readyz"))
		// パスワードは DATABASE_URL より前にないと、$(...) が文字のまま残る。
		Expect(c.Env[0].Name).To(Equal("POSTGRES_PASSWORD"))
		Expect(c.Env[0].ValueFrom.SecretKeyRef.Name).To(Equal("todo-secret"))
		Expect(c.Env[1].Value).To(Equal(
			"host=db port=5432 user=postgres password=$(POSTGRES_PASSWORD) dbname=todo_db sslmode=disable"))

		s := getService(Default)
		Expect(metav1.IsControlledBy(s, app)).To(BeTrue())
		// Service の selector が Pod のラベルと違うと、どこにも届かない。
		Expect(s.Spec.Selector).To(Equal(d.Spec.Template.Labels))
	})

	It("同じなら、何度呼ばれても Update を送らない", func() {
		Expect(reconcileApp()).To(Succeed())

		// 中身が同じ Update は resourceVersion を変えないので、resourceVersion を見ても気づけない。
		// Create と Update（status も）が呼ばれたら失敗する client に差し替えて確かめる。
		r.Client = noWriteClient{k8sClient}
		Expect(reconcileApp()).To(Succeed())
	})

	It("Deployment の status を写し、数がそろったら Available を True にする", func() {
		getStatus := func() todov1alpha1.TodoAppStatus {
			got := &todov1alpha1.TodoApp{}
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(app), got)).To(Succeed())
			return got.Status
		}
		// envtest には Deployment コントローラーがいないので、代わりにテストが Deployment の status を書く。
		setReady := func(n int32) {
			d := getDeployment(Default)
			d.Status.Replicas, d.Status.ReadyReplicas = 2, n
			Expect(k8sClient.Status().Update(ctx, d)).To(Succeed())
			Expect(reconcileApp()).To(Succeed())
		}

		Expect(reconcileApp()).To(Succeed())
		status := getStatus()
		Expect(status.ReadyReplicas).To(BeZero())
		Expect(meta.IsStatusConditionFalse(status.Conditions, "Available")).To(BeTrue())
		Expect(status.Conditions[0].Message).To(ContainSubstring("2個の Pod のうち0個が Ready"))

		setReady(1)
		Expect(getStatus().ReadyReplicas).To(Equal(int32(1)))
		Expect(meta.IsStatusConditionFalse(getStatus().Conditions, "Available")).To(BeTrue())

		setReady(2)
		Expect(getStatus().ReadyReplicas).To(Equal(int32(2)))
		Expect(meta.IsStatusConditionTrue(getStatus().Conditions, "Available")).To(BeTrue())

		setReady(0)
		Expect(getStatus().ReadyReplicas).To(BeZero())
		Expect(meta.IsStatusConditionFalse(getStatus().Conditions, "Available")).To(BeTrue())
	})

	It("spec が変わったら Deployment を直す", func() {
		Expect(reconcileApp()).To(Succeed())

		// Reconcile が status を書いて resourceVersion が進んだので、読み直す。古いまま Update すると断られる。
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(app), app)).To(Succeed())
		app.Spec.Replicas = new(int32(0))
		app.Spec.Image = "todo-api:v2"
		Expect(k8sClient.Update(ctx, app)).To(Succeed())
		Expect(reconcileApp()).To(Succeed())

		d := getDeployment(Default)
		Expect(*d.Spec.Replicas).To(Equal(int32(0)))
		Expect(d.Spec.Template.Spec.Containers[0].Image).To(Equal("todo-api:v2"))
	})

	It("自分が作ったものではない Deployment には触らず、理由を status に書く", func() {
		labels := map[string]string{"app": "db"}
		other := &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: namespace},
			Spec: appsv1.DeploymentSpec{
				Selector: &metav1.LabelSelector{MatchLabels: labels},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: labels},
					Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "postgres", Image: "postgres:16"}}},
				},
			},
		}
		Expect(k8sClient.Create(ctx, other)).To(Succeed())

		Expect(reconcileApp()).To(MatchError(ContainSubstring("この TodoApp が作ったものではありません")))
		Expect(getDeployment(Default).Spec.Template.Spec.Containers[0].Image).To(Equal("postgres:16"))

		got := &todov1alpha1.TodoApp{}
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(app), got)).To(Succeed())
		available := meta.FindStatusCondition(got.Status.Conditions, "Available")
		Expect(available).NotTo(BeNil())
		Expect(available.Status).To(Equal(metav1.ConditionFalse))
		Expect(available.Reason).To(Equal("ReconcileFailed"))
		Expect(available.Message).To(ContainSubstring("この TodoApp が作ったものではありません"))

		By("ぶつかっていた Deployment がなくなれば、次の Reconcile で失敗の表示も消える")
		Expect(k8sClient.Delete(ctx, other)).To(Succeed())
		Expect(reconcileApp()).To(Succeed())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(app), got)).To(Succeed())
		Expect(meta.FindStatusCondition(got.Status.Conditions, "Available").Reason).To(Equal("ReplicasNotReady"))
	})

	It("キャッシュが古かっただけのエラーは、status に書かずにリトライに任せる", func() {
		r.Client = alreadyExistsClient{k8sClient}
		Expect(apierrors.IsAlreadyExists(reconcileApp())).To(BeTrue())

		got := &todov1alpha1.TodoApp{}
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(app), got)).To(Succeed())
		Expect(got.Status.Conditions).To(BeEmpty())
	})

	It("TodoApp がなければ、エラーにせず何もしない", func() {
		Expect(k8sClient.Delete(ctx, app)).To(Succeed())
		Expect(reconcileApp()).To(Succeed())
	})

	// ここだけは Reconcile を直接呼ばず、Manager を動かす。watch（For と Owns）から呼ばれることを確かめるため。
	It("Deployment を消されたり書き換えられたりしたら、知らせを受けて元に戻す", func() {
		mgr, err := ctrl.NewManager(cfg, ctrl.Options{
			Scheme:  scheme.Scheme,
			Metrics: metricsserver.Options{BindAddress: "0"},
			// ほかのテストの TodoApp には触らないように、この namespace だけを見る。
			Cache: cache.Options{DefaultNamespaces: map[string]cache.Config{namespace: {}}},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect((&TodoAppReconciler{Client: mgr.GetClient(), Scheme: mgr.GetScheme()}).SetupWithManager(mgr)).To(Succeed())
		go func() {
			defer GinkgoRecover()
			Expect(mgr.Start(ctx)).To(Succeed())
		}()

		const timeout = 10 * time.Second
		var first *appsv1.Deployment
		Eventually(func(g Gomega) {
			first = getDeployment(g)
			getService(g)
		}, timeout).Should(Succeed())

		By("Deployment の status だけを変える（Pod が Ready になったときに当たる）")
		first.Status.Replicas, first.Status.ReadyReplicas = 2, 2
		Expect(k8sClient.Status().Update(ctx, first)).To(Succeed())
		Eventually(func(g Gomega) {
			got := &todov1alpha1.TodoApp{}
			g.Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(app), got)).To(Succeed())
			g.Expect(got.Status.ReadyReplicas).To(Equal(int32(2)))
		}, timeout).Should(Succeed())

		By("Deployment を消す")
		Expect(k8sClient.Delete(ctx, first)).To(Succeed())
		Eventually(func(g Gomega) {
			g.Expect(getDeployment(g).UID).NotTo(Equal(first.UID))
		}, timeout).Should(Succeed())

		By("kubectl scale のように、replicas を直接 5 にする")
		d := getDeployment(Default)
		patch := client.MergeFrom(d.DeepCopy())
		d.Spec.Replicas = new(int32(5))
		Expect(k8sClient.Patch(ctx, d, patch)).To(Succeed())
		Eventually(func(g Gomega) {
			g.Expect(*getDeployment(g).Spec.Replicas).To(Equal(int32(2)))
		}, timeout).Should(Succeed())

		By("Service を消す")
		s := getService(Default)
		Expect(k8sClient.Delete(ctx, s)).To(Succeed())
		Eventually(func(g Gomega) {
			g.Expect(getService(g).UID).NotTo(Equal(s.UID))
		}, timeout).Should(Succeed())
	})
})

// alreadyExistsClient は、Create すると「もうある」と断られる client。キャッシュが古いときと同じ動きをする。
type alreadyExistsClient struct{ client.Client }

func (alreadyExistsClient) Create(_ context.Context, obj client.Object, _ ...client.CreateOption) error {
	return apierrors.NewAlreadyExists(schema.GroupResource{Group: "apps", Resource: "deployments"}, obj.GetName())
}

// noWriteClient は、Create と Update（status も）が呼ばれたらエラーを返す client。
type noWriteClient struct{ client.Client }

func (noWriteClient) Create(_ context.Context, obj client.Object, _ ...client.CreateOption) error {
	return fmt.Errorf("Create が呼ばれました: %T", obj)
}

func (noWriteClient) Update(_ context.Context, obj client.Object, _ ...client.UpdateOption) error {
	return fmt.Errorf("Update が呼ばれました: %T", obj)
}

func (c noWriteClient) Status() client.SubResourceWriter {
	return noWriteStatus{c.Client.Status()}
}

type noWriteStatus struct{ client.SubResourceWriter }

func (noWriteStatus) Update(_ context.Context, obj client.Object, _ ...client.SubResourceUpdateOption) error {
	return fmt.Errorf("status の Update が呼ばれました: %T", obj)
}
