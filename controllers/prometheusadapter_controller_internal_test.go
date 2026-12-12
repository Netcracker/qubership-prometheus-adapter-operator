package controllers

import (
	"context"
	"testing"

	promv1 "github.com/Netcracker/qubership-prometheus-adapter-operator/api/v1"
	"github.com/Netcracker/qubership-prometheus-adapter-operator/controllers/utils"
	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const testNamespace = "monitoring"

func newTestReconciler(t *testing.T, objs ...client.Object) *PrometheusAdapterReconciler {
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, promv1.AddToScheme(scheme))
	return &PrometheusAdapterReconciler{
		Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build(),
		Log:    logr.Discard(),
		Scheme: scheme,
	}
}

func newTestCR() *promv1.PrometheusAdapter {
	return &promv1.PrometheusAdapter{
		ObjectMeta: metav1.ObjectMeta{Name: "prometheus-adapter", Namespace: testNamespace, UID: "test-uid"},
		Spec: promv1.PrometheusAdapterSpec{
			Image:         "prometheus-adapter:v0.12.0",
			PrometheusURL: "http://prometheus:9090",
		},
	}
}

func newAdapterConfigMap(data string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: utils.PrometheusAdapterConfig, Namespace: testNamespace},
		Data:       map[string]string{"config.yaml": data},
	}
}

func deploymentChecksum(t *testing.T, r *PrometheusAdapterReconciler) string {
	d := &appsv1.Deployment{}
	key := types.NamespacedName{Name: "prometheus-adapter", Namespace: testNamespace}
	require.NoError(t, r.Client.Get(context.TODO(), key, d))
	return d.Spec.Template.Annotations[utils.ConfigChecksumAnnotation]
}

func TestHandleDeploymentSetsConfigChecksum(t *testing.T) {
	cr := newTestCR()
	cm := newAdapterConfigMap("rules: []")
	r := newTestReconciler(t, cr, cm)

	require.NoError(t, r.handleDeployment(cr))

	want, err := utils.ConfigChecksum(cm.Data)
	require.NoError(t, err)
	assert.Equal(t, want, deploymentChecksum(t, r))
}

func TestHandleDeploymentChangesChecksumOnlyWhenConfigDataChanges(t *testing.T) {
	cr := newTestCR()
	cm := newAdapterConfigMap("rules: []")
	r := newTestReconciler(t, cr, cm)
	require.NoError(t, r.handleDeployment(cr))
	initial := deploymentChecksum(t, r)

	// A labels-only update keeps the pod template unchanged, so no rollout happens.
	require.NoError(t, r.Client.Get(context.TODO(), client.ObjectKeyFromObject(cm), cm))
	cm.Labels = map[string]string{"app.kubernetes.io/version": "v0.12.0"}
	require.NoError(t, r.Client.Update(context.TODO(), cm))
	require.NoError(t, r.handleDeployment(cr))
	assert.Equal(t, initial, deploymentChecksum(t, r))

	// A data update changes the pod template, which rolls the adapter out.
	cm.Data["config.yaml"] = "rules: [changed]"
	require.NoError(t, r.Client.Update(context.TODO(), cm))
	require.NoError(t, r.handleDeployment(cr))
	assert.NotEqual(t, initial, deploymentChecksum(t, r))
}

func TestHandleDeploymentFailsWithoutConfigMap(t *testing.T) {
	cr := newTestCR()
	r := newTestReconciler(t, cr)

	assert.Error(t, r.handleDeployment(cr))
}
