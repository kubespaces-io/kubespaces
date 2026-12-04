package controller

import (
	"context"
	"fmt"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubespacesv1alpha1 "github.com/kubespaces-io/kubespaces/operator/api/v1alpha1"
	"github.com/kubespaces-io/kubespaces/operator/internal/provisioner"
)

type checkIsolationProvisioner struct {
	fakeProvisioner
	check func() error
}

func (p *checkIsolationProvisioner) Install(ctx context.Context, req provisioner.Request) error {
	if err := p.check(); err != nil {
		return err
	}
	return p.fakeProvisioner.Install(ctx, req)
}

func TestTenantIsolationProfile(t *testing.T) {
	ctx := context.Background()
	tenant := newTenant("isolation", func(t *kubespacesv1alpha1.Tenant) {
		t.UID = types.UID("isolation-uid")
	})
	nsName := types.NamespacedName{Name: tenant.TargetNamespace()}
	policyName := types.NamespacedName{Namespace: nsName.Name, Name: tenantIngressPolicyName}
	p := &checkIsolationProvisioner{}
	r, c := newReconciler(t, p, tenant)
	p.check = func() error {
		// The profile must be in place before the Helm install.
		ns := &corev1.Namespace{}
		if err := c.Get(ctx, nsName, ns); err != nil {
			return err
		}
		if r.Isolation.PodSecurity == "baseline" && ns.Labels[podSecurityPrefix+"enforce"] != "baseline" {
			return fmt.Errorf("baseline enforcement is not ready")
		}
		policy := &networkingv1.NetworkPolicy{}
		err := c.Get(ctx, policyName, policy)
		if r.Isolation.Ingress && err != nil {
			return err
		}
		if !r.Isolation.Ingress && !apierrors.IsNotFound(err) {
			return fmt.Errorf("ingress policy still present when disabled: %v", err)
		}
		return nil
	}
	r.Isolation = IsolationConfig{PodSecurity: "baseline", Ingress: true}
	reconcile(t, r, tenant.Name, 2)
	if len(p.installs) == 0 {
		t.Fatal("tenant did not reach vCluster installation")
	}

	ns := &corev1.Namespace{}
	if err := c.Get(ctx, nsName, ns); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"enforce": "baseline", "warn": "restricted", "audit": "restricted"} {
		if got := ns.Labels[podSecurityPrefix+key]; got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}

	policy := &networkingv1.NetworkPolicy{}
	if err := c.Get(ctx, policyName, policy); err != nil {
		t.Fatal(err)
	}
	if !metav1.IsControlledBy(policy, tenant) {
		t.Fatal("policy has no Tenant controller reference")
	}
	if len(policy.Spec.PolicyTypes) != 1 || policy.Spec.PolicyTypes[0] != networkingv1.PolicyTypeIngress || len(policy.Spec.Egress) != 0 {
		t.Fatalf("expected ingress-only policy, got %+v", policy.Spec)
	}
	if len(policy.Spec.PodSelector.MatchLabels) != 0 || len(policy.Spec.PodSelector.MatchExpressions) != 0 {
		t.Fatalf("policy did not select the whole namespace: %+v", policy.Spec.PodSelector)
	}
	if len(policy.Spec.Ingress) != 1 || len(policy.Spec.Ingress[0].From) != 1 {
		t.Fatalf("expected one approved ingress peer, got %+v", policy.Spec.Ingress)
	}
	present := policy.Spec.Ingress[0].From[0]
	if present.PodSelector == nil || present.NamespaceSelector != nil || present.IPBlock != nil ||
		len(present.PodSelector.MatchLabels) != 0 || len(present.PodSelector.MatchExpressions) != 0 {
		t.Fatalf("ingress peer is not restricted to pods in the same namespace: %+v", present)
	}

	// Drift is reconciled, but unrelated admin policies remain untouched.
	policy.Spec.Ingress = nil
	if err := c.Update(ctx, policy); err != nil {
		t.Fatal(err)
	}
	extra := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: "admin-policy", Namespace: ns.Name}}
	if err := c.Create(ctx, extra); err != nil {
		t.Fatal(err)
	}
	reconcile(t, r, tenant.Name, 1)
	if err := c.Get(ctx, policyName, policy); err != nil || len(policy.Spec.Ingress) != 1 {
		t.Fatalf("policy drift not reconciled: %v, %+v", err, policy.Spec)
	}

	// A host-admin change is preserved when the operator profile is disabled.
	ns.Labels[podSecurityPrefix+"enforce"] = "restricted"
	if err := c.Update(ctx, ns); err != nil {
		t.Fatal(err)
	}
	r.Isolation = IsolationConfig{}
	reconcile(t, r, tenant.Name, 1)
	if err := c.Get(ctx, nsName, ns); err != nil {
		t.Fatal(err)
	}
	if got := ns.Labels[podSecurityPrefix+"enforce"]; got != "restricted" {
		t.Errorf("admin-managed enforcement was changed to %q", got)
	}
	if _, ok := ns.Labels[podSecurityPrefix+"audit"]; ok {
		t.Error("managed audit label not removed on rollback")
	}
	if _, ok := ns.Labels[podSecurityPrefix+"warn"]; ok {
		t.Error("managed warn label not removed on rollback")
	}
	if err := c.Get(ctx, policyName, policy); !apierrors.IsNotFound(err) {
		t.Fatalf("managed ingress policy was not removed: %v", err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(extra), extra); err != nil {
		t.Fatalf("unrelated NetworkPolicy was modified: %v", err)
	}
}

func TestIsolationDoesNotAdoptForeignResources(t *testing.T) {
	ctx := context.Background()
	tenant := newTenant("isolation", func(t *kubespacesv1alpha1.Tenant) {
		t.UID = types.UID("isolation-uid")
	})
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: tenant.TargetNamespace()}}
	r, c := newReconciler(t, &fakeProvisioner{}, tenant, ns)
	r.Isolation = IsolationConfig{PodSecurity: "audit", Ingress: true}
	if err := r.ensureIsolation(ctx, tenant, ns); err == nil || !strings.Contains(err.Error(), "not controlled") {
		t.Fatalf("expected an ownership error, got %v", err)
	}
	key := types.NamespacedName{Namespace: ns.Name, Name: tenantIngressPolicyName}
	foreign := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace}}
	if err := c.Create(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	if err := r.ensureIngressIsolation(ctx, tenant, ns.Name); err == nil || !strings.Contains(err.Error(), "not controlled") {
		t.Fatalf("expected a policy ownership error, got %v", err)
	}
	if err := c.Get(ctx, key, foreign); err != nil {
		t.Fatal(err)
	}
	if len(foreign.OwnerReferences) > 0 || len(foreign.Spec.PolicyTypes) > 0 {
		t.Fatalf("foreign policy was mutated: %+v", foreign)
	}
}

func TestTenantIsolationAuditDoesNotEnforce(t *testing.T) {
	labels := (IsolationConfig{PodSecurity: "audit"}).podSecurityLabels()
	if _, ok := labels[podSecurityPrefix+"enforce"]; ok {
		t.Fatal("audit-only mode enforces Pod Security")
	}
	if labels[podSecurityPrefix+"audit"] != "restricted" || labels[podSecurityPrefix+"warn"] != "restricted" {
		t.Fatalf("expected restricted audit and warnings, got %v", labels)
	}

	t.Setenv(isolationPodSecurityEnv, "restricted")
	if _, err := IsolationConfigFromEnv(); err == nil {
		t.Fatal("unsupported restricted enforcement did not fail fast")
	}
	t.Setenv(isolationPodSecurityEnv, "baseline")
	t.Setenv(isolationIngressEnv, "not-a-bool")
	if _, err := IsolationConfigFromEnv(); err == nil {
		t.Fatal("invalid ingress flag did not fail fast")
	}
}
