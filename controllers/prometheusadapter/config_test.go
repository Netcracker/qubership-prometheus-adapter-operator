// Copyright 2025 NetCracker Technology Corporation
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package prometheusadapter

import (
	"context"
	"strings"
	"testing"

	promv1 "github.com/Netcracker/qubership-prometheus-adapter-operator/api/v1"
	"github.com/Netcracker/qubership-prometheus-adapter-operator/controllers/config"
	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const testNamespace = "monitoring"

// activateAdapter sets the shared controller config as if testNamespace/prometheus-adapter was reconciled.
func activateAdapter(t *testing.T, resourceMetrics, customMetrics bool) {
	t.Helper()
	cfg := config.GetControllerConfig()
	cfg.Activate()
	cfg.SetActivatedBy(&types.NamespacedName{Namespace: testNamespace, Name: "prometheus-adapter"})
	cfg.SetEnabledAdapters(resourceMetrics, customMetrics)
	cfg.SetCustomMetricRulesSelectors(config.EmptyLabelSelector)
	t.Cleanup(func() {
		cfg.Deactivate()
		cfg.SetActivatedBy(nil)
	})
}

func newRule(name, seriesQuery string) *promv1.CustomScaleMetricRule {
	return &promv1.CustomScaleMetricRule{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace},
		Spec: promv1.CustomScaleMetricRuleSpec{
			Rules: []promv1.CustomMetricRuleConfig{{SeriesQuery: seriesQuery}},
		},
	}
}

func newManager(t *testing.T, objs ...client.Object) (*PrometheusAdapterManager, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, promv1.AddToScheme(scheme))
	adapterCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "prometheus-adapter-config", Namespace: testNamespace},
		Data:       map[string]string{"config.yaml": ""},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append(objs, adapterCM)...).Build()
	return NewPrometheusAdapterManager(c, logr.Discard()), c
}

func adapterConfig(t *testing.T, c client.Client) string {
	t.Helper()
	cm := &corev1.ConfigMap{}
	key := types.NamespacedName{Name: "prometheus-adapter-config", Namespace: testNamespace}
	require.NoError(t, c.Get(context.TODO(), key, cm))
	return cm.Data["config.yaml"]
}

func TestRebuildWritesRulesInStableOrder(t *testing.T) {
	activateAdapter(t, false, true)

	m1, c1 := newManager(t, newRule("a-rule", "series_a"), newRule("b-rule", "series_b"))
	require.NoError(t, m1.RebuildPrometheusAdapterConfig())
	m2, c2 := newManager(t, newRule("b-rule", "series_b"), newRule("a-rule", "series_a"))
	require.NoError(t, m2.RebuildPrometheusAdapterConfig())

	got := adapterConfig(t, c1)
	assert.Equal(t, got, adapterConfig(t, c2), "the same rules must produce the same config")
	require.Contains(t, got, "series_a")
	require.Contains(t, got, "series_b")
	assert.Less(t, strings.Index(got, "series_a"), strings.Index(got, "series_b"), "rules are sorted by name")
}

func TestRebuildUsesDefaultResourceRulesWithoutResourceRulesConfigMap(t *testing.T) {
	activateAdapter(t, true, false)

	m, c := newManager(t)
	require.NoError(t, m.RebuildPrometheusAdapterConfig())

	got := adapterConfig(t, c)
	assert.Contains(t, got, "resourceRules:")
	assert.Contains(t, got, defaultResourceRules.CPU.ContainerQuery[:20])
}

func TestRebuildSkipsWhenAllMetricsAreDisabled(t *testing.T) {
	activateAdapter(t, false, false)

	m, c := newManager(t, newRule("a-rule", "series_a"))
	require.NoError(t, m.RebuildPrometheusAdapterConfig())

	assert.Empty(t, adapterConfig(t, c))
}
