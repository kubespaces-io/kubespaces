package provisioner

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"testing"

	"helm.sh/helm/v4/pkg/release"
	"helm.sh/helm/v4/pkg/storage/driver"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestHelm4ReadsHelm3ReleaseSecret(t *testing.T) {
	// Helm 3 writes a base64-encoded, gzipped release JSON to this Secret key.
	const legacy = `{"name":"tenant","namespace":"tenant-ns","version":1,"info":{"status":"deployed"},"chart":{"metadata":{"apiVersion":"v2","name":"vcluster","version":"0.35.2"}}}`
	const key = "sh.helm.release.v1.tenant.v1"
	var raw bytes.Buffer
	zw := gzip.NewWriter(&raw)
	if _, err := zw.Write([]byte(legacy)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	s := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: key, Namespace: "tenant-ns"},
		Type:       "helm.sh/release.v1",
		Data:       map[string][]byte{"release": []byte(base64.StdEncoding.EncodeToString(raw.Bytes()))},
	}
	store := driver.NewSecrets(fake.NewSimpleClientset(s).CoreV1().Secrets(s.Namespace))
	obj, err := store.Get(key)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := release.NewAccessor(obj)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Name() != "tenant" || stored.Version() != 1 || stored.Status() != "deployed" {
		t.Fatalf("unexpected stored release: %s v%d (%s)", stored.Name(), stored.Version(), stored.Status())
	}
}
