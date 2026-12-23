package controller

import (
	"context"

	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

// +kubebuilder:rbac:groups=config.openshift.io,resources=clusterversions,resourceNames=version,verbs=get

// Use the same client that observed the workload. Identity is optional for
// provisioning; on read failure the next status write withdraws attribution.
func hostingClusterID(ctx context.Context, target client.Reader) string {
	version := &unstructured.Unstructured{}
	version.SetAPIVersion("config.openshift.io/v1")
	version.SetKind("ClusterVersion")
	if err := target.Get(ctx, client.ObjectKey{Name: "version"}, version); err != nil {
		log.FromContext(ctx).V(1).Info("Hosting cluster identity unavailable", "error", err)
		return ""
	}
	id, _, _ := unstructured.NestedString(version.Object, "spec", "clusterID")
	parsed, err := uuid.Parse(id)
	if err != nil || parsed == uuid.Nil || parsed.String() != id {
		return ""
	}
	return id
}
