package controller

import (
	"context"
	"strings"
	"testing"

	nodedisruptionv1alpha1 "github.com/criteo/node-disruption-controller/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestApplicationDisruptionBudgetWarnsOnRemotePVCVolumes(t *testing.T) {
	for _, tt := range []struct {
		name      string
		affinity  *corev1.VolumeNodeAffinity
		phase     corev1.PersistentVolumeClaimPhase
		expected  string
		local     bool
		wantError bool
	}{
		{name: "no affinity", phase: corev1.ClaimBound, expected: "required node affinity is not defined"},
		{name: "no selectors", affinity: &corev1.VolumeNodeAffinity{Required: &corev1.NodeSelector{}}, phase: corev1.ClaimBound, expected: "node affinity contains no selectors"},
		{name: "zero nodes", affinity: nodeAffinity("not-present"), phase: corev1.ClaimBound, expected: "matches 0 nodes"},
		{name: "multiple nodes", affinity: nodeAffinity("node1", "node2"), phase: corev1.ClaimBound, expected: "matches 2 nodes"},
		{name: "local volume", affinity: nodeAffinity("node1"), phase: corev1.ClaimBound, local: true},
		{name: "pending claim", phase: corev1.ClaimPending},
		{name: "lost claim stays an error", phase: corev1.ClaimLost, wantError: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			if err := corev1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			if err := nodedisruptionv1alpha1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			labels := map[string]string{"app": "database"}
			adb := &nodedisruptionv1alpha1.ApplicationDisruptionBudget{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "test"}, Spec: nodedisruptionv1alpha1.ApplicationDisruptionBudgetSpec{PVCSelector: metav1.LabelSelector{MatchLabels: labels}, MaxDisruptions: 1}}
			pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "claim", Namespace: "test", Labels: labels}, Spec: corev1.PersistentVolumeClaimSpec{VolumeName: "pv"}, Status: corev1.PersistentVolumeClaimStatus{Phase: tt.phase}}
			pv := &corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: "pv"}, Spec: corev1.PersistentVolumeSpec{NodeAffinity: tt.affinity}}
			node1 := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node1", Labels: map[string]string{"kubernetes.io/hostname": "node1"}}}
			node2 := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node2", Labels: map[string]string{"kubernetes.io/hostname": "node2"}}}
			c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(adb).WithObjects(adb, pvc, pv, node1, node2).Build()
			recorder := record.NewFakeRecorder(10)
			r := &ApplicationDisruptionBudgetReconciler{Client: c, Scheme: scheme, Recorder: recorder}
			_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: adb.Name, Namespace: adb.Namespace}})
			if tt.wantError {
				if err == nil {
					t.Fatal("expected unsafe lost claim error")
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if tt.expected != "" {
				select {
				case e := <-recorder.Events:
					if !strings.Contains(e, "Warning RemoteVolumeIgnored") || !strings.Contains(e, "pv") || !strings.Contains(e, tt.expected) {
						t.Fatalf("unexpected event: %q", e)
					}
				default:
					t.Fatal("missing warning event")
				}
			}
			select {
			case e := <-recorder.Events:
				t.Fatalf("unexpected or duplicate event: %q", e)
			default:
			}
			if !tt.wantError {
				var got nodedisruptionv1alpha1.ApplicationDisruptionBudget
				if err = c.Get(ctx, client.ObjectKeyFromObject(adb), &got); err != nil {
					t.Fatal(err)
				}
				if tt.local {
					if len(got.Status.WatchedNodes) != 1 || got.Status.WatchedNodes[0] != "node1" {
						t.Fatalf("local selection changed: %v", got.Status.WatchedNodes)
					}
				} else if len(got.Status.WatchedNodes) != 0 {
					t.Fatalf("remote/ pending volume selected: %v", got.Status.WatchedNodes)
				}
			}
		})
	}
}

func nodeAffinity(names ...string) *corev1.VolumeNodeAffinity {
	return &corev1.VolumeNodeAffinity{Required: &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{MatchExpressions: []corev1.NodeSelectorRequirement{{Key: "kubernetes.io/hostname", Operator: corev1.NodeSelectorOpIn, Values: names}}}}}}
}
