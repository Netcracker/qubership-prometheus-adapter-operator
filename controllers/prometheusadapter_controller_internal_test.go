package controllers

import (
	"context"
	"strings"
	"sync"
	"testing"

	promv1 "github.com/Netcracker/qubership-prometheus-adapter-operator/api/v1"
	"github.com/Netcracker/qubership-prometheus-adapter-operator/controllers/config"
	"github.com/Netcracker/qubership-prometheus-adapter-operator/controllers/utils"
	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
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

	mustHandleDeployment(t, r, cr)

	want, err := utils.ConfigChecksum(cm.Data)
	require.NoError(t, err)
	assert.Equal(t, want, deploymentChecksum(t, r))
}

func TestHandleDeploymentChangesChecksumOnlyWhenConfigDataChanges(t *testing.T) {
	cr := newTestCR()
	cm := newAdapterConfigMap("rules: []")
	r := newTestReconciler(t, cr, cm)
	mustHandleDeployment(t, r, cr)
	initial := deploymentChecksum(t, r)

	// A labels-only update keeps the pod template unchanged, so no rollout happens.
	require.NoError(t, r.Client.Get(context.TODO(), client.ObjectKeyFromObject(cm), cm))
	cm.Labels = map[string]string{"app.kubernetes.io/version": "v0.12.0"}
	require.NoError(t, r.Client.Update(context.TODO(), cm))
	mustHandleDeployment(t, r, cr)
	assert.Equal(t, initial, deploymentChecksum(t, r))

	// A data update changes the pod template, which rolls the adapter out.
	cm.Data["config.yaml"] = "rules: [changed]"
	require.NoError(t, r.Client.Update(context.TODO(), cm))
	mustHandleDeployment(t, r, cr)
	assert.NotEqual(t, initial, deploymentChecksum(t, r))
}

func TestHandleDeploymentFailsWithoutConfigMap(t *testing.T) {
	cr := newTestCR()
	r := newTestReconciler(t, cr)

	_, err := r.handleDeployment(cr)
	assert.Error(t, err)
}

func TestHandleDeploymentUpdatesStrategyOfExistingDeployment(t *testing.T) {
	cr := newTestCR()
	existing := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "prometheus-adapter", Namespace: testNamespace},
		Spec:       appsv1.DeploymentSpec{Strategy: appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}},
	}
	r := newTestReconciler(t, cr, newAdapterConfigMap("rules: []"), existing)

	mustHandleDeployment(t, r, cr)

	d := &appsv1.Deployment{}
	require.NoError(t, r.Client.Get(context.TODO(), client.ObjectKeyFromObject(existing), d))
	assert.Equal(t, appsv1.RollingUpdateDeploymentStrategyType, d.Spec.Strategy.Type)
	require.NotNil(t, d.Spec.Strategy.RollingUpdate)
	assert.Equal(t, 0, d.Spec.Strategy.RollingUpdate.MaxUnavailable.IntValue())
	assert.Equal(t, 1, d.Spec.Strategy.RollingUpdate.MaxSurge.IntValue())
}

func TestDeploymentRolloutStatus(t *testing.T) {
	deployment := func(generation, observed int64, replicas *int32, total, updated int32, conds ...appsv1.DeploymentCondition) *appsv1.Deployment {
		return &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Generation: generation},
			Spec:       appsv1.DeploymentSpec{Replicas: replicas},
			Status: appsv1.DeploymentStatus{
				ObservedGeneration: observed,
				Replicas:           total,
				UpdatedReplicas:    updated,
				Conditions:         conds,
			},
		}
	}
	deadline := appsv1.DeploymentCondition{
		Type:    appsv1.DeploymentProgressing,
		Reason:  ProgressDeadlineExceededReason,
		Message: "ReplicaSet has timed out progressing.",
	}

	tests := []struct {
		name          string
		d             *appsv1.Deployment
		done, stalled bool
	}{
		{"complete", deployment(2, 2, int32Ptr(2), 2, 2), true, false},
		{"default replica count", deployment(1, 1, nil, 1, 1), true, false},
		{"new template not observed", deployment(3, 2, int32Ptr(2), 2, 2), false, false},
		{"new pod not started", deployment(2, 2, int32Ptr(1), 2, 0), false, false},
		{"old pod still running", deployment(2, 2, int32Ptr(1), 2, 1), false, false},
		{"progress deadline exceeded", deployment(2, 2, int32Ptr(1), 2, 1, deadline), false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			done, stalled, msg := deploymentRolloutStatus(tt.d, tt.d.Generation)
			assert.Equal(t, tt.done, done)
			assert.Equal(t, tt.stalled, stalled)
			assert.Equal(t, tt.done, msg == "", "an unfinished rollout explains why")
		})
	}
}

func TestCheckDeploymentRolloutWithoutDeployment(t *testing.T) {
	cr := newTestCR()
	r := newTestReconciler(t, cr)

	done, stalled, msg := r.checkDeploymentRollout(cr, 0)
	assert.False(t, done)
	assert.False(t, stalled)
	assert.Contains(t, msg, "cannot read Deployment")
}

// resetControllerConfig clears the shared controller config that Reconcile reads and writes.
func resetControllerConfig(t *testing.T) {
	t.Helper()
	cfg := config.GetControllerConfig()
	reset := func() {
		cfg.Deactivate()
		cfg.SetActivatedBy(nil)
		cfg.SetCustomMetricRulesSelectors(config.EmptyLabelSelector)
		cfg.SetEnabledAdapters(false, false)
	}
	reset()
	t.Cleanup(reset)
}

func newReconcilerWithInterceptor(t *testing.T, funcs interceptor.Funcs, objs ...client.Object) *PrometheusAdapterReconciler {
	t.Helper()
	r := newTestReconciler(t)
	r.Client = interceptor.NewClient(
		fake.NewClientBuilder().WithScheme(r.Scheme).WithObjects(objs...).
			WithStatusSubresource(&appsv1.Deployment{}).Build(),
		funcs,
	)
	return r
}

func TestReconcileUpdatesDeploymentWhenClusterRoleWriteFails(t *testing.T) {
	resetControllerConfig(t)
	cr := newTestCR()
	forbidden := apierrors.NewForbidden(schema.GroupResource{Group: "rbac.authorization.k8s.io", Resource: "clusterroles"}, "", nil)
	r := newReconcilerWithInterceptor(t, interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if _, ok := obj.(*rbacv1.ClusterRole); ok {
				return forbidden
			}
			return c.Create(ctx, obj, opts...)
		},
	}, cr)

	_, err := r.Reconcile(context.TODO(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(cr)})

	require.Error(t, err, "the ClusterRole error is returned so that it is retried")
	assert.Contains(t, err.Error(), "clusterroles")
	assert.NotEmpty(t, deploymentChecksum(t, r), "the Deployment is still created with the config checksum")
}

func TestReconcileRequeuesUntilRolloutCompletes(t *testing.T) {
	resetControllerConfig(t)
	cr := newTestCR()
	r := newReconcilerWithInterceptor(t, interceptor.Funcs{}, cr)
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(cr)}

	// The Deployment has no available pods yet.
	res, err := r.Reconcile(context.TODO(), req)
	require.NoError(t, err)
	assert.Positive(t, res.RequeueAfter)

	// One pod is available, but it runs the previous template.
	setDeploymentStatus(t, r, appsv1.DeploymentStatus{Replicas: 2, UpdatedReplicas: 1, AvailableReplicas: 1})
	res, err = r.Reconcile(context.TODO(), req)
	require.NoError(t, err)
	assert.Equal(t, RolloutCheckInterval, res.RequeueAfter)

	// The rollout has stalled.
	setDeploymentStatus(t, r, appsv1.DeploymentStatus{
		Replicas: 2, UpdatedReplicas: 1, AvailableReplicas: 1,
		Conditions: []appsv1.DeploymentCondition{{Type: appsv1.DeploymentProgressing, Reason: ProgressDeadlineExceededReason}},
	})
	res, err = r.Reconcile(context.TODO(), req)
	require.NoError(t, err)
	assert.Equal(t, RolloutCheckInterval, res.RequeueAfter)

	// Every pod runs the current template.
	setDeploymentStatus(t, r, appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1})
	res, err = r.Reconcile(context.TODO(), req)
	require.NoError(t, err)
	assert.Zero(t, res.RequeueAfter)
}

// setDeploymentStatus replaces the status of the adapter Deployment, as the Deployment controller would.
func setDeploymentStatus(t *testing.T, r *PrometheusAdapterReconciler, status appsv1.DeploymentStatus) {
	t.Helper()
	d := &appsv1.Deployment{}
	require.NoError(t, r.Client.Get(context.TODO(), types.NamespacedName{Name: "prometheus-adapter", Namespace: testNamespace}, d))
	status.ObservedGeneration = d.Generation
	d.Status = status
	require.NoError(t, r.Client.Status().Update(context.TODO(), d))
}

func int32Ptr(v int32) *int32 { return &v }

func mustHandleDeployment(t *testing.T, r *PrometheusAdapterReconciler, cr *promv1.PrometheusAdapter) int64 {
	t.Helper()
	generation, err := r.handleDeployment(cr)
	require.NoError(t, err)
	return generation
}

func TestHandleDeploymentReturnsAcceptedGeneration(t *testing.T) {
	cr := newTestCR()
	r := newTestReconciler(t, cr, newAdapterConfigMap("rules: []"))

	created := mustHandleDeployment(t, r, cr)
	updated := mustHandleDeployment(t, r, cr)

	d := &appsv1.Deployment{}
	require.NoError(t, r.Client.Get(context.TODO(), types.NamespacedName{Name: "prometheus-adapter", Namespace: testNamespace}, d))
	assert.Equal(t, d.Generation, updated)
	assert.LessOrEqual(t, created, updated)
}

func TestCheckDeploymentRolloutWaitsForCacheToCatchUp(t *testing.T) {
	cr := newTestCR()
	// The cache still holds the previous Deployment: generation 1 with a finished rollout.
	previous := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "prometheus-adapter", Namespace: testNamespace, Generation: 1},
		Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(1)},
		Status:     appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1},
	}
	r := newTestReconciler(t, cr, previous)

	done, stalled, msg := r.checkDeploymentRollout(cr, 2)
	assert.False(t, done, "the write accepted generation 2, so the finished rollout of generation 1 does not count")
	assert.False(t, stalled)
	assert.Contains(t, msg, "waiting for 2")

	done, _, _ = r.checkDeploymentRollout(cr, 1)
	assert.True(t, done)
}

// logRecorder collects the messages written to a logr.Logger.
type logRecorder struct {
	mu   sync.Mutex
	logs []string
}

func (l *logRecorder) logger() logr.Logger {
	return funcr.New(func(prefix, args string) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.logs = append(l.logs, args)
	}, funcr.Options{})
}

func (l *logRecorder) contains(s string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range l.logs {
		if strings.Contains(line, s) {
			return true
		}
	}
	return false
}

func TestReconcileReportsStalledRolloutWhenClusterRoleWriteFails(t *testing.T) {
	resetControllerConfig(t)
	cr := newTestCR()
	forbidden := apierrors.NewForbidden(schema.GroupResource{Group: "rbac.authorization.k8s.io", Resource: "clusterroles"}, "", nil)
	r := newReconcilerWithInterceptor(t, interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if _, ok := obj.(*rbacv1.ClusterRole); ok {
				return forbidden
			}
			return c.Create(ctx, obj, opts...)
		},
	}, cr)
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(cr)}
	_, err := r.Reconcile(context.TODO(), req)
	require.Error(t, err)

	setDeploymentStatus(t, r, appsv1.DeploymentStatus{
		Replicas: 2, UpdatedReplicas: 1, AvailableReplicas: 1,
		Conditions: []appsv1.DeploymentCondition{{Type: appsv1.DeploymentProgressing, Reason: ProgressDeadlineExceededReason}},
	})
	logs := &logRecorder{}
	r.Log = logs.logger()

	_, err = r.Reconcile(context.TODO(), req)

	require.Error(t, err, "the ClusterRole error is still returned so that it is retried")
	assert.True(t, logs.contains("rollout stalled"), "the stalled rollout is reported despite the ClusterRole error")
}
