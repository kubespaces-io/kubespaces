package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kubespacesv1alpha1 "github.com/kubespaces-io/kubespaces/operator/api/v1alpha1"
)

const (
	isolationPodSecurityEnv = "KUBESPACES_TENANT_POD_SECURITY"
	isolationIngressEnv     = "KUBESPACES_TENANT_INGRESS_ISOLATION"
	podSecurityManagedKey   = "kubespaces.io/managed-pod-security"
	ingressManagedKey       = "kubespaces.io/managed-ingress-isolation"
	tenantIngressPolicyName = "kubespaces-tenant-ingress"
	podSecurityPrefix       = "pod-security.kubernetes.io/"
)

// IsolationConfig controls opt-in safeguards on operator-owned namespaces.
// Egress remains under the host administrator's control.
type IsolationConfig struct {
	PodSecurity string
	Ingress     bool
}

// IsolationConfigFromEnv parses operator configuration. Refuse an invalid
// value rather than starting with protection inadvertently disabled.
func IsolationConfigFromEnv() (IsolationConfig, error) {
	cfg := IsolationConfig{PodSecurity: os.Getenv(isolationPodSecurityEnv)}
	switch cfg.PodSecurity {
	case "", "audit", "baseline":
	default:
		return IsolationConfig{}, fmt.Errorf("%s must be empty, audit, or baseline", isolationPodSecurityEnv)
	}
	if raw := os.Getenv(isolationIngressEnv); raw != "" {
		enabled, err := strconv.ParseBool(raw)
		if err != nil {
			return IsolationConfig{}, fmt.Errorf("%s must be a boolean: %w", isolationIngressEnv, err)
		}
		cfg.Ingress = enabled
	}
	return cfg, nil
}

func (cfg IsolationConfig) podSecurityLabels() map[string]string {
	if cfg.PodSecurity == "" {
		return nil
	}
	labels := map[string]string{
		podSecurityPrefix + "audit": "restricted",
		podSecurityPrefix + "warn":  "restricted",
	}
	if cfg.PodSecurity == "baseline" {
		labels[podSecurityPrefix+"enforce"] = cfg.PodSecurity
	}
	return labels
}

func (r *TenantReconciler) ensureIsolation(ctx context.Context, tenant *kubespacesv1alpha1.Tenant, ns *corev1.Namespace) error {
	if !metav1.IsControlledBy(ns, tenant) {
		if r.Isolation.Ingress || r.Isolation.PodSecurity != "" {
			return fmt.Errorf("namespace %q is not controlled by Tenant %q; cannot apply isolation", ns.Name, tenant.Name)
		}
		return nil
	}
	if err := r.ensurePodSecurity(ctx, ns); err != nil {
		return err
	}
	managed := ns.Annotations[ingressManagedKey] == "true"
	if !r.Isolation.Ingress && !managed {
		// Avoid starting a NetworkPolicy cache or requiring its permissions
		// on clusters that have never enabled this opt-in feature.
		return nil
	}
	if r.Isolation.Ingress && !managed {
		// Record intent before creation so rollback can always find an
		// operator-created policy, even if a reconcile stops midway.
		if err := r.setIngressMarker(ctx, ns, true); err != nil {
			return err
		}
	}
	if err := r.ensureIngressIsolation(ctx, tenant, ns.Name); err != nil {
		return err
	}
	if !r.Isolation.Ingress {
		return r.setIngressMarker(ctx, ns, false)
	}
	return nil
}

func (r *TenantReconciler) setIngressMarker(ctx context.Context, ns *corev1.Namespace, enabled bool) error {
	base := ns.DeepCopy()
	if enabled {
		if ns.Annotations == nil {
			ns.Annotations = map[string]string{}
		}
		ns.Annotations[ingressManagedKey] = "true"
	} else {
		delete(ns.Annotations, ingressManagedKey)
	}
	if err := r.Patch(ctx, ns, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("recording ingress isolation for %q: %w", ns.Name, err)
	}
	return nil
}

func (r *TenantReconciler) ensurePodSecurity(ctx context.Context, ns *corev1.Namespace) error {
	previous := map[string]string{}
	if raw := ns.Annotations[podSecurityManagedKey]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &previous); err != nil {
			return fmt.Errorf("reading managed Pod Security labels for %q: %w", ns.Name, err)
		}
	}
	desired := r.Isolation.podSecurityLabels()
	next := map[string]string{}
	base := ns.DeepCopy()
	changed := false

	// Only own labels we created; never replace or clear a host-admin label.
	for _, mode := range []string{"audit", "warn", "enforce"} {
		key := podSecurityPrefix + mode
		current, present := ns.Labels[key]
		wasManaged := present && previous[key] != "" && previous[key] == current
		want, needed := desired[key]

		if !needed {
			if wasManaged {
				delete(ns.Labels, key)
				changed = true
			}
			continue
		}
		if present && !wasManaged {
			if current != want {
				return fmt.Errorf("namespace %q has an administrator-managed %s=%q; expected %q", ns.Name, key, current, want)
			}
			continue
		}
		if ns.Labels == nil {
			ns.Labels = map[string]string{}
		}
		if !present || current != want {
			ns.Labels[key] = want
			changed = true
		}
		next[key] = want
	}
	if len(next) == 0 {
		if _, ok := ns.Annotations[podSecurityManagedKey]; ok {
			delete(ns.Annotations, podSecurityManagedKey)
			changed = true
		}
	} else {
		encoded, err := json.Marshal(next)
		if err != nil {
			return fmt.Errorf("encoding managed Pod Security labels: %w", err)
		}
		if ns.Annotations == nil {
			ns.Annotations = map[string]string{}
		}
		if raw := string(encoded); ns.Annotations[podSecurityManagedKey] != raw {
			ns.Annotations[podSecurityManagedKey] = raw
			changed = true
		}
	}
	if !changed {
		return nil
	}
	if err := r.Patch(ctx, ns, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("reconciling Pod Security labels for %q: %w", ns.Name, err)
	}
	return nil
}

func (r *TenantReconciler) ensureIngressIsolation(ctx context.Context, tenant *kubespacesv1alpha1.Tenant, namespace string) error {
	policy := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: tenantIngressPolicyName, Namespace: namespace},
	}
	if !r.Isolation.Ingress {
		if err := r.Get(ctx, types.NamespacedName{Name: policy.Name, Namespace: namespace}, policy); err != nil {
			return client.IgnoreNotFound(err)
		}
		if !metav1.IsControlledBy(policy, tenant) {
			return nil
		}
		return client.IgnoreNotFound(r.Delete(ctx, policy, client.Preconditions{UID: &policy.UID}))
	}

	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, policy, func() error {
		if policy.ResourceVersion != "" && !metav1.IsControlledBy(policy, tenant) {
			return fmt.Errorf("NetworkPolicy %s/%s is not controlled by Tenant %q", namespace, policy.Name, tenant.Name)
		}
		if err := controllerutil.SetControllerReference(tenant, policy, r.Scheme); err != nil {
			return err
		}
		if policy.Labels == nil {
			policy.Labels = map[string]string{}
		}
		policy.Labels[managedByLabel] = managedByValue
		policy.Labels[tenantLabel] = tenant.Name
		policy.Spec = networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress: []networkingv1.NetworkPolicyIngressRule{{
				// An empty pod selector without a namespace selector only
				// matches pods in this NetworkPolicy's own namespace.
				From: []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{}}},
			}},
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("reconciling tenant ingress policy in %q: %w", namespace, err)
	}
	return nil
}
