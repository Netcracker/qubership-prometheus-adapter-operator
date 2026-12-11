package utils

import (
	"testing"

	promv1 "github.com/Netcracker/qubership-prometheus-adapter-operator/api/v1"
	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/event"
)

func configMap(name string, labels, data map[string]string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "monitoring", Labels: labels},
		Data:       data,
	}
}

func TestPredicateUpdateConfigMap(t *testing.T) {
	p := PrometheusAdapterIgnorePredicates()
	oldData := map[string]string{"config.yaml": "rules: []"}
	newData := map[string]string{"config.yaml": "rules: [a]"}

	t.Run("passes a data change of the adapter ConfigMap", func(t *testing.T) {
		assert.True(t, p.Update(event.UpdateEvent{
			ObjectOld: configMap(PrometheusAdapterConfig, nil, oldData),
			ObjectNew: configMap(PrometheusAdapterConfig, nil, newData),
		}))
	})
	t.Run("drops a labels-only change of the adapter ConfigMap", func(t *testing.T) {
		assert.False(t, p.Update(event.UpdateEvent{
			ObjectOld: configMap(PrometheusAdapterConfig, nil, oldData),
			ObjectNew: configMap(PrometheusAdapterConfig, map[string]string{"k": "v"}, oldData),
		}))
	})
	t.Run("drops a data change of another ConfigMap", func(t *testing.T) {
		assert.False(t, p.Update(event.UpdateEvent{
			ObjectOld: configMap("other", nil, oldData),
			ObjectNew: configMap("other", nil, newData),
		}))
	})
}

func TestPredicateUpdatePrometheusAdapter(t *testing.T) {
	p := PrometheusAdapterIgnorePredicates()
	cr := func(generation int64) *promv1.PrometheusAdapter {
		return &promv1.PrometheusAdapter{ObjectMeta: metav1.ObjectMeta{Name: "prometheus-adapter", Generation: generation}}
	}

	assert.True(t, p.Update(event.UpdateEvent{ObjectOld: cr(1), ObjectNew: cr(2)}), "spec change")
	assert.False(t, p.Update(event.UpdateEvent{ObjectOld: cr(1), ObjectNew: cr(1)}), "status-only change")
}

func TestPredicateCreateAndDelete(t *testing.T) {
	p := PrometheusAdapterIgnorePredicates()
	adapterCM := configMap(PrometheusAdapterConfig, nil, nil)

	assert.True(t, p.Create(event.CreateEvent{Object: adapterCM}))
	assert.False(t, p.Create(event.CreateEvent{Object: configMap("other", nil, nil)}))
	assert.True(t, p.Delete(event.DeleteEvent{Object: adapterCM}))
	assert.False(t, p.Delete(event.DeleteEvent{Object: adapterCM, DeleteStateUnknown: true}))
}

func TestConfigChecksum(t *testing.T) {
	a, err := ConfigChecksum(map[string]string{"a": "1", "b": "2"})
	assert.NoError(t, err)
	b, err := ConfigChecksum(map[string]string{"b": "2", "a": "1"})
	assert.NoError(t, err)
	c, err := ConfigChecksum(map[string]string{"a": "1", "b": "3"})
	assert.NoError(t, err)

	assert.Equal(t, a, b, "checksum must not depend on map order")
	assert.NotEqual(t, a, c, "checksum must change when data changes")
	assert.Len(t, a, 64)
}
