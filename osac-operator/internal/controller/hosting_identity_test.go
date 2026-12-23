package controller

import (
	"context"
	"testing"

	"github.com/osac-project/osac/osac-operator/api/v1alpha1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestHostingClusterID(t *testing.T) {
	instance := &v1alpha1.ComputeInstance{}
	instance.EnsureVirtualMachineReference()
	vm := &kubevirtv1.VirtualMachine{}
	vm.UID = "actual-vm"
	ref := instance.Status.VirtualMachineReference
	for _, id := range []string{"113884ee-06d4-4e2e-8088-1ad01cebb324", "213884ee-06d4-4e2e-8088-1ad01cebb324", "", "invalid"} {
		b := fake.NewClientBuilder()
		if id != "" {
			b.WithObjects(&unstructured.Unstructured{Object: map[string]any{"apiVersion": "config.openshift.io/v1", "kind": "ClusterVersion", "metadata": map[string]any{"name": "version"}, "spec": map[string]any{"clusterID": id}}})
		}
		want := id
		if id == "invalid" {
			want = ""
		}
		updateVMIdentity(context.Background(), b.Build(), instance, vm)
		if got := ref.HostingClusterID; got != want {
			t.Errorf("got %q want %q", got, want)
		}
		if ref.ResourceUID != string(vm.UID) {
			t.Fatal("missing VM incarnation")
		}
	}
	updateVMIdentity(context.Background(), nil, instance, nil)
	if ref.ResourceUID != "" || ref.HostingClusterID != "" {
		t.Fatal("deleted VM retained its identity")
	}
}
