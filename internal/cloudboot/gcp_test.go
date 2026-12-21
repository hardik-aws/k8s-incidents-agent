package cloudboot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGKECluster(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/projects/p1/locations/us-central1/clusters/c1" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"endpoint":"34.1.2.3","masterAuth":{"clusterCaCertificate":"Q0E="}}`))
	}))
	defer srv.Close()

	ep, ca, err := gkeCluster(context.Background(), srv.Client(), srv.URL, "p1", "us-central1", "c1")
	if err != nil || ep != "https://34.1.2.3" || ca != "Q0E=" {
		t.Fatalf("got %q %q %v", ep, ca, err)
	}
	if _, _, err := gkeCluster(context.Background(), srv.Client(), srv.URL, "p1", "us-central1", "missing"); err == nil {
		t.Fatal("want error for unknown cluster")
	}
	kc := kubeconfig("c1", ep, ca, "/agent", []string{"gke-token"})
	if !strings.Contains(kc, `args: ["gke-token"]`) || !strings.Contains(kc, "https://34.1.2.3") {
		t.Fatalf("kubeconfig wrong:\n%s", kc)
	}
}
