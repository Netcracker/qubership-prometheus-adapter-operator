package utils

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"

	promv1 "github.com/Netcracker/qubership-prometheus-adapter-operator/api/v1"
	corev1 "k8s.io/api/core/v1"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

const (
	PrometheusAdapterConfig = "prometheus-adapter-config"

	// ConfigChecksumAnnotation is the pod template annotation that holds the checksum of the
	// prometheus-adapter ConfigMap data. A new value rolls out the Deployment.
	ConfigChecksumAnnotation = "prometheus-adapter.monitoring.netcracker.com/config-checksum"
)

// ConfigChecksum returns a SHA-256 hex digest of ConfigMap data. The result does not depend on map order.
func ConfigChecksum(data map[string]string) (string, error) {
	// json.Marshal writes map keys in sorted order.
	raw, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func PrometheusAdapterIgnorePredicates() predicate.Predicate {
	return predicate.Funcs{
		DeleteFunc: func(e event.DeleteEvent) bool {
			// Also pass deletes that the informer found on relist after a lost watch connection
			// (DeleteStateUnknown); otherwise the operator misses them.
			return IsRelevantObject(e.Object)
		},
		UpdateFunc: func(e event.UpdateEvent) bool {
			switch obj := e.ObjectNew.(type) {
			case *corev1.ConfigMap:
				return obj.Name == PrometheusAdapterConfig &&
					!reflect.DeepEqual(e.ObjectOld.(*corev1.ConfigMap).Data, obj.Data)
			case *promv1.PrometheusAdapter:
				// Ignore updates to CR status in which case metadata.Generation does not change
				return e.ObjectOld.GetGeneration() != obj.GetGeneration()
			default:
				return false
			}
		},
		CreateFunc: func(e event.CreateEvent) bool {
			return IsRelevantObject(e.Object)
		},
		GenericFunc: func(e event.GenericEvent) bool {
			return IsRelevantObject(e.Object)
		},
	}
}

func IsRelevantObject(obj client.Object) bool {
	switch obj := obj.(type) {
	case *corev1.ConfigMap:
		return obj.Name == PrometheusAdapterConfig
	case *promv1.PrometheusAdapter:
		return true
	default:
		return false
	}
}
