package tools

import (
	"strings"
	"testing"
)

const crdsJSON = `{"items":[
{"metadata":{"name":"certificates.cert-manager.io"},"spec":{"group":"cert-manager.io","scope":"Namespaced","names":{"kind":"Certificate","plural":"certificates"},"versions":[{"name":"v1","served":true}]},"status":{"conditions":[{"type":"Established","status":"True"}]}},
{"metadata":{"name":"widgets.example.com"},"spec":{"group":"example.com","scope":"Cluster","names":{"kind":"Widget","plural":"widgets"},"versions":[{"name":"v1","served":true}]},"status":{"conditions":[{"type":"Established","status":"False"}]}}]}`

const certJSON = `{"apiVersion":"cert-manager.io/v1","kind":"Certificate","metadata":{"name":"web-tls","namespace":"prod","generation":3,
"deletionTimestamp":"2026-12-01T00:00:00Z","finalizers":["cert-manager.io/finalizer"]},
"status":{"observedGeneration":2,"conditions":[{"type":"Ready","status":"False","reason":"Failed","message":"issuer not found"}]}}`

func TestListCRDsFlagsNotEstablished(t *testing.T) {
	out, err := runTool(t, NewListCRDsTool(fakeRunner(map[string]string{"get crd": crdsJSON}, nil)), ListCRDsInput{})
	if err != nil || !strings.Contains(out, "certificates.cert-manager.io kind=Certificate scope=Namespaced") || !strings.Contains(out, "WARN Established=False") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	out, _ = runTool(t, NewListCRDsTool(fakeRunner(map[string]string{"get crd": crdsJSON}, nil)), ListCRDsInput{Group: "cert-manager.io"})
	if strings.Contains(out, "widgets") {
		t.Fatalf("group filter ignored: %q", out)
	}
}

func TestGetCustomResourceReportsProblemsAndHidesSpec(t *testing.T) {
	run := fakeRunner(map[string]string{"get certificates.cert-manager.io web-tls": certJSON, "get events": "LAST SEEN TYPE\n1m Warning Failed issuing"}, nil)
	out, err := runTool(t, NewGetCustomResourceTool(run), CustomResourceInput{Kind: "certificates.cert-manager.io", Name: "web-tls", Namespace: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"stuck deleting", "controller behind: generation=3 observedGeneration=2", "Ready=False reason=Failed", "=== Events ==="} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
	if _, err := runTool(t, NewGetCustomResourceTool(run), CustomResourceInput{Kind: "secrets"}); err == nil {
		t.Fatal("secrets must be refused")
	}
	if _, err := runTool(t, NewGetCustomResourceTool(run), CustomResourceInput{Kind: "--all-namespaces"}); err == nil {
		t.Fatal("flag-like kind must be refused")
	}
}

func TestFindUnhealthyCustomResourcesScansNamespacedOnly(t *testing.T) {
	var calls []call
	run := fakeRunner(map[string]string{"get crd": crdsJSON, "get certificates.cert-manager.io -n prod": `{"items":[` + certJSON + `,{"metadata":{"name":"fine"},"status":{"conditions":[{"type":"Ready","status":"True"}]}}]}`}, &calls)
	out, err := runTool(t, NewFindUnhealthyCustomResourcesTool(run), UnhealthyCRInput{Namespace: "prod"})
	if err != nil || !strings.Contains(out, "unhealthy objects=1") || !strings.Contains(out, "web-tls") || strings.Contains(out, "fine") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	for _, c := range calls {
		if strings.Contains(strings.Join(c.args, " "), "widgets") {
			t.Fatal("cluster-scoped CRD must not be listed per namespace")
		}
	}
}

func TestOwnerChainReachesCustomResource(t *testing.T) {
	pod := `{"kind":"Pod","metadata":{"name":"web-1","ownerReferences":[{"apiVersion":"apps/v1","kind":"ReplicaSet","name":"web-rs","controller":true}]}}`
	rs := `{"kind":"ReplicaSet","metadata":{"name":"web-rs","ownerReferences":[{"apiVersion":"argoproj.io/v1alpha1","kind":"Rollout","name":"web","controller":true}]}}`
	ro := `{"kind":"Rollout","apiVersion":"argoproj.io/v1alpha1","metadata":{"name":"web","generation":2},"status":{"observedGeneration":2,"phase":"Degraded","conditions":[{"type":"Available","status":"False","reason":"ProgressDeadlineExceeded"}]}}`
	run := fakeRunner(map[string]string{"get pod web-1": pod, "get ReplicaSet.apps web-rs": rs, "get Rollout.argoproj.io web": ro}, nil)
	out, err := runTool(t, NewGetOwnerChainTool(run), OwnerChainInput{Kind: "pod", Name: "web-1", Namespace: "prod"})
	if err != nil || !strings.Contains(out, "    Rollout web") || !strings.Contains(out, "Available=False reason=ProgressDeadlineExceeded") {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestCRDToolsAreReadOnly(t *testing.T) {
	for _, tl := range []Tool{NewListCRDsTool(nil), NewGetCustomResourceTool(nil), NewFindUnhealthyCustomResourcesTool(nil), NewGetOwnerChainTool(nil)} {
		if !IsReadOnly(tl) {
			t.Errorf("%s must be read-only", tl.Name())
		}
	}
}
