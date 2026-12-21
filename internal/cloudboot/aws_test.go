package cloudboot

import (
	"context"
	"encoding/base64"
	"net/url"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
)

func TestEKSTokenIsPresignedAndBoundToCluster(t *testing.T) {
	cfg := aws.Config{Region: "us-east-1", Credentials: credentials.NewStaticCredentialsProvider("AKIDEXAMPLE", "secret", "")}
	tok, exp, err := eksToken(context.Background(), cfg, "prod-cluster")
	if err != nil || !strings.HasPrefix(tok, "k8s-aws-v1.") || exp.IsZero() {
		t.Fatalf("tok=%q err=%v", tok, err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(tok, "k8s-aws-v1."))
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(string(raw))
	if err != nil || u.Query().Get("Action") != "GetCallerIdentity" {
		t.Fatalf("bad url %q: %v", raw, err)
	}
	if !strings.Contains(strings.ToLower(u.Query().Get("X-Amz-SignedHeaders")), "x-k8s-aws-id") {
		t.Fatalf("cluster header not signed: %q", raw)
	}
}

func TestKubeconfigQuotesValues(t *testing.T) {
	kc := kubeconfig("c1", "https://x.eks.amazonaws.com", "Q0E=", "/agent", []string{"eks-token", "--cluster", "c1", "--region", "us-east-1"})
	for _, want := range []string{`server: "https://x.eks.amazonaws.com"`, `command: "/agent"`, `args: ["eks-token","--cluster","c1","--region","us-east-1"]`, `current-context: agent`} {
		if !strings.Contains(kc, want) {
			t.Errorf("missing %q in\n%s", want, kc)
		}
	}
}
