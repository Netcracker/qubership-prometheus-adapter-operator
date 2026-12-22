package controllers

import (
	"context"
	"testing"

	promv1 "github.com/Netcracker/qubership-prometheus-adapter-operator/api/v1"
	"github.com/Netcracker/qubership-prometheus-adapter-operator/controllers/config"
	"github.com/Netcracker/qubership-prometheus-adapter-operator/controllers/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const testResourceRules = `resourceRules:
  cpu:
    containerLabel: container
    containerQuery: container-cpu-query
    nodeQuery: node-cpu-query
    resources:
      overrides:
        namespace:
          resource: namespace
        node:
          resource: node
        pod:
          resource: pod
  window: 5m
`

func newResourceRulesConfigMap(data string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "prometheus-adapter-resource-rules", Namespace: testNamespace},
		Data:       map[string]string{"config.yaml": data},
	}
}

// startAdapter reconciles a CR that enables only custom metrics and marks the adapter Deployment as available.
func startAdapter(t *testing.T, objs ...client.Object) *PrometheusAdapterReconciler {
	resetControllerCfg()
	t.Cleanup(resetControllerCfg)

	cr := newTestCR()
	cr.Spec.EnableCustomMetrics = true
	r := newTestReconciler(t, append(objs, cr)...)
	_, err := reconcileAdapter(r)
	require.NoError(t, err)

	d := &appsv1.Deployment{}
	require.NoError(t, r.Client.Get(context.TODO(), client.ObjectKeyFromObject(cr), d))
	d.Status.AvailableReplicas = 1
	require.NoError(t, r.Client.Status().Update(context.TODO(), d))

	res, err := reconcileAdapter(r)
	require.NoError(t, err)
	require.Zero(t, res, "reconcile must get past the Deployment availability check")
	return r
}

// resetControllerConfig clears the process-wide controller state shared between tests.
func resetControllerCfg() {
	cfg := config.GetControllerConfig()
	cfg.Deactivate()
	cfg.SetActivatedBy(nil)
	cfg.SetCustomMetricRulesSelectors(config.EmptyLabelSelector)
	cfg.SetEnabledAdapters(false, false)
}

func reconcileAdapter(r *PrometheusAdapterReconciler) (ctrl.Result, error) {
	return r.Reconcile(context.TODO(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(newTestCR())})
}

func setResourceMetrics(t *testing.T, r *PrometheusAdapterReconciler, enabled bool) {
	cr := &promv1.PrometheusAdapter{}
	require.NoError(t, r.Client.Get(context.TODO(), client.ObjectKeyFromObject(newTestCR()), cr))
	cr.Spec.EnableResourceMetrics = enabled
	require.NoError(t, r.Client.Update(context.TODO(), cr))
}

func getAdapterConfigMap(t *testing.T, r *PrometheusAdapterReconciler) *corev1.ConfigMap {
	cm := &corev1.ConfigMap{}
	key := types.NamespacedName{Name: utils.PrometheusAdapterConfig, Namespace: testNamespace}
	require.NoError(t, r.Client.Get(context.TODO(), key, cm))
	return cm
}

func TestReconcileTogglesResourceRules(t *testing.T) {
	r := startAdapter(t, newResourceRulesConfigMap(testResourceRules))
	assert.NotContains(t, getAdapterConfigMap(t, r).Data["config.yaml"], "resourceRules")

	setResourceMetrics(t, r, true)
	_, err := reconcileAdapter(r)
	require.NoError(t, err)
	enabled := getAdapterConfigMap(t, r).Data["config.yaml"]
	assert.Contains(t, enabled, "nodeQuery: node-cpu-query")
	assert.Contains(t, enabled, "resource: node")
	assert.Contains(t, enabled, "window: 5m")

	setResourceMetrics(t, r, false)
	_, err = reconcileAdapter(r)
	require.NoError(t, err)
	assert.NotContains(t, getAdapterConfigMap(t, r).Data["config.yaml"], "resourceRules")
}

func TestReconcileUsesDefaultResourceRulesWithoutConfigMap(t *testing.T) {
	r := startAdapter(t)

	setResourceMetrics(t, r, true)
	_, err := reconcileAdapter(r)
	require.NoError(t, err)

	data := getAdapterConfigMap(t, r).Data["config.yaml"]
	assert.Contains(t, data, `node_cpu_seconds_total{<<.LabelMatchers>>,mode!="idle"}`)
	assert.Contains(t, data, "resource: node")
}

func TestReconcileKeepsConfigWhenResourceRulesAreInvalid(t *testing.T) {
	r := startAdapter(t, newResourceRulesConfigMap("resourceRules: invalid"))
	before := getAdapterConfigMap(t, r).Data

	setResourceMetrics(t, r, true)
	_, err := reconcileAdapter(r)

	require.Error(t, err)
	assert.Equal(t, before, getAdapterConfigMap(t, r).Data)
}

func TestReconcileRollsOutAdapterOnceAfterEnablingResourceMetrics(t *testing.T) {
	r := startAdapter(t, newResourceRulesConfigMap(testResourceRules))
	initial := deploymentChecksum(t, r)

	setResourceMetrics(t, r, true)
	_, err := reconcileAdapter(r)
	require.NoError(t, err)
	// In a cluster, the ConfigMap update from the previous reconcile triggers this one.
	_, err = reconcileAdapter(r)
	require.NoError(t, err)
	enabled := deploymentChecksum(t, r)
	assert.NotEqual(t, initial, enabled)

	_, err = reconcileAdapter(r)
	require.NoError(t, err)
	assert.Equal(t, enabled, deploymentChecksum(t, r))
}
