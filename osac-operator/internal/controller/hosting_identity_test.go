package controller

import (
	"context"
	"testing"

	hypershiftv1beta1 "github.com/openshift/hypershift/api/hypershift/v1beta1"
	"github.com/osac-project/osac/osac-operator/api/v1alpha1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestHostedObservation(t *testing.T) {
	order := &v1alpha1.ClusterOrder{}
	order.EnsureClusterReference()
	hc := &hypershiftv1beta1.HostedCluster{}
	hc.UID = "actual-hc"
	version := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "config.openshift.io/v1", "kind": "ClusterVersion",
		"metadata": map[string]any{"name": "version"},
		"spec":     map[string]any{"clusterID": "113884ee-06d4-4e2e-8088-1ad01cebb324"},
	}}
	r := ClusterOrderReconciler{Client: fake.NewClientBuilder().WithObjects(version).Build()}
	ref := order.Status.ClusterReference
	t.Setenv("OSAC_OBSERVABILITY_BACKEND", "")
	if result := r.recordHostingIdentity(t.Context(), order, hc, 100); result.RequeueAfter != 0 || ref.ResourceUID != "" {
		t.Fatal("standalone recorded hosted cluster placement")
	}
	t.Setenv("OSAC_OBSERVABILITY_BACKEND", "acm")
	r.recordHostingIdentity(t.Context(), order, hc, 100)
	if ref.TargetObservedAt != 100 || ref.ResourceUID != "actual-hc" {
		t.Fatalf("missing observation: %+v", ref)
	}
	r.Client = fake.NewClientBuilder().Build()
	r.recordHostingIdentity(t.Context(), order, hc, 120)
	if ref.TargetObservedAt != 0 || ref.HostingClusterID != "" {
		t.Fatalf("failed target renewed identity: %+v", ref)
	}
}

func TestHostingClusterID(t *testing.T) {
	instance := &v1alpha1.ComputeInstance{}
	instance.EnsureVirtualMachineReference()
	vm := &kubevirtv1.VirtualMachine{}
	vm.UID = "actual-vm"
	ref := instance.Status.VirtualMachineReference
	t.Setenv("OSAC_OBSERVABILITY_BACKEND", "")
	if result := updateVMIdentity(t.Context(), nil, instance, vm, 100); result.RequeueAfter != 0 || ref.ResourceUID != "" {
		t.Fatal("standalone enabled placement")
	}
	t.Setenv("OSAC_OBSERVABILITY_BACKEND", "acm")
	for _, id := range []string{"113884ee-06d4-4e2e-8088-1ad01cebb324", "213884ee-06d4-4e2e-8088-1ad01cebb324", "", "invalid"} {
		b := fake.NewClientBuilder()
		if id != "" {
			b.WithObjects(&unstructured.Unstructured{Object: map[string]any{"apiVersion": "config.openshift.io/v1", "kind": "ClusterVersion", "metadata": map[string]any{"name": "version"}, "spec": map[string]any{"clusterID": id}}})
		}
		want := id
		if id == "invalid" {
			want = ""
		}
		updateVMIdentity(context.Background(), b.Build(), instance, vm, 100)
		if (ref.TargetObservedAt > 0) != (want != "") {
			t.Errorf("unexpected observation time %d for %q", ref.TargetObservedAt, id)
		}
		if got := ref.HostingClusterID; got != want {
			t.Errorf("got %q want %q", got, want)
		}
		if ref.ResourceUID != string(vm.UID) {
			t.Fatal("missing VM incarnation")
		}
	}
	updateVMIdentity(context.Background(), nil, instance, nil, 101)
	if ref.ResourceUID != "" || ref.HostingClusterID != "" {
		t.Fatal("deleted VM retained its identity")
	}
}
